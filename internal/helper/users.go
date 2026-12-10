package helper

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/v-antonichuk/bedrock-console/internal/source"
)

// NASUser is a Samba login the Console manages (uid inside the policy range).
type NASUser struct {
	Name     string `json:"name"`
	UID      int    `json:"uid"`
	FullName string `json:"full_name"`
	Samba    bool   `json:"samba"`    // has a Samba password
	Disabled bool   `json:"disabled"` // Samba account flag D
}

// UserArgs creates a user; UID 0 picks the next free uid in the range.
type UserArgs struct {
	Name     string `json:"name"`
	FullName string `json:"full_name"`
	UID      int    `json:"uid"`
	Password string `json:"password"`
}

// PasswordArgs sets a Samba password.
type PasswordArgs struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// EnableArgs enables or disables the Samba account.
type EnableArgs struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

// Users manages NAS accounts: Linux accounts without login plus a Samba password (sent on stdin only).
type Users struct {
	Policy     *Policy
	Run        source.Runner
	Input      func(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)
	PasswdPath string
}

var (
	userName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	fullName = regexp.MustCompile(`^[\p{L}\p{N} .'_-]{0,64}$`)
)

func (u *Users) inRange(uid int) bool {
	return uid >= u.Policy.UserUIDMin && uid <= u.Policy.UserUIDMax
}

func (u *Users) ready() error {
	if u.Policy.UserGroup == "" {
		return errors.New("NAS users are not enabled in the helper policy")
	}
	return nil
}

// managed returns an error unless name is an account in the managed uid range.
func (u *Users) managed(name string) error {
	if err := u.ready(); err != nil {
		return err
	}
	entries, err := u.passwd()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.name == name {
			if !u.inRange(e.uid) {
				return fmt.Errorf("%q (uid %d) is not a NAS user managed here", name, e.uid)
			}
			return nil
		}
	}
	return fmt.Errorf("no user %q", name)
}

func validPassword(p string) error {
	switch {
	case len(p) < 12:
		return errors.New("the password needs at least 12 characters")
	case len(p) > 128:
		return errors.New("the password may have at most 128 characters")
	case strings.ContainsAny(p, "\r\n\x00"):
		return errors.New("the password may not contain line breaks")
	}
	return nil
}

func (u *Users) setSambaPassword(ctx context.Context, name, password string) error {
	pw := []byte(password + "\n" + password + "\n")
	_, err := u.Input(ctx, pw, "smbpasswd", "-s", "-a", name)
	return err
}

// Create adds the Linux account (no login, primary group from the policy) and its Samba password.
func (u *Users) Create(ctx context.Context, a UserArgs) (int, error) {
	if err := u.ready(); err != nil {
		return 0, err
	}
	switch {
	case !userName.MatchString(a.Name):
		return 0, errors.New("user names start with a lowercase letter or '_' and use only a-z, 0-9, '_' or '-' (max 32)")
	case !fullName.MatchString(a.FullName):
		return 0, errors.New("the full name may use letters, digits, spaces and . ' _ - (max 64)")
	}
	if err := validPassword(a.Password); err != nil {
		return 0, err
	}
	entries, err := u.passwd()
	if err != nil {
		return 0, err
	}
	used := map[int]bool{}
	for _, e := range entries {
		if e.name == a.Name {
			return 0, fmt.Errorf("user %q already exists", a.Name)
		}
		used[e.uid] = true
	}
	uid := a.UID
	if uid == 0 {
		for uid = u.Policy.UserUIDMin; used[uid] && uid <= u.Policy.UserUIDMax; uid++ {
		}
	}
	switch {
	case !u.inRange(uid):
		return 0, fmt.Errorf("uid must be between %d and %d", u.Policy.UserUIDMin, u.Policy.UserUIDMax)
	case used[uid]:
		return 0, fmt.Errorf("uid %d is taken", uid)
	}
	if _, err := u.Run.Run(ctx, "useradd", "--uid", strconv.Itoa(uid), "--gid", u.Policy.UserGroup,
		"--no-create-home", "--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin",
		"--comment", a.FullName, a.Name); err != nil {
		return 0, err
	}
	if err := u.setSambaPassword(ctx, a.Name, a.Password); err != nil {
		_, _ = u.Run.Run(ctx, "userdel", a.Name) // no half-created accounts
		return 0, err
	}
	return uid, nil
}

// SetPassword sets a new Samba password.
func (u *Users) SetPassword(ctx context.Context, a PasswordArgs) error {
	if err := u.managed(a.Name); err != nil {
		return err
	}
	if err := validPassword(a.Password); err != nil {
		return err
	}
	return u.setSambaPassword(ctx, a.Name, a.Password)
}

// SetEnabled enables or disables the Samba account; the Linux account never logs in anyway.
func (u *Users) SetEnabled(ctx context.Context, a EnableArgs) error {
	if err := u.managed(a.Name); err != nil {
		return err
	}
	flag := "-d"
	if a.Enabled {
		flag = "-e"
	}
	_, err := u.Run.Run(ctx, "smbpasswd", flag, a.Name)
	return err
}

// Delete removes the Samba entry and the Linux account. Files keep the numeric uid as owner.
func (u *Users) Delete(ctx context.Context, name string) error {
	if err := u.managed(name); err != nil {
		return err
	}
	out, err := u.Run.Run(ctx, "pdbedit", "-L", "-v")
	if err != nil {
		return err
	}
	if _, ok := parsePdbedit(out)[name]; ok {
		if _, err := u.Run.Run(ctx, "smbpasswd", "-x", name); err != nil {
			return err
		}
	}
	_, err = u.Run.Run(ctx, "userdel", name)
	return err
}
