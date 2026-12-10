package helper

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
)

type passwdEntry struct {
	name, gecos string
	uid         int
}

func (u *Users) passwd() ([]passwdEntry, error) {
	raw, err := os.ReadFile(u.PasswdPath)
	if err != nil {
		return nil, err
	}
	var out []passwdEntry
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		f := strings.Split(sc.Text(), ":")
		if len(f) < 7 {
			continue
		}
		uid, _ := strconv.Atoi(f[2])
		out = append(out, passwdEntry{name: f[0], uid: uid, gecos: strings.SplitN(f[4], ",", 2)[0]})
	}
	return out, sc.Err()
}

// List returns the managed accounts with their Samba state.
func (u *Users) List(ctx context.Context) ([]NASUser, error) {
	if err := u.ready(); err != nil {
		return nil, err
	}
	entries, err := u.passwd()
	if err != nil {
		return nil, err
	}
	out, err := u.Run.Run(ctx, "pdbedit", "-L", "-v")
	if err != nil {
		return nil, err
	}
	flags := parsePdbedit(out)
	var users []NASUser
	for _, e := range entries {
		if !u.inRange(e.uid) {
			continue
		}
		f, smb := flags[e.name]
		users = append(users, NASUser{Name: e.name, UID: e.uid, FullName: e.gecos, Samba: smb,
			Disabled: strings.Contains(f, "D")})
	}
	slices.SortFunc(users, func(a, b NASUser) int { return strings.Compare(a.Name, b.Name) })
	return users, nil
}

// parsePdbedit maps "Unix username" to "Account Flags" from pdbedit -L -v (no hashes in this output).
func parsePdbedit(out []byte) map[string]string {
	flags := map[string]string{}
	var user string
	for line := range strings.SplitSeq(string(out), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "Unix username":
			user = strings.TrimSpace(v)
		case "Account Flags":
			if user != "" {
				flags[user] = strings.Trim(strings.TrimSpace(v), "[]")
			}
		}
	}
	return flags
}
