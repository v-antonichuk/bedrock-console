// Package web serves the Console UI: login, overview, storage, shares, cluster, and dataset changes
// through the privileged helper.
package web

import (
	"context"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/v-antonichuk/bedrock-console/internal/auth"
	"github.com/v-antonichuk/bedrock-console/internal/catalog"
	"github.com/v-antonichuk/bedrock-console/internal/config"
	"github.com/v-antonichuk/bedrock-console/internal/source"
	"github.com/v-antonichuk/bedrock-console/internal/store"
)

//go:embed assets
var assets embed.FS

const (
	cookieName = "bc_session"
	sessionTTL = 12 * time.Hour
)

// Server holds the sources and the HTTP handlers.
type Server struct {
	Cfg      *config.Config
	ZFS      source.ZFS
	Shares   source.Shares
	Prom     source.Prometheus
	Kube     *source.Kube // nil when the cluster is not configured
	Helper   Helper       // nil keeps the Console read-only
	Catalog  *catalog.Fetcher
	Store    *store.Store // app store; nil with the Apps page off
	Log      *slog.Logger
	Version  string
	sessions *auth.Sessions
	limiter  *auth.Limiter
	pages    map[string]*template.Template
}

type ctxKey struct{}

var errHelperOff = errors.New("changes are off: helper_socket is not configured")

// Handler builds the routed, middleware-wrapped handler.
func (s *Server) Handler() (http.Handler, error) {
	s.sessions = auth.NewSessions(sessionTTL)
	s.limiter = auth.NewLimiter(5, 15*time.Minute)
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	s.pages = pages
	static, err := fs.Sub(assets, "assets/static")
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.login)
	mux.Handle("POST /logout", s.requireAuth(http.HandlerFunc(s.logout)))
	mux.Handle("GET /{$}", s.requireAuth(http.HandlerFunc(s.overview)))
	mux.Handle("GET /storage", s.requireAuth(http.HandlerFunc(s.storage)))
	mux.Handle("GET /storage/new", s.requireAuth(http.HandlerFunc(s.datasetNewPage)))
	mux.Handle("POST /storage/new", s.requireAuth(http.HandlerFunc(s.datasetCreate)))
	mux.Handle("GET /storage/edit", s.requireAuth(http.HandlerFunc(s.datasetEditPage)))
	mux.Handle("POST /storage/edit", s.requireAuth(http.HandlerFunc(s.datasetUpdate)))
	mux.Handle("GET /storage/delete", s.requireAuth(http.HandlerFunc(s.datasetDeletePage)))
	mux.Handle("POST /storage/delete", s.requireAuth(http.HandlerFunc(s.datasetDestroy)))
	mux.Handle("GET /shares", s.requireAuth(http.HandlerFunc(s.shares)))
	for path, h := range map[string]http.HandlerFunc{
		"GET /users": s.users, "GET /users/new": s.userNewPage, "POST /users/new": s.userCreate,
		"GET /users/password": s.userPasswordPage, "POST /users/password": s.userPassword,
		"POST /users/enable": s.userEnable, "GET /users/delete": s.userDeletePage, "POST /users/delete": s.userDelete,
	} {
		mux.Handle(path, s.requireAuth(h))
	}
	for path, h := range map[string]http.HandlerFunc{
		"GET /apps": s.apps, "GET /apps/repos/new": s.repoNewPage, "POST /apps/repos/new": s.repoAdd,
		"POST /apps/repos/remove": s.repoRemove, "GET /apps/browse": s.browse,
		"GET /apps/new": s.appNewPage, "POST /apps/new": s.appCreate, "GET /apps/app": s.appPage,
		"GET /apps/edit": s.appEditPage, "POST /apps/edit": s.appUpdate, "POST /apps/refresh": s.appRefresh,
		"GET /apps/delete": s.appDeletePage, "POST /apps/delete": s.appDelete,
		"GET /apps/discover": s.discover, "GET /apps/discover/app": s.discoverApp, "GET /apps/media": s.media,
		"GET /apps/install": s.installPage, "POST /apps/install": s.install,
		"GET /apps/configure": s.configurePage, "POST /apps/configure": s.configure,
	} {
		mux.Handle(path, s.requireAuth(h))
	}
	mux.Handle("GET /cluster", s.requireAuth(http.HandlerFunc(s.cluster)))
	return securityHeaders(http.NewCrossOriginProtection().Handler(mux)), nil
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; "+
			"connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("X-Content-Type-Options", "nosniff")
		// same-origin, not no-referrer: under no-referrer browsers send "Origin: null" on same-origin form posts.
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		sess, ok := s.sessions.Get(c.Value)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost && r.PostFormValue("csrf") != sess.CSRF {
			http.Error(w, "invalid CSRF token", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, sess)))
	})
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "login", http.StatusOK, map[string]any{"Error": ""})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	client := clientIP(r)
	if !s.limiter.Allowed(client) {
		s.Log.Warn("login refused: locked out", "client", client)
		s.render(w, r, "login", http.StatusTooManyRequests, map[string]any{"Error": "Too many failed attempts. Try again in 15 minutes."})
		return
	}
	user, pass := r.PostFormValue("username"), r.PostFormValue("password")
	hash, err := os.ReadFile(s.Cfg.AdminHashFile)
	if err != nil {
		s.Log.Error("cannot read admin hash", "err", err)
		s.render(w, r, "login", http.StatusInternalServerError, map[string]any{"Error": "Login is misconfigured; see the Console log."})
		return
	}
	ok, err := auth.VerifyPassword(pass, string(hash))
	if err != nil || !ok || user != s.Cfg.AdminUser {
		s.limiter.Fail(client)
		s.Log.Warn("login failed", "client", client, "user_matches", user == s.Cfg.AdminUser)
		s.render(w, r, "login", http.StatusUnauthorized, map[string]any{"Error": "Wrong username or password."})
		return
	}
	s.limiter.Succeed(client)
	id, _ := s.sessions.Create(user)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: id, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds())})
	s.Log.Info("login", "client", client, "user", user)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.sessions.Delete(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func session(r *http.Request) auth.Session {
	sess, _ := r.Context().Value(ctxKey{}).(auth.Session)
	return sess
}
