package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestUnauthenticatedIsRedirectedWithSecurityHeaders(t *testing.T) {
	srv := newTestServer(t, fakeProm(t).URL)
	resp, err := client(srv).Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("CSP %q", csp)
	}
	for _, h := range []string{"Strict-Transport-Security", "X-Content-Type-Options"} {
		if resp.Header.Get(h) == "" {
			t.Fatalf("missing %s", h)
		}
	}
	if rp := resp.Header.Get("Referrer-Policy"); rp != "same-origin" {
		t.Fatalf("Referrer-Policy %q: no-referrer makes browsers send Origin: null and breaks login", rp)
	}
}

func TestLoginRejectsCrossOriginAndWrongPasswordThenLocksOut(t *testing.T) {
	srv := newTestServer(t, fakeProm(t).URL)
	c := client(srv)
	resp := post(t, c, srv, "/login", url.Values{"username": {"admin"}, "password": {password}}, nil, false)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site login post: %d", resp.StatusCode)
	}
	for range 5 {
		resp = post(t, c, srv, "/login", url.Values{"username": {"admin"}, "password": {"wrong password!!"}}, nil, true)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wrong password: %d", resp.StatusCode)
		}
	}
	resp = post(t, c, srv, "/login", url.Values{"username": {"admin"}, "password": {password}}, nil, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("right password during lockout must still be refused, got %d", resp.StatusCode)
	}
}

func TestPagesShowRealNodeData(t *testing.T) {
	srv := newTestServer(t, fakeProm(t).URL)
	c := client(srv)
	ck := login(t, c, srv)
	cases := map[string][]string{
		"/":        {"ONLINE", "never scrubbed", "scrub overdue", "ST3000DM001-1ER166", "10% used", "Synced/Healthy", "Network in (24 h)", "<svg"},
		"/storage": {"apps/engine/prometheus", "/var/lib/prometheus", "data/.system/cores", "never scrubbed"},
		"/shares":  {"/mnt/data/media", "read-write", "read-only", "@bedrock-nas", "192.0.2.0/24"},
		"/cluster": {"bedrock-01", "Ready", "argocd-application-controller-0", "https://headlamp.example.com"},
	}
	for path, wants := range cases {
		status, body := get(t, c, srv, path, ck)
		if status != http.StatusOK {
			t.Fatalf("%s: %d", path, status)
		}
		if strings.Contains(body, "Some data could not be read") {
			t.Fatalf("%s reported read errors:\n%s", path, body)
		}
		for _, w := range wants {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q", path, w)
			}
		}
	}
	if _, body := get(t, c, srv, "/storage", ck); strings.Contains(body, "apps/engine/docker/b2eef98") {
		t.Fatal("docker layer dataset shown")
	}
}

func TestPrometheusDownFailsLoudly(t *testing.T) {
	srv := newTestServer(t, "http://127.0.0.1:1")
	c := client(srv)
	status, body := get(t, c, srv, "/", login(t, c, srv))
	if status != http.StatusOK || !strings.Contains(body, "Some data could not be read") || !strings.Contains(body, "prometheus") {
		t.Fatalf("status %d; overview must show the Prometheus failure", status)
	}
	if !strings.Contains(body, "ONLINE") {
		t.Fatal("pools come from zfs, not Prometheus, and must still render")
	}
}

func TestLogoutNeedsCSRFAndEndsSession(t *testing.T) {
	srv := newTestServer(t, fakeProm(t).URL)
	c := client(srv)
	ck := login(t, c, srv)
	_, body := get(t, c, srv, "/shares", ck)
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no CSRF token in page")
	}
	resp := post(t, c, srv, "/logout", url.Values{"csrf": {"0"}}, ck, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("logout with bad CSRF: %d", resp.StatusCode)
	}
	resp = post(t, c, srv, "/logout", url.Values{"csrf": {m[1]}}, ck, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if status, _ := get(t, c, srv, "/", ck); status != http.StatusSeeOther {
		t.Fatalf("session still valid after logout: %d", status)
	}
}

// TestBrowserLoginWithNullOrigin reproduces the v0.1.0 bug: a real browser login was refused.
func TestBrowserLoginWithNullOrigin(t *testing.T) {
	srv := newTestServer(t, fakeProm(t).URL)
	c := client(srv)
	resp := post(t, c, srv, "/login", url.Values{"username": {"admin"}, "password": {password}}, nil, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("browser login (Sec-Fetch-Site same-origin, Origin null): %d, want 303", resp.StatusCode)
	}
}
