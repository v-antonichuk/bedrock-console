package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/v-antonichuk/bedrock-console/internal/store"
)

// storeFixtures serves the captured TrueNAS and Unraid catalog files by URL (the public sources at the boundary).
func storeFixtures() store.Getter {
	files := map[string]string{store.CatalogURL: "catalog.json", store.UnraidFeedURL: "unraid/applicationFeed.json",
		"https://media.sys.truenas.net/apps/jellyfin/icons/icon.svg": "jellyfin-icon.svg"}
	for _, app := range []string{"jellyfin", "bazarr", "vaultwarden", "immich"} {
		base := store.RawBase + "community/" + app + "/"
		for _, f := range []string{"ix_values.yaml", "questions.yaml"} {
			files[base+f] = "ix-dev/" + app + "/" + f
		}
		files[base+"templates/docker-compose.yaml"] = "ix-dev/" + app + "/docker-compose.yaml"
	}
	return func(_ context.Context, u string, _ int64) ([]byte, error) {
		if p, ok := files[u]; ok {
			return os.ReadFile("../store/testdata/" + p)
		}
		return nil, errors.New("GET " + u + ": HTTP 404")
	}
}

func TestStoreInstallConfigure(t *testing.T) {
	srv, kube := newCatalogServerWith(t, func(s *Server) {
		s.Store = store.New(storeFixtures(), store.Options{MediaGID: 1600})
		s.Cfg.AppsDomain, s.Cfg.NFSServer, s.Cfg.MediaExport, s.Cfg.MediaGID = "bedrock.example.com", "192.0.2.10", "/mnt/data/media", 1600
	})
	c := client(srv)
	ck := login(t, c, srv)
	code, body := get(t, c, srv, "/apps/discover?category=media", ck)
	if code != http.StatusOK || !strings.Contains(body, "Jellyfin") || !strings.Contains(body, "/apps/media?u=https%3A%2F%2Fmedia.sys.truenas.net") {
		t.Fatalf("discover: %d\n%.1500s", code, body)
	}
	code, body = get(t, c, srv, "/apps/discover/app?name=jellyfin", ck)
	if code != http.StatusOK || !strings.Contains(body, "screenshot1.png") || !strings.Contains(body, "/apps/install?name=jellyfin") {
		t.Fatalf("app page: %d\n%.1500s", code, body)
	}
	code, body = get(t, c, srv, "/apps/discover/app?name=immich", ck)
	if code != http.StatusOK || !strings.Contains(body, "Not available on Bedrock") || strings.Contains(body, "/apps/install?name=immich") {
		t.Fatalf("immich must not be installable: %d", code)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/apps/media?u="+url.QueryEscape("https://media.sys.truenas.net/apps/jellyfin/icons/icon.svg"), nil)
	req.AddCookie(ck)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/svg+xml" ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("media: %d %v", resp.StatusCode, resp.Header)
	}
	code, _ = get(t, c, srv, "/apps/media?u="+url.QueryEscape("https://example.com/x.png"), ck)
	if code != http.StatusNotFound {
		t.Fatalf("other hosts must be refused: %d", code)
	}

	code, body = get(t, c, srv, "/apps/install?name=jellyfin", ck)
	if code != http.StatusOK || !strings.Contains(body, `name="vol_path_2" value="/cache/transcodes"`) || !strings.Contains(body, `value="8096"`) {
		t.Fatalf("install form: %d\n%.2000s", code, body)
	}
	csrf := csrfOf(t, body)
	form := url.Values{"csrf": {csrf}, "app": {"jellyfin"}, "name": {"jellyfin"}, "image": {"ghcr.io/jellyfin/jellyfin"},
		"tag": {"12.4"}, "port": {"8096"}, "run_as_user": {"on"}, "uid": {"568"}, "gid": {"568"}, "env": {"TZ=\nUMASK=002"},
		"media": {"ro"}, "media_path": {"/media"}, "expose": {"on"}, "q_published_url": {"https://jellyfin.bedrock.example.com"},
		"vol_name_0": {"config"}, "vol_path_0": {"/config"}, "vol_size_0": {"5Gi"}}
	bad := url.Values{}
	for k, v := range form {
		bad[k] = v
	}
	bad.Set("vol_path_0", "/")
	expect(t, post(t, c, srv, "/apps/install", bad, ck, true), http.StatusUnprocessableEntity, "unique absolute path")
	expect(t, post(t, c, srv, "/apps/install", form, ck, true), http.StatusSeeOther, "/apps?deployed=jellyfin")
	app := kube.objects[appsAPI+"/jellyfin"]
	ann := app["metadata"].(map[string]any)["annotations"].(map[string]any)
	values := app["spec"].(map[string]any)["source"].(map[string]any)["helm"].(map[string]any)["values"].(string)
	if ann[store.AppAnnotation] != "jellyfin" || !strings.Contains(ann[store.SpecAnnotation].(string), `"media":"ro"`) ||
		!strings.Contains(values, "host: jellyfin.bedrock.example.com") || !strings.Contains(values, "JELLYFIN_PublishedServerUrl") ||
		!strings.Contains(values, "server: 192.0.2.10") {
		t.Fatalf("stored application:\n%v\n%s", ann, values)
	}
	immich := url.Values{"csrf": {csrf}, "app": {"immich"}, "name": {"immich"}}
	expect(t, post(t, c, srv, "/apps/install", immich, ck, true), http.StatusUnprocessableEntity, "cannot run in an app namespace")

	code, body = get(t, c, srv, "/apps/configure?name=jellyfin", ck)
	if code != http.StatusOK || !strings.Contains(body, "newer image") || !strings.Contains(body, `value="https://jellyfin.bedrock.example.com"`) {
		t.Fatalf("configure: %d\n%.2000s", code, body)
	}
	form.Del("app")
	form.Del("name")
	form.Set("name", "jellyfin")
	form.Set("rv", app["metadata"].(map[string]any)["resourceVersion"].(string))
	form.Set("memory", "4Gi")
	expect(t, post(t, c, srv, "/apps/configure", form, ck, true), http.StatusSeeOther, "/apps?updated=jellyfin")
	values = app["spec"].(map[string]any)["source"].(map[string]any)["helm"].(map[string]any)["values"].(string)
	if !strings.Contains(values, "memory: 4Gi") {
		t.Fatalf("configure did not update values:\n%s", values)
	}
	code, body = get(t, c, srv, "/apps", ck)
	if code != http.StatusOK || !strings.Contains(body, "/apps/configure?name=jellyfin") {
		t.Fatalf("apps list: %d", code)
	}
	edit := url.Values{"csrf": {csrf}, "name": {"jellyfin"}, "rv": {app["metadata"].(map[string]any)["resourceVersion"].(string)},
		"repo": {"app-store"}, "chart": {"app-template"}, "version": {"5.4.0"}, "values": {values}}
	expect(t, post(t, c, srv, "/apps/edit", edit, ck, true), http.StatusSeeOther, "/apps?updated=jellyfin")
	code, body = get(t, c, srv, "/apps/configure?name=jellyfin", ck)
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "edited by hand") {
		t.Fatalf("configure after a hand edit: %d", code)
	}
}

func TestStoreUnraidInstall(t *testing.T) {
	srv, kube := newCatalogServerWith(t, func(s *Server) {
		s.Store = store.New(storeFixtures(), store.Options{MediaGID: 1600})
		s.Cfg.AppsDomain, s.Cfg.NFSServer, s.Cfg.MediaExport, s.Cfg.MediaGID = "bedrock.example.com", "192.0.2.10", "/mnt/data/media", 1600
	})
	c := client(srv)
	ck := login(t, c, srv)
	code, body := get(t, c, srv, "/apps/discover?source=unraid&q=jellyfin", ck)
	if code != http.StatusOK || !strings.Contains(body, "name=ur-jellyfin-linuxserver") || strings.Contains(body, "name=jellyfin\"") ||
		!strings.Contains(body, "raw.githubusercontent.com") {
		t.Fatalf("discover unraid: %d\n%.2000s", code, body)
	}
	code, body = get(t, c, srv, "/apps/discover/app?name=ur-plex-linuxserver", ck)
	if code != http.StatusOK || !strings.Contains(body, "needs host networking") {
		t.Fatalf("plex must show why it cannot run: %d", code)
	}
	code, body = get(t, c, srv, "/apps/install?name=ur-jellyfin-linuxserver", ck)
	if code != http.StatusOK || !strings.Contains(body, `value="/config"`) || !strings.Contains(body, `value="/data"`) ||
		!strings.Contains(body, "PGID=1600") || !strings.Contains(body, `value="jellyfin"`) ||
		!strings.Contains(body, "SETUID") {
		t.Fatalf("install form: %d\n%.3000s", code, body)
	}
	form := url.Values{"csrf": {csrfOf(t, body)}, "app": {"ur-jellyfin-linuxserver"}, "name": {"jellyfin-lsio"},
		"image": {"lscr.io/linuxserver/jellyfin"}, "tag": {"latest"}, "port": {"8096"}, "uid": {"568"}, "gid": {"1600"},
		"env": {"PUID=568\nPGID=1600\nUMASK=002"}, "media": {"rw"}, "media_path": {"/data"}, "expose": {"on"},
		"vol_name_0": {"config"}, "vol_path_0": {"/config"}, "vol_size_0": {"5Gi"}}
	expect(t, post(t, c, srv, "/apps/install", form, ck, true), http.StatusSeeOther, "/apps?deployed=jellyfin-lsio")
	app := kube.objects[appsAPI+"/jellyfin-lsio"]
	ann := app["metadata"].(map[string]any)["annotations"].(map[string]any)
	values := app["spec"].(map[string]any)["source"].(map[string]any)["helm"].(map[string]any)["values"].(string)
	if ann[store.AppAnnotation] != "ur-jellyfin-linuxserver" || !strings.Contains(values, "lscr.io/linuxserver/jellyfin") ||
		!strings.Contains(values, "supplementalGroups") || strings.Contains(values, "runAsUser") ||
		!strings.Contains(values, "SETUID") {
		t.Fatalf("stored application:\n%v\n%s", ann, values)
	}
	code, body = get(t, c, srv, "/apps/configure?name=jellyfin-lsio", ck)
	if code != http.StatusOK || !strings.Contains(body, `value="/data"`) {
		t.Fatalf("configure an Unraid app: %d", code)
	}
}
