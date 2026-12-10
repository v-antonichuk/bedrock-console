package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/v-antonichuk/bedrock-console/internal/auth"
	"github.com/v-antonichuk/bedrock-console/internal/config"
	"github.com/v-antonichuk/bedrock-console/internal/source"
)

const srcData = "../source/testdata"

// replay serves commands captured on bedrock-01 (process boundary).
type replay map[string]string

func (r replay) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f, ok := r[name+" "+strings.Join(args, " ")]
	if !ok {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(srcData, f))
}

var commands = replay{
	"zpool list -Hp -o name,size,alloc,free,frag,cap,health": "zpool-list.txt",
	"zpool status -p": "zpool-status.txt",
	"zfs list -Hp -t filesystem,volume -o name,used,avail,refer,mountpoint,compression,compressratio,quota": "zfs-list.txt",
	"zfs list -H -t snapshot -o name": "zfs-snapshots.txt",
	"testparm -s --suppress-prompt":   "testparm.txt",
}

// fakeProm answers exactly the queries captured from the real Prometheus; anything else is a test failure.
func fakeProm(t *testing.T) *httptest.Server {
	raw, err := os.ReadFile("testdata/prom-overview.json")
	if err != nil {
		t.Fatal(err)
	}
	var captured map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &captured); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		body, ok := captured[kind][r.URL.Query().Get("query")]
		if !ok {
			t.Errorf("uncaptured %s query %q", kind, r.URL.Query().Get("query"))
			http.Error(w, `{"status":"error","error":"not captured"}`, http.StatusBadRequest)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fakeKube(t *testing.T) *httptest.Server {
	files := map[string]string{"/api/v1/nodes": "nodes.json", "/api/v1/pods": "pods.json",
		"/apis/argoproj.io/v1alpha1/namespaces/bedrock-system/applications": "apps.json"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer kube-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		http.ServeFile(w, r, filepath.Join(srcData, files[r.URL.Path]))
	}))
	t.Cleanup(srv.Close)
	return srv
}

const password = "a long test password"

func newTestServer(t *testing.T, promURL string) *httptest.Server {
	return newTestServerWith(t, promURL, nil)
}

// newTestServerWith lets a test adjust the Server before its handler is built.
func newTestServerWith(t *testing.T, promURL string, adjust func(*Server)) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	kube := fakeKube(t)
	s := &Server{
		Cfg: &config.Config{NodeName: "bedrock-01", AdminUser: "admin", AdminHashFile: write("hash", hash+"\n"),
			HiddenPrefix: []string{"apps/engine/docker/"}, Links: map[string]string{"Headlamp": "https://headlamp.example.com"}},
		ZFS:     source.ZFS{Run: commands},
		Shares:  source.Shares{Run: commands, EtabPath: filepath.Join(srcData, "etab.txt")},
		Prom:    source.Prometheus{BaseURL: promURL},
		Kube:    &source.Kube{API: kube.URL, TokenFile: write("token", "kube-token"), Client: kube.Client()},
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Version: "test",
	}
	if adjust != nil {
		adjust(s)
	}
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func client(srv *httptest.Server) *http.Client {
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

// post sends what a browser sends for a form submit. sameSite=true is the Console's own form; with
// Referrer-Policy no-referrer browsers would send "Origin: null", so the check must rely on Sec-Fetch-Site.
func post(t *testing.T, c *http.Client, srv *httptest.Server, path string, form url.Values, cookie *http.Cookie, sameSite bool) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if sameSite {
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Origin", "null")
	} else {
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Origin", "https://evil.example.com")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func get(t *testing.T, c *http.Client, srv *httptest.Server, path string, cookie *http.Cookie) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func login(t *testing.T, c *http.Client, srv *httptest.Server) *http.Cookie {
	t.Helper()
	resp := post(t, c, srv, "/login", url.Values{"username": {"admin"}, "password": {password}}, nil, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status %d", resp.StatusCode)
	}
	for _, ck := range resp.Cookies() {
		if ck.Name == cookieName {
			if !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode {
				t.Fatalf("session cookie flags: %+v", ck)
			}
			return ck
		}
	}
	t.Fatal("no session cookie")
	return nil
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([0-9a-f]{64})"`)
