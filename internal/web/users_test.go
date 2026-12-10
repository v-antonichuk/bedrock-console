package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// /etc/passwd on bedrock-01 (admin renamed) plus one NAS user, and pdbedit -L -v for that user.
const passwdFile = `root:x:0:0:root:/root:/bin/bash
admin:x:1000:1000:admin,,,:/home/admin:/bin/bash
bedrock:x:1500:1500::/nonexistent:/usr/sbin/nologin
alice:x:3000:1600:Alice Doe:/nonexistent:/usr/sbin/nologin
`

const pdbeditAlice = "Unix username:        alice\nAccount Flags:        [U          ]\n"

// Input records a stdin-fed command; the secret itself is kept apart from the command list.
func (z *zfsNode) Input(_ context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.changes = append(z.changes, name+" "+strings.Join(args, " "))
	z.stdin = append(z.stdin, string(stdin))
	return nil, nil
}

const nasPassword = "a long nas password"

func TestUsersPageAndCreate(t *testing.T) {
	srv, node := newWritableServer(t)
	c := client(srv)
	ck := login(t, c, srv)
	code, body := get(t, c, srv, "/users", ck)
	if code != http.StatusOK || !strings.Contains(body, "<th scope=\"row\">alice</th>") || strings.Contains(body, ">admin<") {
		t.Fatalf("users page: %d", code)
	}
	csrf := csrfOf(t, body)

	resp := post(t, c, srv, "/users/new", url.Values{"csrf": {csrf}, "name": {"bob"}, "password": {nasPassword},
		"confirm": {nasPassword + "x"}}, ck, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("mismatched passwords: %d", resp.StatusCode)
	}
	resp = post(t, c, srv, "/users/new", url.Values{"csrf": {csrf}, "name": {"bob"}, "full_name": {"Bob"},
		"password": {nasPassword}, "confirm": {nasPassword}}, ck, true)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/users?created=bob" {
		t.Fatalf("create: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp = post(t, c, srv, "/users/enable", url.Values{"csrf": {csrf}, "name": {"alice"}, "enabled": {"false"}}, ck, true)
	resp.Body.Close()
	resp = post(t, c, srv, "/users/delete", url.Values{"csrf": {csrf}, "name": {"admin"}, "confirm": {"admin"}}, ck, true)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(b), "not a NAS user managed here") {
		t.Errorf("delete admin: %d", resp.StatusCode)
	}
	want := []string{"useradd --uid 3001 --gid bedrock-nas --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin --comment Bob bob",
		"smbpasswd -s -a bob", "smbpasswd -d alice"}
	if got := node.got(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("changes:\n got %q\nwant %q", got, want)
	}
	if len(node.stdin) != 1 || node.stdin[0] != nasPassword+"\n"+nasPassword+"\n" {
		t.Errorf("stdin = %q", node.stdin)
	}
}
