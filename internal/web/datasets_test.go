package web

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/v-antonichuk/bedrock-console/internal/helper"
	"github.com/v-antonichuk/bedrock-console/internal/source"
)

// zfsNode replays the captured commands plus the few a change needs, and records every change (process boundary).
type zfsNode struct {
	mu      sync.Mutex
	changes []string
	stdin   []string
}

var changeAnswers = map[string]string{
	"zfs list -H -o name data/media":                            "data/media\n",
	"zfs list -H -o name apps/engine":                           "apps/engine\n",
	"zfs get -H -o value mountpoint data/media/movies":          "/mnt/data/media/movies\n",
	"zfs get -H -o value mountpoint data/avp":                   "/mnt/data/avp\n",
	"zfs list -H -o name -t filesystem,volume -r -d 1 data/avp": "data/avp\n",
	"zfs list -H -o name -t snapshot -d 1 data/avp":             "data/avp@autosnap_2026-12-10_00:00:01_daily\n",
	"zfs get -H -o property,value,source compression,quota,recordsize,atime data/avp": "compression\tlz4\tinherited from data\n" +
		"quota\tnone\tdefault\nrecordsize\t128K\tdefault\natime\toff\tlocal\n",
}

func (z *zfsNode) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	if cmd == "pdbedit -L -v" {
		return []byte(pdbeditAlice), nil
	}
	for _, verb := range []string{"zfs create ", "zfs set ", "zfs inherit ", "zfs destroy ", "useradd ", "userdel ", "smbpasswd "} {
		if strings.HasPrefix(cmd, verb) {
			z.mu.Lock()
			z.changes = append(z.changes, cmd)
			z.mu.Unlock()
			return nil, nil
		}
	}
	if out, ok := changeAnswers[cmd]; ok {
		return []byte(out), nil
	}
	return commands.Run(ctx, name, args...)
}

func (z *zfsNode) got() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return append([]string(nil), z.changes...)
}

// newWritableServer is newTestServer plus a real helper on a Unix socket, with bedrock-01's policy.
func newWritableServer(t *testing.T) (*httptest.Server, *zfsNode) {
	me, _ := user.Current()
	grp, _ := user.LookupGroupId(me.Gid)
	dir, err := os.MkdirTemp("/tmp", "bcw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	node := &zfsNode{}
	pol := &helper.Policy{Socket: filepath.Join(dir, "h.sock"), ClientUID: 1000, ClientGID: os.Getgid(),
		Pools: []string{"data", "apps"}, Protected: []string{"data/media", "apps/appdata", "apps/stacks"},
		Reserved: []string{"apps/engine", "data/backups"},
		Presets:  map[string]helper.Preset{"share": {User: me.Username, Group: grp.Name, Mode: "2775"}}}
	pol.UserGroup, pol.UserUIDMin, pol.UserUIDMax = "bedrock-nas", 3000, 3999
	passwd := filepath.Join(dir, "passwd")
	if err := os.WriteFile(passwd, []byte(passwdFile), 0o600); err != nil {
		t.Fatal(err)
	}
	hs := &helper.Server{Policy: pol, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Users:   &helper.Users{Policy: pol, Run: node, Input: node.Input, PasswdPath: passwd},
		PeerUID: func(net.Conn) (int, error) { return 1000, nil },
		Datasets: &helper.Datasets{Policy: pol, Run: node,
			Shares: source.Shares{Run: commands, EtabPath: filepath.Join(srcData, "etab.txt")},
			Chown:  func(string, int, int) error { return nil }, Chmod: func(string, os.FileMode) error { return nil }}}
	l, err := hs.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = hs.Serve(ctx, l) }()
	srv := newTestServerWith(t, fakeProm(t).URL, func(s *Server) {
		s.ZFS = source.ZFS{Run: node}
		s.Helper = &helper.Client{Socket: pol.Socket}
	})
	return srv, node
}

func csrfOf(t *testing.T, body string) string {
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no CSRF token on the page")
	}
	return m[1]
}

func TestStorageShowsWhatMayChange(t *testing.T) {
	srv, _ := newWritableServer(t)
	c := client(srv)
	ck := login(t, c, srv)
	code, body := get(t, c, srv, "/storage", ck)
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	// html/template escapes "/" in query values, so links read name=data%2favp.
	for _, want := range []string{`href="/storage/new"`, `href="/storage/edit?name=data%2favp"`,
		`href="/storage/delete?name=data%2favp"`, `href="/storage/new?parent=data%2fmedia"`} {
		if !strings.Contains(body, want) {
			t.Errorf("storage page lacks %s", want)
		}
	}
	for _, never := range []string{`edit?name=data%2fmedia"`, `delete?name=data%2fmedia"`, "delete?name=apps%2fengine",
		"delete?name=data%2fbackups", "parent=apps%2fengine", "parent=data%2fbackups", "name=data%2f.system"} {
		if strings.Contains(body, never) {
			t.Errorf("storage page offers %s", never)
		}
	}
}

func TestCreateEditDeleteThroughTheHelper(t *testing.T) {
	srv, node := newWritableServer(t)
	c := client(srv)
	ck := login(t, c, srv)
	_, body := get(t, c, srv, "/storage/new?parent=data/media", ck)
	csrf := csrfOf(t, body)

	resp := post(t, c, srv, "/storage/new", url.Values{"csrf": {csrf}, "parent": {"data/media"}, "name": {"movies"},
		"preset": {"share"}, "compression": {"zstd"}, "recordsize": {"1M"}, "atime": {"inherit"}, "quota": {"500g"}}, ck, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/storage?created=data%2Fmedia%2Fmovies" {
		t.Fatalf("create: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	resp = post(t, c, srv, "/storage/new", url.Values{"csrf": {csrf}, "parent": {"apps/engine"}, "name": {"x"},
		"preset": {"share"}}, ck, true)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(b), "reserved for the platform") {
		t.Errorf("reserved parent: %d", resp.StatusCode)
	}

	resp = post(t, c, srv, "/storage/edit", url.Values{"csrf": {csrf}, "name": {"data/avp"}, "compression": {"inherit"},
		"recordsize": {"inherit"}, "atime": {"off"}, "quota": {"1T"}}, ck, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("edit: %d", resp.StatusCode)
	}

	_, body = get(t, c, srv, "/storage/delete?name=data/avp", ck)
	if !strings.Contains(body, "<strong>1 snapshots</strong>") {
		t.Error("delete page does not warn about the snapshot")
	}
	resp = post(t, c, srv, "/storage/delete", url.Values{"csrf": {csrf}, "name": {"data/avp"}, "snapshots": {"1"},
		"confirm": {"data/av"}}, ck, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("wrong confirmation: %d", resp.StatusCode)
	}
	resp = post(t, c, srv, "/storage/delete", url.Values{"csrf": {csrf}, "name": {"data/avp"}, "snapshots": {"1"},
		"confirm": {"data/avp"}}, ck, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("delete: %d", resp.StatusCode)
	}

	want := []string{"zfs create -o compression=zstd -o quota=500G -o recordsize=1M data/media/movies",
		"zfs set quota=1T data/avp", "zfs destroy -r data/avp"}
	if got := node.got(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("zfs changes:\n got %q\nwant %q", got, want)
	}
}

func TestChangesNeedCSRFAndRefuseSharedData(t *testing.T) {
	srv, node := newWritableServer(t)
	c := client(srv)
	ck := login(t, c, srv)
	resp := post(t, c, srv, "/storage/delete", url.Values{"name": {"data/avp"}, "confirm": {"data/avp"}}, ck, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("no CSRF: %d", resp.StatusCode)
	}
	code, body := get(t, c, srv, "/storage/delete?name=data/media", ck)
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "managed by Ansible") {
		t.Errorf("delete page for data/media: %d", code)
	}
	if got := node.got(); len(got) != 0 {
		t.Errorf("changes ran: %q", got)
	}
}

func TestHelperDownKeepsPagesReadOnly(t *testing.T) {
	srv := newTestServerWith(t, fakeProm(t).URL, func(s *Server) {
		s.Helper = &helper.Client{Socket: filepath.Join(t.TempDir(), "missing.sock")}
	})
	c := client(srv)
	ck := login(t, c, srv)
	_, body := get(t, c, srv, "/storage", ck)
	if !strings.Contains(body, "privileged helper is not running") || strings.Contains(body, "/storage/new") {
		t.Error("storage page does not say changes are unavailable")
	}
}
