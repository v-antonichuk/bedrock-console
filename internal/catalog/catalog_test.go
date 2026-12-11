package catalog

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Fixtures are trimmed captures from bjw-s-labs.github.io, ghcr.io and oci.trueforge.org (December 2026).

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// chartArchive packs files the way `helm package` does: everything under <chart>/.
func chartArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSortVersionsDropsSignaturesAndOrdersSemver(t *testing.T) {
	tags := []string{"3.7.3", "sha256-9f5416a633a51a02fca0b442148f5efe48e26e54786ce80c0dfd34bc59548904.sig",
		"4.4.0", "5.3.0", "5.4.0", "sha256-1a39cfda7c319682a75f6aa59769327b9d0224e364f822d058d24874fcae4822",
		"latest", "5.4.0", "5.0.0-rc.1", "17.1.10", "17.1.9"}
	got := strings.Join(SortVersions(tags), " ")
	if want := "17.1.10 17.1.9 5.4.0 5.3.0 5.0.0-rc.1 4.4.0 3.7.3"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	var ghcr struct{ Tags []string }
	if err := json.Unmarshal([]byte(fixture(t, "ghcr-app-template-tags.json")), &ghcr); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(SortVersions(ghcr.Tags), " "); got != "5.4.0 5.3.0 4.4.0 3.7.3" {
		t.Errorf("ghcr tags: %q", got)
	}
	if Stable("5.0.0-rc.1") || !Stable("5.4.0") {
		t.Error("Stable")
	}
}

func TestValidateRepo(t *testing.T) {
	for _, tc := range []struct {
		repo Repo
		ok   bool
	}{
		{Repo{"bjw-s", "oci://ghcr.io/bjw-s-labs/helm"}, true},
		{Repo{"truecharts", "oci://oci.trueforge.org/truecharts"}, true},
		{Repo{"bjw-s-http", "https://bjw-s-labs.github.io/helm-charts"}, true},
		{Repo{"plain", "http://bjw-s-labs.github.io/helm-charts"}, false},
		{Repo{"creds", "https://user:pw@charts.example.com"}, false},
		{Repo{"query", "https://charts.example.com/?x=1"}, false},
		{Repo{"bare", "oci://ghcr.io"}, false},
		{Repo{"Upper", "oci://ghcr.io/bjw-s-labs/helm"}, false},
		{Repo{"file", "file:///etc"}, false},
	} {
		if err := ValidateRepo(tc.repo); (err == nil) != tc.ok {
			t.Errorf("%+v: err = %v", tc.repo, err)
		}
	}
	repos, err := AddRepo(nil, Repo{" truecharts ", "oci://oci.trueforge.org/truecharts/"})
	if err != nil || repos[0].URL != "oci://oci.trueforge.org/truecharts" {
		t.Fatalf("add: %v %+v", err, repos)
	}
	if _, err := AddRepo(repos, Repo{"tc2", "oci://oci.trueforge.org/truecharts"}); err == nil {
		t.Error("duplicate URL accepted")
	}
	if repos, err = RemoveRepo(repos, "truecharts"); err != nil || len(repos) != 0 {
		t.Errorf("remove: %v", err)
	}
}

func TestHelmRepository(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/helm-charts/index.yaml":
			_, _ = w.Write([]byte(strings.ReplaceAll(fixture(t, "bjw-s-index.yaml"), "https://bjw-s-labs.github.io", srv.URL)))
		case "/helm-charts/other/app-template-5.4.0.tgz":
			// app-template ships an empty values.yaml: everything is set by the user.
			_, _ = w.Write(chartArchive(t, map[string]string{"app-template/Chart.yaml": "name: app-template\n", "app-template/values.yaml": ""}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	f := &Fetcher{Client: srv.Client()}
	repo := Repo{"bjw-s", srv.URL + "/helm-charts"}
	ctx := context.Background()
	charts, err := f.Search(ctx, repo, "template")
	if err != nil || len(charts) != 1 || charts[0].Name != "app-template" || charts[0].Version != "5.4.0" {
		t.Fatalf("search: %v %+v", err, charts)
	}
	if v, err := f.Versions(ctx, repo, "app-template"); err != nil || strings.Join(v, " ") != "5.4.0 5.3.0" {
		t.Errorf("versions: %v %v", v, err)
	}
	if vals, err := f.Values(ctx, repo, "app-template", "5.4.0"); err != nil || vals != "" {
		t.Errorf("values: %q %v", vals, err)
	}
	if _, err := f.Versions(ctx, repo, "jellyfin"); err == nil {
		t.Error("unknown chart accepted")
	}
}

// fakeRegistry answers like oci.trueforge.org (paged tags) behind ghcr.io's anonymous token flow.
func fakeRegistry(t *testing.T, values string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			if r.URL.Query().Get("scope") != "repository:truecharts/jellyfin:pull" {
				t.Errorf("token scope %q", r.URL.Query().Get("scope"))
			}
			_, _ = w.Write([]byte(`{"token":"anonymous-pull"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer anonymous-pull" {
			w.Header().Set("Www-Authenticate", `Bearer realm="`+srv.URL+`/token",service="registry",scope="repository:truecharts/jellyfin:pull"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v2/truecharts/jellyfin/tags/list":
			if r.URL.Query().Get("last") == "" {
				w.Header().Set("Link", `</v2/truecharts/jellyfin/tags/list?n=100&last=17.1.15>; rel="next"`)
				_, _ = w.Write([]byte(fixture(t, "truecharts-jellyfin-tags-1.json")))
				return
			}
			_, _ = w.Write([]byte(fixture(t, "truecharts-jellyfin-tags-2.json")))
		case "/v2/truecharts/jellyfin/manifests/26.1.0":
			_, _ = w.Write([]byte(fixture(t, "truecharts-jellyfin-26.1.0-manifest.json")))
		case "/v2/truecharts/jellyfin/blobs/sha256:c25673e4639848c002e2828a59bfb1fc1fb9261555356d1d7f587eb4b9d1b734":
			_, _ = w.Write(chartArchive(t, map[string]string{"jellyfin/Chart.yaml": "name: jellyfin\n",
				"jellyfin/charts/common/values.yaml": "service: {}\n", "jellyfin/values.yaml": values}))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOCIRegistry(t *testing.T) {
	values := fixture(t, "jellyfin-values.yaml")
	srv := fakeRegistry(t, values)
	f := &Fetcher{Client: srv.Client()}
	repo := Repo{"truecharts", "oci://" + strings.TrimPrefix(srv.URL, "https://") + "/truecharts"}
	ctx := context.Background()
	v, err := f.Versions(ctx, repo, "jellyfin")
	if err != nil || len(v) != 10 || v[0] != "26.1.0" || v[9] != "17.1.10" {
		t.Fatalf("versions across pages: %v %v", v, err)
	}
	got, err := f.Values(ctx, repo, "jellyfin", "26.1.0")
	if err != nil || got != values {
		t.Fatalf("values: %v\n%q", err, got)
	}
	if _, err := f.Search(ctx, repo, ""); err == nil {
		t.Error("search on OCI must ask for a chart name")
	}
	if _, err := f.Values(ctx, repo, "jellyfin", "../latest"); err == nil {
		t.Error("non-semver version accepted")
	}
}

func TestRefuseLocalAllowsOnlyPublicAddresses(t *testing.T) {
	// Node and LAN, k3s pod and service networks, CGNAT, link-local metadata, IPv4-mapped loopback.
	for _, addr := range []string{"127.0.0.1:443", "192.168.0.190:443", "10.42.0.15:443", "10.43.0.1:443",
		"100.64.1.1:443", "169.254.169.254:443", "[::ffff:127.0.0.1]:443", "[fd00::1]:443", "0.0.0.0:443"} {
		if refuseLocal("tcp", addr, nil) == nil {
			t.Errorf("%s allowed", addr)
		}
	}
	// ghcr.io and GitHub Pages addresses.
	for _, addr := range []string{"140.82.112.34:443", "185.199.108.153:443", "[2606:50c0:8000::153]:443"} {
		if err := refuseLocal("tcp", addr, nil); err != nil {
			t.Errorf("%s refused: %v", addr, err)
		}
	}
}

func TestNewFetcherRefusesTheNodeItself(t *testing.T) {
	srv := fakeRegistry(t, "")
	repo := Repo{"local", "oci://" + strings.TrimPrefix(srv.URL, "https://") + "/truecharts"}
	_, err := NewFetcher().Versions(context.Background(), repo, "jellyfin")
	if err == nil || !strings.Contains(err.Error(), "refusing to connect to 127.0.0.1") {
		t.Fatalf("loopback fetch: %v", err)
	}
}

func TestTagPagesStayOnTheRegistry(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", `<https://10.43.0.1/v2/truecharts/jellyfin/tags/list?n=100&last=17.1.15>; rel="next"`)
		_, _ = w.Write([]byte(fixture(t, "truecharts-jellyfin-tags-1.json")))
	}))
	defer srv.Close()
	repo := Repo{"truecharts", "oci://" + strings.TrimPrefix(srv.URL, "https://") + "/truecharts"}
	_, err := (&Fetcher{Client: srv.Client()}).Versions(context.Background(), repo, "jellyfin")
	if err == nil || !strings.Contains(err.Error(), "linked to another host (10.43.0.1)") {
		t.Fatalf("cross-host page: %v", err)
	}
}
