package store

import (
	"context"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func details(t *testing.T, name string) Details {
	t.Helper()
	get, _ := fixtures(t)
	s := New(get, Options{})
	app, err := s.Find(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Details(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func envOf(s Spec) map[string]string {
	m := map[string]string{}
	for _, e := range s.Env {
		m[e.Name] = e.Value
	}
	return m
}

func TestTranslateBasicApp(t *testing.T) {
	d := details(t, "bazarr")
	s := d.Spec
	if len(d.Blockers) > 0 || len(d.Warnings) > 0 {
		t.Fatalf("bazarr: blockers %v warnings %v", d.Blockers, d.Warnings)
	}
	if s.Image != "ghcr.io/home-operations/bazarr" || !strings.Contains(s.Tag, "@sha256:") || s.Port != 30046 ||
		!s.RunAsUser || s.UID != 568 || s.GID != 568 {
		t.Fatalf("spec = %+v", s)
	}
	if !reflect.DeepEqual(s.Command, []string{"/entrypoint.sh"}) || !reflect.DeepEqual(s.Args, []string{"--port", "30046"}) {
		t.Fatalf("command %v args %v", s.Command, s.Args)
	}
	if env := envOf(s); env["PUID"] != "568" || env["UMASK"] != "002" || env["TZ"] != "" {
		t.Fatalf("env = %v", env)
	}
	if len(s.Volumes) != 1 || s.Volumes[0] != (Volume{Name: "config", Path: "/config", Size: "5Gi"}) {
		t.Fatalf("volumes = %v", s.Volumes)
	}
}

func TestTranslateRecipes(t *testing.T) {
	j := details(t, "jellyfin")
	if len(j.Blockers)+len(j.Warnings) > 0 || j.Spec.Port != 8096 || j.Spec.Media != "ro" || j.Spec.MediaPath != "/media" {
		t.Fatalf("jellyfin: %+v %v %v", j.Spec, j.Blockers, j.Warnings)
	}
	if got := len(j.Spec.Volumes); got != 3 || !j.Spec.Volumes[2].Temp || j.Spec.Volumes[1].Size != "20Gi" {
		t.Fatalf("jellyfin volumes = %+v", j.Spec.Volumes)
	}
	v := details(t, "vaultwarden")
	env := envOf(v.Spec)
	if len(v.Blockers) > 0 || env["SIGNUPS_ALLOWED"] != "true" || env["ROCKET_PORT"] != "30032" {
		t.Fatalf("vaultwarden: %v %v", v.Blockers, env)
	}
	if _, ok := env["DATABASE_URL"]; ok {
		t.Fatal("vaultwarden must run on SQLite here")
	}
}

func TestTranslateBlocksMultiImageApps(t *testing.T) {
	d := details(t, "immich")
	if len(d.Blockers) == 0 || !strings.Contains(strings.Join(d.Blockers, ";"), "redis") {
		t.Fatalf("immich must be blocked: %v", d.Blockers)
	}
}

func TestRecipesAreComplete(t *testing.T) {
	recipes := Recipes()
	if len(recipes) < 10 {
		t.Fatalf("%d recipes embedded", len(recipes))
	}
	for name, r := range recipes {
		if err := r.check(); err != nil {
			t.Error(err)
		}
		if name != r.Name {
			t.Errorf("recipe key %s != name %s", name, r.Name)
		}
	}
}

func TestValuesFollowTheClusterRules(t *testing.T) {
	spec := details(t, "jellyfin").Spec
	spec.Memory = "4Gi"
	raw, err := spec.Values("jellyfin", Cluster{Domain: "bedrock.example.com", NFSServer: "192.0.2.10",
		MediaExport: "/mnt/data/media", MediaGID: 1600, StorageClass: "bedrock-zfs", Timezone: "America/New_York"})
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		DefaultPodOptions struct {
			SecurityContext map[string]any `yaml:"securityContext"`
		} `yaml:"defaultPodOptions"`
		Controllers map[string]struct {
			Containers map[string]struct {
				Env             map[string]string
				SecurityContext struct {
					AllowPrivilegeEscalation bool `yaml:"allowPrivilegeEscalation"`
					Capabilities             struct{ Drop, Add []string }
				} `yaml:"securityContext"`
			}
		}
		Ingress     map[string]struct{ Hosts []struct{ Host string } }
		Persistence map[string]map[string]any
	}
	if err := yaml.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	c := v.Controllers["main"].Containers["main"]
	if c.SecurityContext.AllowPrivilegeEscalation || !reflect.DeepEqual(c.SecurityContext.Capabilities.Drop, []string{"ALL"}) {
		t.Fatalf("container security = %+v", c.SecurityContext)
	}
	if c.Env["TZ"] != "America/New_York" {
		t.Fatalf("empty TZ must take the Node's: %v", c.Env)
	}
	pod := v.DefaultPodOptions.SecurityContext
	if pod["runAsUser"] != 568 || !reflect.DeepEqual(pod["supplementalGroups"], []any{1600}) {
		t.Fatalf("pod security = %v", pod)
	}
	if h := v.Ingress["main"].Hosts; len(h) != 1 || h[0].Host != "jellyfin.bedrock.example.com" {
		t.Fatalf("ingress = %+v", v.Ingress)
	}
	if m := v.Persistence["media"]; m["type"] != "nfs" || m["server"] != "192.0.2.10" {
		t.Fatalf("media = %v", m)
	}
	if p := v.Persistence["config"]; p["storageClass"] != "bedrock-zfs" || p["size"] != "5Gi" {
		t.Fatalf("config volume = %v", p)
	}
	if p := v.Persistence["transcodes"]; p["type"] != "emptyDir" {
		t.Fatalf("temporary volume = %v", p)
	}
}

func TestFormRoundTrip(t *testing.T) {
	spec := details(t, "vaultwarden").Spec
	r, _ := New(nil, Options{}).Recipe("vaultwarden")
	f := NewForm(spec, &r)
	if f.Answers["signups"] != "true" || strings.Contains(f.EnvText, "SIGNUPS_ALLOWED") {
		t.Fatalf("questions must own their variables: %q %v", f.EnvText, f.Answers)
	}
	v := url.Values{"image": {spec.Image}, "tag": {spec.Tag}, "port": {strconv.Itoa(spec.Port)}, "run_as_user": {"on"},
		"uid": {"568"}, "gid": {"568"}, "env": {f.EnvText}, "q_signups": {"on"}, "q_admin_token": {""}, "expose": {"on"}}
	for i, vol := range f.Rows {
		n := strconv.Itoa(i)
		v.Set("vol_name_"+n, vol.Name)
		v.Set("vol_path_"+n, vol.Path)
		v.Set("vol_size_"+n, vol.Size)
	}
	got, err := ParseForm(v, spec, &r)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(envOf(got), envOf(spec)) || !reflect.DeepEqual(got.Volumes, spec.Volumes) || got.Port != spec.Port {
		t.Fatalf("round trip changed the spec:\n%+v\n%+v", got, spec)
	}
	raw, _ := EncodeSpec(got)
	if back, err := DecodeSpec(raw); err != nil || !reflect.DeepEqual(back, got) {
		t.Fatalf("annotation round trip: %v", err)
	}
	if _, err := DecodeSpec(""); err == nil {
		t.Fatal("a hand-edited app has no spec")
	}
}

func TestSpecRejectsUnsafeInput(t *testing.T) {
	good := details(t, "bazarr").Spec
	for name, mutate := range map[string]func(*Spec){
		"image":       func(s *Spec) { s.Image = "ghcr.io/x y" },
		"tag":         func(s *Spec) { s.Tag = "latest; rm" },
		"port":        func(s *Spec) { s.Port = 70000 },
		"uid":         func(s *Spec) { s.UID = -1 },
		"cap":         func(s *Spec) { s.Caps = []string{"SYS_ADMIN"} },
		"env name":    func(s *Spec) { s.Env = []EnvVar{{Name: "A B", Value: "x"}} },
		"vol path":    func(s *Spec) { s.Volumes = []Volume{{Name: "a", Path: "/x/../etc", Size: "1Gi"}} },
		"vol root":    func(s *Spec) { s.Volumes = []Volume{{Name: "a", Path: "/", Size: "1Gi"}} },
		"vol size":    func(s *Spec) { s.Volumes = []Volume{{Name: "a", Path: "/a", Size: "1T"}} },
		"vol media":   func(s *Spec) { s.Volumes = []Volume{{Name: "media", Path: "/a", Size: "1Gi"}} },
		"media clash": func(s *Spec) { s.Media, s.MediaPath = "ro", "/config" },
		"media mode":  func(s *Spec) { s.Media, s.MediaPath = "x", "/m" },
		"memory":      func(s *Spec) { s.Memory = "lots" },
	} {
		s := good
		mutate(&s)
		if s.Validate() == nil {
			t.Errorf("%s: accepted %+v", name, s)
		}
	}
	if err := good.Validate(); err != nil {
		t.Fatalf("translated spec must validate: %v", err)
	}
}
