package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/v-antonichuk/bedrock-console/internal/catalog"
)

// app-template as an uptime-kuma deployment, the way the bjw-s docs write it.
const uptimeValues = `controllers:
  main:
    containers:
      main:
        image:
          repository: louislam/uptime-kuma
          tag: 1.23.16
`

// bjwsRepo serves the captured bjw-s index; app-template's real values.yaml is empty.
func bjwsRepo(t *testing.T) *httptest.Server {
	raw, err := os.ReadFile("../catalog/testdata/bjw-s-index.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "app-template/values.yaml", Mode: 0o644, Typeflag: tar.TypeReg})
	_ = tw.Close()
	_ = gz.Close()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/helm-charts/index.yaml":
			_, _ = w.Write([]byte(strings.ReplaceAll(string(raw), "https://bjw-s-labs.github.io", srv.URL)))
		case strings.HasSuffix(r.URL.Path, ".tgz"):
			_, _ = w.Write(buf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newCatalogServer(t *testing.T, enabled bool) (*httptest.Server, *kubeStore) {
	return newCatalogServerOpts(t, enabled, nil)
}

// newCatalogServerWith is an enabled catalog server with extra settings.
func newCatalogServerWith(t *testing.T, adjust func(*Server)) (*httptest.Server, *kubeStore) {
	return newCatalogServerOpts(t, true, adjust)
}

func newCatalogServerOpts(t *testing.T, enabled bool, adjust func(*Server)) (*httptest.Server, *kubeStore) {
	repo := bjwsRepo(t)
	store := &kubeStore{objects: map[string]map[string]any{reposCMPath: {
		"metadata": map[string]any{"name": "catalog-repos", "resourceVersion": "1"},
		"data":     map[string]any{"repos.json": catalog.EncodeRepos([]catalog.Repo{{Name: "bjw-s", URL: repo.URL + "/helm-charts"}})},
	}}, rv: 1}
	kube := store.serve(t)
	srv := newTestServerWith(t, "http://127.0.0.1:1", func(s *Server) {
		s.Kube.API, s.Kube.Client = kube.URL, kube.Client()
		if enabled {
			s.Cfg.CatalogNamespace = catalogNS
			s.Catalog = &catalog.Fetcher{Client: repo.Client()}
		}
		if adjust != nil {
			adjust(s)
		}
	})
	return srv, store
}

func expect(t *testing.T, resp *http.Response, code int, contains string) {
	t.Helper()
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != code || !strings.Contains(string(b)+resp.Header.Get("Location"), contains) {
		t.Fatalf("got %d %s, want %d with %q\n%.600s", resp.StatusCode, resp.Header.Get("Location"), code, contains, b)
	}
}

func TestAppsDeployEditDelete(t *testing.T) {
	srv, store := newCatalogServer(t, true)
	c := client(srv)
	ck := login(t, c, srv)
	code, body := get(t, c, srv, "/apps", ck)
	if code != http.StatusOK || !strings.Contains(body, "bjw-s") || !strings.Contains(body, "No apps yet") {
		t.Fatalf("apps page: %d\n%s", code, body)
	}
	csrf := csrfOf(t, body)
	form := func(kv ...string) url.Values {
		v := url.Values{"csrf": {csrf}}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	expect(t, post(t, c, srv, "/apps/repos/new", form("name", "truecharts", "url", "oci://oci.trueforge.org/truecharts"), ck, true),
		http.StatusSeeOther, "/apps?added=truecharts")
	expect(t, post(t, c, srv, "/apps/repos/new", form("name", "plain", "url", "http://charts.example.com"), ck, true),
		http.StatusUnprocessableEntity, "must start with https://")
	if cm := store.objects[reposCMPath]["data"].(map[string]any)["repos.json"].(string); !strings.Contains(cm, "oci://oci.trueforge.org/truecharts") {
		t.Fatalf("repository not stored: %s", cm)
	}

	code, body = get(t, c, srv, "/apps/browse?repo=bjw-s&q=template", ck)
	if code != http.StatusOK || !strings.Contains(body, "/apps/new?repo=bjw-s&amp;chart=app-template") {
		t.Fatalf("browse: %d\n%s", code, body)
	}
	code, body = get(t, c, srv, "/apps/new?repo=bjw-s&chart=app-template", ck)
	if code != http.StatusOK || !strings.Contains(body, `<option value="5.4.0" selected>`) || !strings.Contains(body, "no default values") {
		t.Fatalf("deploy form: %d\n%s", code, body)
	}
	deploy := func(name, values string) *http.Response {
		return post(t, c, srv, "/apps/new", form("repo", "bjw-s", "chart", "app-template", "version", "5.4.0",
			"name", name, "values", values), ck, true)
	}
	expect(t, deploy("Uptime", ""), http.StatusUnprocessableEntity, "lowercase letters")
	expect(t, deploy("uptime-kuma", "- a\n- b\n"), http.StatusUnprocessableEntity, "not a YAML mapping")
	expect(t, post(t, c, srv, "/apps/new", form("repo", "bjw-s", "chart", "app-template", "version", "5.4.0", "name", "x"), ck, false),
		http.StatusForbidden, "")
	expect(t, deploy("uptime-kuma", uptimeValues), http.StatusSeeOther, "/apps?deployed=uptime-kuma")
	expect(t, deploy("uptime-kuma", uptimeValues), http.StatusUnprocessableEntity, "already exists")

	app := store.objects[appsAPI+"/uptime-kuma"]
	spec := app["spec"].(map[string]any)
	src := spec["source"].(map[string]any)
	if spec["project"] != "catalog" || spec["destination"].(map[string]any)["namespace"] != "app-uptime-kuma" ||
		src["chart"] != "app-template" || src["targetRevision"] != "5.4.0" || src["helm"].(map[string]any)["values"] != uptimeValues {
		t.Fatalf("stored application: %+v", app)
	}
	app["status"] = map[string]any{"sync": map[string]any{"status": "Synced"},
		"health":     map[string]any{"status": "Degraded", "message": "Deployment uptime-kuma: 0/1 ready"},
		"conditions": []any{map[string]any{"type": "SyncError", "message": `services "uptime-kuma" is forbidden: ValidatingAdmissionPolicy denied`}},
		"resources": []any{map[string]any{"kind": "PersistentVolumeClaim", "name": "uptime-kuma-data", "status": "Synced",
			"health": map[string]any{"status": "Healthy"}}}}
	for path, want := range map[string]string{"/apps": "uptime-kuma", "/apps/app?name=uptime-kuma": "ValidatingAdmissionPolicy denied",
		"/apps/delete?name=uptime-kuma": "uptime-kuma-data"} {
		if code, body := get(t, c, srv, path, ck); code != http.StatusOK || !strings.Contains(body, want) {
			t.Fatalf("%s: %d, missing %q\n%.800s", path, code, want, body)
		}
	}

	code, body = get(t, c, srv, "/apps/edit?name=uptime-kuma", ck)
	rv := app["metadata"].(map[string]any)["resourceVersion"].(string)
	if code != http.StatusOK || !strings.Contains(body, `name="rv" value="`+rv+`"`) || !strings.Contains(body, "louislam/uptime-kuma") {
		t.Fatalf("edit form: %d\n%s", code, body)
	}
	update := func(rv string) *http.Response {
		return post(t, c, srv, "/apps/edit", form("name", "uptime-kuma", "rv", rv, "repo", "bjw-s", "chart", "app-template",
			"version", "5.3.0", "values", uptimeValues), ck, true)
	}
	expect(t, update("0"), http.StatusUnprocessableEntity, "changed this at the same time")
	expect(t, update(rv), http.StatusSeeOther, "/apps?updated=uptime-kuma")
	if src["targetRevision"] != "5.3.0" {
		t.Errorf("version not updated: %v", src["targetRevision"])
	}
	expect(t, post(t, c, srv, "/apps/refresh", form("name", "uptime-kuma"), ck, true), http.StatusSeeOther, "/apps/app?name=uptime-kuma")
	if app["metadata"].(map[string]any)["annotations"].(map[string]any)["argocd.argoproj.io/refresh"] != "normal" {
		t.Error("refresh annotation not set")
	}
	expect(t, post(t, c, srv, "/apps/delete", form("name", "uptime-kuma", "confirm", "uptime"), ck, true),
		http.StatusUnprocessableEntity, "Type the app name exactly")
	expect(t, post(t, c, srv, "/apps/delete", form("name", "uptime-kuma", "confirm", "uptime-kuma"), ck, true),
		http.StatusSeeOther, "/apps?deleted=uptime-kuma")
	if _, ok := store.objects[appsAPI+"/uptime-kuma"]; ok {
		t.Error("application still stored")
	}
	expect(t, post(t, c, srv, "/apps/repos/remove", form("name", "truecharts"), ck, true), http.StatusSeeOther, "/apps?removed=truecharts")
}

func TestAppsOffWithoutCatalogNamespace(t *testing.T) {
	srv, store := newCatalogServer(t, false)
	c := client(srv)
	ck := login(t, c, srv)
	code, body := get(t, c, srv, "/apps", ck)
	if code != http.StatusOK || !strings.Contains(body, "apps are off") {
		t.Fatalf("apps page: %d", code)
	}
	resp := post(t, c, srv, "/apps/new", url.Values{"csrf": {csrfOf(t, body)}, "repo": {"bjw-s"}, "chart": {"app-template"},
		"version": {"5.4.0"}, "name": {"uptime-kuma"}}, ck, true)
	expect(t, resp, http.StatusServiceUnavailable, "apps are off")
	if len(store.calls) != 0 {
		t.Errorf("the cluster was called: %v", store.calls)
	}
}
