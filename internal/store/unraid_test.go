package store

import (
	"context"
	"os"
	"strings"
	"testing"
)

// unraidDetails loads the Unraid fixture (real linuxserver and hotio templates) and translates one app.
func unraidDetails(t *testing.T, id string) (App, Details) {
	t.Helper()
	get, _ := fixtures(t)
	s := New(get, Options{MediaGID: 1600})
	a, err := s.Find(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Details(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	return a, d
}

func TestUnraidFeedSkipsPluginsAndDeprecatedAndKeepsMaintainersApart(t *testing.T) {
	get, _ := fixtures(t)
	apps, err := New(get, Options{}).Apps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ur := Search(apps, "", "", Unraid)
	if len(ur) != unraidFixtureApps {
		t.Fatalf("unraid apps = %d, want %d", len(ur), unraidFixtureApps)
	}
	ids := map[string]App{}
	for _, a := range ur {
		ids[a.ID] = a
		if strings.Contains(a.ID, "budge") || strings.Contains(a.ID, "unraid-update") {
			t.Errorf("%s must be left out (deprecated or plugin)", a.ID)
		}
	}
	lsio, hotio := ids["ur-jellyfin-linuxserver"], ids["ur-jellyfin-hotio"]
	if lsio.Name != "jellyfin" || hotio.Name != "jellyfin" || lsio.Maintainer != "linuxserver" {
		t.Fatalf("both jellyfin templates must stay, apart: %+v / %+v", lsio, hotio)
	}
	if !strings.HasPrefix(lsio.Icon, "https://raw.githubusercontent.com/") || hotio.Icon != "" {
		t.Fatalf("icons: GitHub allowed, the maintainer's own site not: %q %q", lsio.Icon, hotio.Icon)
	}
	if !contains(lsio.Categories, "Media Server") || lsio.Downloads == 0 || lsio.Description == "" {
		t.Fatalf("metadata = %+v", lsio)
	}
	// Same title: TrueNAS first, then the most pulled template.
	var order []string
	for _, a := range Search(apps, "jellyfin", "", "") {
		order = append(order, a.ID)
	}
	if got := strings.Join(order, ","); !strings.HasPrefix(got, "jellyfin,ur-jellyfin-linuxserver") {
		t.Fatalf("order = %s", got)
	}
}

func TestUnraidJellyfinBecomesVolumesAndMedia(t *testing.T) {
	_, d := unraidDetails(t, "ur-jellyfin-linuxserver")
	s := d.Spec
	if len(d.Blockers) > 0 || s.Image != "lscr.io/linuxserver/jellyfin" || s.Tag != "latest" || s.Port != 8096 {
		t.Fatalf("spec = %+v blockers %v", s, d.Blockers)
	}
	if len(s.Volumes) != 1 || s.Volumes[0].Path != "/config" || s.Media != "rw" || s.MediaPath != "/data" {
		t.Fatalf("appdata must be a volume, /data/tvshows and /data/movies one media mount at /data: %+v", s)
	}
	env := envOf(s)
	if env["PUID"] != "568" || env["PGID"] != "1600" || env["UMASK"] != "002" || s.GID != 1600 {
		t.Fatalf("Unraid's 99:100 must become 568 and the media group: %v gid %d", env, s.GID)
	}
	if s.RunAsUser || strings.Join(s.Caps, ",") != "CHOWN,DAC_OVERRIDE,FOWNER,SETGID,SETUID" {
		t.Fatalf("an s6 image starts as root and needs SETUID/SETGID to drop to PUID:PGID: %+v", s)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Values("jellyfin", Cluster{Domain: "bedrock.example.org", NFSServer: "192.0.2.10",
		MediaExport: "/mnt/data/media", MediaGID: 1600, StorageClass: "bedrock-zfs", Timezone: "Etc/UTC"}); err != nil {
		t.Fatal(err)
	}
}

func TestUnraidTranslationRules(t *testing.T) {
	for id, want := range map[string]struct {
		blocker, warning string
	}{
		"ur-plex-linuxserver":              {blocker: "needs host networking"},
		"ur-kasm-linuxserver":              {blocker: "runs privileged"},
		"ur-fail2ban-linuxserver":          {blocker: "needs capability NET_RAW"},
		"ur-jellyfin-hotio":                {blocker: "needs capability NET_ADMIN"},
		"ur-sealskin-linuxserver":          {blocker: "needs the Docker socket"},
		"ur-sonarr-linuxserver":            {warning: "mounted at /data instead"},
		"ur-airsonic-advanced-linuxserver": {warning: "Optional device /dev/snd left out"},
		"ur-altus-linuxserver":             {warning: "serves HTTPS itself"},
	} {
		_, d := unraidDetails(t, id)
		joined := strings.Join(d.Blockers, "; ")
		if want.blocker != "" && !strings.Contains(joined, want.blocker) {
			t.Errorf("%s: blockers %q, want %q", id, joined, want.blocker)
		}
		if want.blocker == "" && joined != "" {
			t.Errorf("%s: unexpected blockers %q", id, joined)
		}
		if w := strings.Join(d.Warnings, " "); want.warning != "" && !strings.Contains(w, want.warning) {
			t.Errorf("%s: warnings %q, want %q", id, w, want.warning)
		}
	}
	_, altus := unraidDetails(t, "ur-altus-linuxserver")
	if v := altus.Spec.Volumes; len(v) != 2 || v[1].Path != "/dev/shm" || !v[1].Temp {
		t.Fatalf("--shm-size must become a temporary /dev/shm: %+v", v)
	}
	_, hotio := unraidDetails(t, "ur-jellyfin-hotio")
	if envOf(hotio.Spec)["VPN_ENABLED"] != "false" {
		t.Fatal("a dropdown default (false|true) must become its first option")
	}
}

func TestShellFields(t *testing.T) {
	got, ok := shellFields(`--cap-add=NET_ADMIN -e "A=b c" --x 'y z' a\ b`)
	if !ok || strings.Join(got, "|") != "--cap-add=NET_ADMIN|-e|A=b c|--x|y z|a b" {
		t.Fatalf("got %q", got)
	}
	if _, ok := shellFields(`--entrypoint "sh`); ok {
		t.Fatal("an unclosed quote must fail")
	}
}

// TestUnraidSurvey translates every template of a downloaded feed (UNRAID_FEED=path) and reports how many
// install; it is a maintenance aid, skipped in normal runs.
func TestUnraidSurvey(t *testing.T) {
	path := os.Getenv("UNRAID_FEED")
	if path == "" {
		t.Skip("set UNRAID_FEED to a downloaded applicationFeed.json")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	apps, err := parseUnraid(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	reasons, ok := map[string]int{}, 0
	for _, a := range apps {
		d := translateUnraid(a, Options{MediaGID: 1600})
		d.finish(nil)
		if len(d.Blockers) == 0 && d.Spec.Validate() == nil {
			ok++
		}
		for _, b := range d.Blockers {
			reasons[b]++
		}
	}
	t.Logf("%d templates, %d installable; blockers: %v", len(apps), ok, reasons)
}
