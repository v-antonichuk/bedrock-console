// Command bedrock-console serves the Bedrock management UI.
//
//	bedrock-console serve -config /etc/bedrock-console/config.json
//	bedrock-console helper -policy /etc/bedrock-console/helper.json   (root)
//	bedrock-console hash-password < password-file
//	bedrock-console version
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/v-antonichuk/bedrock-console/internal/auth"
	"github.com/v-antonichuk/bedrock-console/internal/catalog"
	"github.com/v-antonichuk/bedrock-console/internal/config"
	"github.com/v-antonichuk/bedrock-console/internal/helper"
	"github.com/v-antonichuk/bedrock-console/internal/source"
	"github.com/v-antonichuk/bedrock-console/internal/store"
	"github.com/v-antonichuk/bedrock-console/internal/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: bedrock-console serve|helper|hash-password|version")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "helper":
		err = runHelper(os.Args[2:])
	case "hash-password":
		err = hashPassword()
	case "version":
		fmt.Println(version)
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bedrock-console:", err)
		os.Exit(1)
	}
}

// hashPassword reads one line from stdin so the password never appears in argv or the process list.
func hashPassword() error {
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, os.ErrClosed) && line == "" {
		return fmt.Errorf("read password from stdin: %w", err)
	}
	h, err := auth.HashPassword(strings.TrimRight(line, "\r\n"))
	if err != nil {
		return err
	}
	fmt.Println(h)
	return nil
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	path := fs.String("config", "/etc/bedrock-console/config.json", "config file")
	_ = fs.Parse(args)
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	run := source.ExecRunner{Timeout: 8 * time.Second}
	srv := &web.Server{
		Cfg: cfg, Log: log, Version: version,
		ZFS:    source.ZFS{Run: run},
		Shares: source.Shares{Run: run, EtabPath: "/var/lib/nfs/etab"},
		Prom:   source.Prometheus{BaseURL: strings.TrimRight(cfg.PrometheusURL, "/")},
	}
	if cfg.KubeEnabled() {
		if srv.Kube, err = source.NewKube(cfg.KubeAPI, cfg.KubeTokenFile, cfg.KubeCAFile); err != nil {
			return err
		}
	} else {
		log.Warn("kube_api is empty: the Cluster page will say so")
	}
	if cfg.CatalogNamespace != "" {
		srv.Catalog = catalog.NewFetcher()
		srv.Store = store.New(srv.Catalog.Get, store.Options{MediaGID: cfg.MediaGID})
		go func() { // warm the catalogs so the first Discover page does not wait for a 20 MB download
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			if _, err := srv.Store.Apps(ctx); err != nil {
				log.Warn("app store catalogs could not be loaded", "err", err)
			}
		}()
	}
	if cfg.HelperSocket != "" {
		srv.Helper = &helper.Client{Socket: cfg.HelperSocket}
	} else {
		log.Warn("helper_socket is empty: the Console is read-only")
	}
	h, err := srv.Handler()
	if err != nil {
		return err
	}
	certs := &web.CertReloader{CertFile: cfg.TLSCert, KeyFile: cfg.TLSKey, Log: log}
	if _, err := certs.Get(nil); err != nil {
		return fmt.Errorf("TLS: %w", err)
	}
	hs := &http.Server{
		Addr:              cfg.Listen,
		Handler:           http.MaxBytesHandler(h, 64<<10),
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certs.Get},
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(shutdown)
	}()
	log.Info("listening", "addr", cfg.Listen, "version", version)
	if err := hs.ListenAndServeTLS("", ""); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// runHelper is the privileged half: it must run as root and only listens on its Unix socket.
func runHelper(args []string) error {
	fs := flag.NewFlagSet("helper", flag.ExitOnError)
	path := fs.String("policy", "/etc/bedrock-console/helper.json", "policy file")
	_ = fs.Parse(args)
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if os.Geteuid() != 0 {
		return errors.New("helper must run as root")
	}
	pol, err := helper.LoadPolicy(*path)
	if err != nil {
		return err
	}
	run := source.ExecRunner{Timeout: 60 * time.Second}
	srv := &helper.Server{Policy: pol, Log: log, PeerUID: helper.PeerUID,
		Datasets: &helper.Datasets{Policy: pol, Run: run, Chown: os.Chown, Chmod: os.Chmod,
			Shares: source.Shares{Run: run, EtabPath: pol.EtabPath}}}
	if pol.UserGroup != "" {
		srv.Users = &helper.Users{Policy: pol, Run: run, Input: run.RunInput, PasswdPath: "/etc/passwd"}
	}
	l, err := srv.Listen()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Info("helper listening", "socket", pol.Socket, "version", version)
	return srv.Serve(ctx, l)
}
