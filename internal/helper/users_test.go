package helper

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// /etc/passwd on bedrock-01 (admin renamed) plus one NAS user.
const passwdFile = `root:x:0:0:root:/root:/bin/bash
admin:x:1000:1000:admin,,,:/home/admin:/bin/bash
bedrock:x:1500:1500::/nonexistent:/usr/sbin/nologin
console:x:997:985::/nonexistent:/usr/sbin/nologin
alice:x:3000:1600:Alice Doe:/nonexistent:/usr/sbin/nologin
`

// pdbedit -L -v for alice, disabled (shape of Samba 4.22's output, no hashes).
const pdbeditAlice = `---------------
Unix username:        alice
NT username:
Account Flags:        [DU         ]
User SID:             S-1-5-21-0-0-0-1000
`

type userNode struct {
	calls []string
	stdin []string
	fail  string
}

func (n *userNode) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	n.calls = append(n.calls, cmd)
	if cmd == "pdbedit -L -v" {
		return []byte(pdbeditAlice), nil
	}
	return nil, nil
}

func (n *userNode) Input(_ context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	n.calls = append(n.calls, cmd)
	n.stdin = append(n.stdin, string(stdin))
	if n.fail != "" && strings.HasPrefix(cmd, n.fail) {
		return nil, errors.New("smbpasswd failed")
	}
	return nil, nil
}

func newUsers(t *testing.T, n *userNode) *Users {
	p := filepath.Join(t.TempDir(), "passwd")
	if err := os.WriteFile(p, []byte(passwdFile), 0o600); err != nil {
		t.Fatal(err)
	}
	pol := testPolicy(t)
	pol.UserGroup, pol.UserUIDMin, pol.UserUIDMax = "bedrock-nas", 3000, 3999
	return &Users{Policy: pol, Run: n, Input: n.Input, PasswdPath: p}
}

const goodPassword = "correct horse battery"

func TestListShowsOnlyManagedUsers(t *testing.T) {
	users, err := newUsers(t, &userNode{}).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0] != (NASUser{Name: "alice", UID: 3000, FullName: "Alice Doe", Samba: true, Disabled: true}) {
		t.Errorf("users = %+v", users)
	}
}

func TestCreatePassesThePasswordOnStdinOnly(t *testing.T) {
	n := &userNode{}
	uid, err := newUsers(t, n).Create(context.Background(), UserArgs{Name: "bob", FullName: "Bob", Password: goodPassword})
	if err != nil || uid != 3001 {
		t.Fatalf("Create = %d, %v", uid, err)
	}
	want := []string{"useradd --uid 3001 --gid bedrock-nas --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin --comment Bob bob",
		"smbpasswd -s -a bob"}
	if strings.Join(n.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q", n.calls)
	}
	if len(n.stdin) != 1 || n.stdin[0] != goodPassword+"\n"+goodPassword+"\n" {
		t.Errorf("stdin = %q", n.stdin)
	}
	for _, c := range n.calls {
		if strings.Contains(c, goodPassword) {
			t.Errorf("password in argv: %q", c)
		}
	}
}

func TestCreateRollsBackWhenSambaFails(t *testing.T) {
	n := &userNode{fail: "smbpasswd"}
	if _, err := newUsers(t, n).Create(context.Background(), UserArgs{Name: "bob", Password: goodPassword}); err == nil {
		t.Fatal("Create succeeded")
	}
	if n.calls[len(n.calls)-1] != "userdel bob" {
		t.Errorf("no rollback: %q", n.calls)
	}
}

func TestUserRefusals(t *testing.T) {
	u := newUsers(t, &userNode{})
	ctx := context.Background()
	for _, a := range []UserArgs{
		{Name: "Bob", Password: goodPassword},         // uppercase
		{Name: "bob;id", Password: goodPassword},      // shell characters
		{Name: "bob", Password: "short"},              // too short
		{Name: "bob", Password: goodPassword + "\nx"}, // line break
		{Name: "bob", FullName: "a:b", Password: goodPassword},
		{Name: "alice", Password: goodPassword},          // exists
		{Name: "bob", UID: 3000, Password: goodPassword}, // uid taken
		{Name: "bob", UID: 1001, Password: goodPassword}, // outside the range
	} {
		if _, err := u.Create(ctx, a); err == nil {
			t.Errorf("Create(%q, uid %d) succeeded", a.Name, a.UID)
		}
	}
	for _, name := range []string{"admin", "bedrock", "root", "nobody"} {
		if err := u.Delete(ctx, name); err == nil {
			t.Errorf("Delete(%q) succeeded", name)
		}
		if err := u.SetPassword(ctx, PasswordArgs{Name: name, Password: goodPassword}); err == nil {
			t.Errorf("SetPassword(%q) succeeded", name)
		}
	}
}

func TestDeleteAndEnable(t *testing.T) {
	n := &userNode{}
	u := newUsers(t, n)
	if err := u.SetEnabled(context.Background(), EnableArgs{Name: "alice", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := u.Delete(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	want := "smbpasswd -e alice|pdbedit -L -v|smbpasswd -x alice|userdel alice"
	if got := strings.Join(n.calls, "|"); got != want {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

func TestLogRedactsPasswords(t *testing.T) {
	var buf syncBuffer
	pol := testPolicy(t)
	dir, err := os.MkdirTemp("/tmp", "bcu")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	pol.Socket, pol.ClientUID, pol.ClientGID = filepath.Join(dir, "h.sock"), 1000, os.Getgid()
	users := newUsers(t, &userNode{})
	users.Policy = pol
	pol.UserGroup, pol.UserUIDMin, pol.UserUIDMax = "bedrock-nas", 3000, 3999
	s := &Server{Policy: pol, Users: users, Log: slog.New(slog.NewTextHandler(&buf, nil)),
		PeerUID: func(net.Conn) (int, error) { return 1000, nil }}
	l, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = s.Serve(ctx, l) }()
	c := &Client{Socket: pol.Socket}
	var uid int
	if err := c.Call(ctx, "user.create", UserArgs{Name: "bob", Password: goodPassword}, &uid); err != nil || uid != 3001 {
		t.Fatalf("user.create = %d, %v", uid, err)
	}
	log := buf.String()
	if strings.Contains(log, goodPassword) || !strings.Contains(log, "[redacted]") || !strings.Contains(log, "user.create") {
		t.Errorf("log = %s", log)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }
