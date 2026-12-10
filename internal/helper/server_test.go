package helper

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func startServer(t *testing.T, peerUID int) *Client {
	p := testPolicy(t)
	dir, err := os.MkdirTemp("/tmp", "bch") // short path: unix socket names are limited to ~100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	p.Socket, p.ClientUID, p.ClientGID = filepath.Join(dir, "h.sock"), 1000, os.Getgid()
	d, _ := newDatasets(t, &fakeZFS{})
	d.Policy = p
	s := &Server{Policy: p, Datasets: d, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		PeerUID: func(net.Conn) (int, error) { return peerUID, nil }}
	l, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = s.Serve(ctx, l) }()
	st, err := os.Stat(p.Socket)
	if err != nil || st.Mode().Perm() != 0o660 {
		t.Fatalf("socket mode = %v, %v", st.Mode(), err)
	}
	return &Client{Socket: p.Socket}
}

func TestSocketServesTheConsoleUser(t *testing.T) {
	c := startServer(t, 1000)
	pol, err := c.Policy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pol.Pools, ",") != "data,apps" || strings.Join(pol.Presets, ",") != "share" {
		t.Errorf("policy = %+v", pol)
	}
	err = c.Call(context.Background(), "dataset.update", UpdateArgs{Name: "apps/engine/k3s", Props: Props{Quota: "1G"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Errorf("reserved update: err = %v", err)
	}
	err = c.Call(context.Background(), "dataset.update", map[string]any{"name": "data/avp", "owner": "root"}, nil)
	if err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Errorf("unknown argument: err = %v", err)
	}
	if err := c.Call(context.Background(), "shell", "id", nil); err == nil {
		t.Error("unknown operation accepted")
	}
}

func TestSocketRefusesOtherUsers(t *testing.T) {
	c := startServer(t, 0)
	if _, err := c.Policy(context.Background()); err == nil {
		t.Error("a connection from another uid was served")
	}
}
