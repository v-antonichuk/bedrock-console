package helper

import (
	"context"
	"errors"
	"os"
	"os/user"
	"strings"
	"testing"

	"github.com/v-antonichuk/bedrock-console/internal/source"
)

// Datasets and shares as they exist on bedrock-01 (Ansible inventory, v0.21.0).
func testPolicy(t *testing.T) *Policy {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	g, err := user.LookupGroupId(me.Gid)
	if err != nil {
		t.Fatal(err)
	}
	return &Policy{
		Socket: "/run/bedrock-console/helper.sock", ClientUID: 1000, ClientGID: 1000,
		Pools:     []string{"data", "apps"},
		Protected: []string{"data/media", "data/backups", "data/backups/apps", "apps/appdata", "apps/stacks"},
		Reserved:  []string{"apps/engine"},
		Presets:   map[string]Preset{"share": {User: me.Username, Group: g.Name, Mode: "2775"}},
	}
}

// fakeZFS answers zfs commands from a table and records every call (process boundary).
type fakeZFS struct {
	answers map[string]string
	calls   []string
}

func (f *fakeZFS) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, cmd)
	if out, ok := f.answers[cmd]; ok {
		return []byte(out), nil
	}
	if strings.HasPrefix(cmd, "zfs create ") || strings.HasPrefix(cmd, "zfs set ") ||
		strings.HasPrefix(cmd, "zfs inherit ") || strings.HasPrefix(cmd, "zfs destroy ") {
		return nil, nil
	}
	if cmd == "testparm -s --suppress-prompt" {
		return []byte("[media]\n\tpath = /mnt/data/media\n\tread only = No\n"), nil
	}
	return nil, errors.New("dataset does not exist")
}

func newDatasets(t *testing.T, f *fakeZFS) (*Datasets, *[]string) {
	var owned []string
	etab := t.TempDir() + "/etab"
	if err := os.WriteFile(etab, []byte("/mnt/data/media\t192.0.2.0/24(rw,sync,root_squash)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Datasets{
		Policy: testPolicy(t), Run: f, Shares: source.Shares{Run: f, EtabPath: etab},
		Chown: func(p string, _, _ int) error { owned = append(owned, "chown "+p); return nil },
		Chmod: func(p string, m os.FileMode) error { owned = append(owned, "chmod "+p+" "+m.String()); return nil },
	}, &owned
}

func TestPolicyBoundaries(t *testing.T) {
	p := testPolicy(t)
	for _, tc := range []struct {
		name           string
		create, modify bool
	}{
		{"data", true, false},             // pool root: children yes, edit no
		{"data/media", true, false},       // Ansible-owned: children yes, edit no
		{"data/media/movies", true, true}, // user dataset
		{"data/avp", true, true},          // pre-existing unmanaged dataset
		{"apps/engine", false, false},     // platform internals
		{"apps/engine/docker", false, false},
		{"tank/x", false, false},      // not an allowed pool
		{"data/../etc", false, false}, // bad syntax
		{"data/-x", false, false},
	} {
		if got := p.CanCreateUnder(tc.name) == nil; got != tc.create {
			t.Errorf("CanCreateUnder(%q) = %v, want %v", tc.name, got, tc.create)
		}
		if got := p.CanModify(tc.name) == nil; got != tc.modify {
			t.Errorf("CanModify(%q) = %v, want %v", tc.name, got, tc.modify)
		}
	}
}

func TestCreateRunsZfsAndAppliesPreset(t *testing.T) {
	f := &fakeZFS{answers: map[string]string{
		"zfs list -H -o name data/media":                   "data/media\n",
		"zfs get -H -o value mountpoint data/media/movies": "/mnt/data/media/movies\n",
	}}
	d, owned := newDatasets(t, f)
	name, err := d.Create(context.Background(), CreateArgs{Parent: "data/media", Name: "movies", Preset: "share",
		Props: Props{Compression: "zstd", Quota: "500G", Atime: "inherit"}})
	if err != nil || name != "data/media/movies" {
		t.Fatalf("Create = %q, %v", name, err)
	}
	if !contains(f.calls, "zfs create -o compression=zstd -o quota=500G data/media/movies") {
		t.Errorf("calls = %q", f.calls)
	}
	if got := strings.Join(*owned, "; "); got != "chown /mnt/data/media/movies; chmod /mnt/data/media/movies grwxrwxr-x" {
		t.Errorf("ownership = %q", got)
	}
}

func TestCreateRefusals(t *testing.T) {
	d, _ := newDatasets(t, &fakeZFS{answers: map[string]string{"zfs list -H -o name data": "data\n"}})
	for _, a := range []CreateArgs{
		{Parent: "apps/engine", Name: "x", Preset: "share"},
		{Parent: "data", Name: "a b", Preset: "share"},
		{Parent: "data", Name: "x", Preset: "root"},
		{Parent: "data", Name: "x", Preset: "share", Props: Props{Quota: "1e9"}},
		{Parent: "data", Name: "x", Preset: "share", Props: Props{Compression: "lz4; rm -rf /"}},
		{Parent: "data/missing", Name: "x", Preset: "share"},
	} {
		if _, err := d.Create(context.Background(), a); err == nil {
			t.Errorf("Create(%+v) succeeded, want refusal", a)
		}
	}
}

func TestUpdateSetsAndInherits(t *testing.T) {
	f := &fakeZFS{}
	d, _ := newDatasets(t, f)
	err := d.Update(context.Background(), UpdateArgs{Name: "data/avp", Props: Props{Quota: "none", Compression: "inherit"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"zfs set quota=none data/avp", "zfs inherit compression data/avp"}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q, want %q", f.calls, want)
	}
	if err := d.Update(context.Background(), UpdateArgs{Name: "data/media", Props: Props{Quota: "1T"}}); err == nil {
		t.Error("Update of an Ansible dataset succeeded")
	}
}

func TestDestroyGuards(t *testing.T) {
	base := map[string]string{
		"zfs list -H -o name -t filesystem,volume -r -d 1 data/avp": "data/avp\n",
		"zfs list -H -o name -t snapshot -d 1 data/avp":             "data/avp@a\ndata/avp@b\n",
		"zfs get -H -o value mountpoint data/avp":                   "/mnt/data/avp\n",
	}
	f := &fakeZFS{answers: base}
	d, _ := newDatasets(t, f)
	if err := d.Destroy(context.Background(), DestroyArgs{Name: "data/avp", Snapshots: 1}); err == nil {
		t.Error("destroy with a stale snapshot count succeeded")
	}
	if err := d.Destroy(context.Background(), DestroyArgs{Name: "data/avp", Snapshots: 2}); err != nil {
		t.Fatal(err)
	}
	if !contains(f.calls, "zfs destroy -r data/avp") {
		t.Errorf("calls = %q", f.calls)
	}

	shared := &fakeZFS{answers: map[string]string{
		"zfs list -H -o name -t filesystem,volume -r -d 1 data/media/x": "data/media/x\n",
		"zfs list -H -o name -t snapshot -d 1 data/media/x":             "",
		"zfs get -H -o value mountpoint data/media/x":                   "/mnt/data/media\n",
	}}
	d, _ = newDatasets(t, shared)
	err := d.Destroy(context.Background(), DestroyArgs{Name: "data/media/x"})
	if err == nil || !strings.Contains(err.Error(), "smb:media") || !strings.Contains(err.Error(), "nfs:/mnt/data/media") {
		t.Errorf("destroy of a shared dataset: err = %v", err)
	}

	parent := &fakeZFS{answers: map[string]string{
		"zfs list -H -o name -t filesystem,volume -r -d 1 data/avp": "data/avp\ndata/avp/docs\n",
		"zfs list -H -o name -t snapshot -d 1 data/avp":             "",
		"zfs get -H -o value mountpoint data/avp":                   "/mnt/data/avp\n",
	}}
	d, _ = newDatasets(t, parent)
	if err := d.Destroy(context.Background(), DestroyArgs{Name: "data/avp"}); err == nil ||
		!strings.Contains(err.Error(), "child datasets") {
		t.Errorf("destroy of a dataset with children: err = %v", err)
	}
	for _, c := range parent.calls {
		if strings.HasPrefix(c, "zfs destroy") {
			t.Errorf("ran %q", c)
		}
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
