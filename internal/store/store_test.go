package store

import (
	"context"
	"errors"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// fixtures serves the captured catalog files by URL, as the public sources would.
func fixtures(t *testing.T) (Getter, *int) {
	t.Helper()
	calls := 0
	files := map[string]string{CatalogURL: "testdata/catalog.json", UnraidFeedURL: "testdata/unraid/applicationFeed.json",
		"https://media.sys.truenas.net/apps/jellyfin/icons/icon.svg": "testdata/jellyfin-icon.svg"}
	for _, app := range []string{"jellyfin", "bazarr", "vaultwarden", "immich"} {
		base := RawBase + "community/" + app + "/"
		files[base+"ix_values.yaml"] = "testdata/ix-dev/" + app + "/ix_values.yaml"
		files[base+"questions.yaml"] = "testdata/ix-dev/" + app + "/questions.yaml"
		files[base+"templates/docker-compose.yaml"] = "testdata/ix-dev/" + app + "/docker-compose.yaml"
	}
	return func(_ context.Context, url string, limit int64) ([]byte, error) {
		calls++
		path, ok := files[url]
		if !ok {
			return nil, errors.New("GET " + url + ": HTTP 404")
		}
		b, err := os.ReadFile(path)
		if int64(len(b)) > limit {
			return nil, errors.New("too large")
		}
		return b, err
	}, &calls
}

func TestCatalogKeepsOfferedTrainsAndSafeMedia(t *testing.T) {
	get, _ := fixtures(t)
	all, err := New(get, Options{}).Apps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	apps := Search(all, "", "", TrueNAS)
	sortByName(apps)
	var names []string
	for _, a := range apps {
		names = append(names, a.Name)
	}
	if got := strings.Join(names, ","); got != "bazarr,immich,jellyfin,uptime-kuma,vaultwarden" {
		t.Fatalf("apps = %s (the test train must be left out)", got)
	}
	j := apps[2]
	if j.Title != "Jellyfin" || !j.Recipe || len(j.Screenshots) != 2 || j.Icon == "" || j.UID != 568 {
		t.Fatalf("jellyfin = %+v", j)
	}
	if len(j.Readme) == 0 || strings.ContainsAny(strings.Join(j.Readme, ""), "<>") {
		t.Fatalf("readme must be plain text: %q", j.Readme)
	}
	if got := Search(apps, "free software media", "", ""); len(got) != 1 || got[0].Name != "jellyfin" {
		t.Fatalf("search = %v", got)
	}
	if got := Search(all, "", "media", ""); len(got) == 0 || !got[0].Recipe {
		t.Fatalf("recipes must come first: %v", got)
	}
}

func TestMediaURLAllowsOnlyCatalogImages(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://media.sys.truenas.net/apps/jellyfin/icons/icon.svg":                           true,
		"https://media.sys.truenas.net/apps/jellyfin/screenshots/screenshot1.png":              true,
		"http://media.sys.truenas.net/apps/jellyfin/icons/icon.svg":                            false,
		"https://media.sys.truenas.net.evil.example/apps/x/icon.svg":                           false,
		"https://media.sys.truenas.net/apps/../etc/passwd.png":                                 false,
		"https://media.sys.truenas.net/apps/x/icon.svg?x=1":                                    false,
		"https://media.sys.truenas.net/apps/x/page.html":                                       false,
		"https://user@media.sys.truenas.net/apps/x/icon.png":                                   false,
		"https://raw.githubusercontent.com/linuxserver/docker-templates/master/img/a-logo.png": true,
		"https://github.com/someone/templates/raw/main/icons/app.png":                          true,
		"https://github.com/someone/templates/blob/main/icons/app.png?raw=true":                true,
		"https://github.com/someone/templates/issues/1.png":                                    false,
		"https://i.imgur.com/AbC123.png":                                                       true,
		"https://i.imgur.com/AbC123.svg":                                                       false,
		"https://raw.githubusercontent.com/a/b/main/page.html":                                 false,
		"https://raw.githubusercontent.com:8443/a/b/main/x.png":                                false,
		"https://hotio.dev/webhook-avatars/jellyfin.png":                                       false,
		"https://raw.githubusercontent.com/a/b/main/icon.svg":                                  false,
		"https://cdn.jsdelivr.net/gh/a/b/icon.svg":                                             false,
	} {
		if got := mediaURL(raw) != ""; got != ok {
			t.Errorf("mediaURL(%s) allowed=%v, want %v", raw, got, ok)
		}
	}
	if got := mediaURL("https://github.com/someone/templates/blob/main/icons/app.png?raw=true"); got !=
		"https://raw.githubusercontent.com/someone/templates/main/icons/app.png" {
		t.Errorf("github.com file pages become raw URLs: %s", got)
	}
	if !looksLike([]byte("\x89PNG\r\n\x1a\n0000"), "image/png") || looksLike([]byte("<html><script>"), "image/png") ||
		looksLike([]byte("<html>"), "image/svg+xml") {
		t.Error("fetched files must match the type their extension claims")
	}
	if MediaType("https://media.sys.truenas.net/apps/x/a.SVG") != "image/svg+xml" {
		t.Error("type comes from the extension")
	}
}

func TestMediaIsCachedAndEvicted(t *testing.T) {
	get, calls := fixtures(t)
	s := New(get, Options{})
	const icon = "https://media.sys.truenas.net/apps/jellyfin/icons/icon.svg"
	for range 3 {
		body, typ, err := s.Media(context.Background(), icon)
		if err != nil || typ != "image/svg+xml" || !strings.Contains(string(body), "<svg") {
			t.Fatalf("media: %v %s", err, typ)
		}
	}
	if *calls != 1 {
		t.Fatalf("fetched %d times, want 1", *calls)
	}
	c := newMediaCache()
	now := time.Now()
	c.put("a", make([]byte, maxMediaCache/2), now)
	c.put("b", make([]byte, maxMediaCache/2), now.Add(time.Second))
	c.put("c", make([]byte, 10), now.Add(2*time.Second))
	if _, ok := c.get("a", now); ok || c.size > maxMediaCache {
		t.Fatalf("oldest entry must be evicted, size %d", c.size)
	}
}

func TestCatalogFailureBacksOffAndKeepsStaleCopy(t *testing.T) {
	get, calls := fixtures(t)
	now := time.Now()
	s := New(get, Options{})
	s.now = func() time.Time { return now }
	if _, err := s.Apps(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.get = func(context.Context, string, int64) ([]byte, error) { *calls++; return nil, errors.New("offline") }
	now = now.Add(7 * time.Hour)
	if apps, err := s.Apps(context.Background()); err != nil || len(apps) != 5+unraidFixtureApps {
		t.Fatalf("a failed refresh must keep the last copy: %v", err)
	}
	if len(s.Problems()) != 2 {
		t.Fatalf("both failing sources must be reported: %v", s.Problems())
	}
	empty := New(s.get, Options{})
	empty.now = s.now
	before := *calls
	_, err1 := empty.Apps(context.Background())
	_, err2 := empty.Apps(context.Background())
	if err1 == nil || err2 == nil || *calls != before+2 {
		t.Fatalf("a second load within 2 minutes must not fetch again (%d calls)", *calls-before)
	}
}

func sortByName(apps []App) {
	sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
}

// unraidFixtureApps: the fixture's templates minus the plugin and the deprecated one.
const unraidFixtureApps = 9
