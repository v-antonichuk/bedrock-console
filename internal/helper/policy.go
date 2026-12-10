// Package helper is the Console's privileged half: a root service on a Unix socket that runs a fixed
// list of operations and re-validates every request against a policy written by Ansible (ADR 0002).
package helper

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Preset is an ownership and mode applied to a new dataset's mountpoint.
type Preset struct {
	User  string `json:"user"`
	Group string `json:"group"`
	Mode  string `json:"mode"` // octal, e.g. "2775"
}

// Policy is the helper's config. Pools bound where datasets may live; Protected are datasets Ansible owns
// (no edit, no delete, children allowed); Reserved are subtrees the Console never touches.
type Policy struct {
	Socket    string            `json:"socket"`
	ClientUID int               `json:"client_uid"`
	ClientGID int               `json:"client_gid"`
	Pools     []string          `json:"pools"`
	Protected []string          `json:"protected"`
	Reserved  []string          `json:"reserved"`
	Presets   map[string]Preset `json:"presets"`
	EtabPath  string            `json:"etab_path"`
	// NAS users: the helper manages only accounts with a uid in [UserUIDMin, UserUIDMax], primary group UserGroup.
	UserGroup  string `json:"user_group"`
	UserUIDMin int    `json:"user_uid_min"`
	UserUIDMax int    `json:"user_uid_max"`
}

// LoadPolicy reads and validates the policy file.
func LoadPolicy(path string) (*Policy, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p Policy
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if p.Socket == "" || len(p.Pools) == 0 || p.ClientUID <= 0 {
		return nil, errors.New("policy: socket, pools and client_uid are required")
	}
	if p.UserGroup != "" && (p.UserUIDMin < 1000 || p.UserUIDMax < p.UserUIDMin) {
		return nil, errors.New("policy: user_uid_min must be at least 1000 and not above user_uid_max")
	}
	for name, pr := range p.Presets {
		if _, err := parseMode(pr.Mode); err != nil || pr.User == "" || pr.Group == "" {
			return nil, fmt.Errorf("policy: preset %q needs user, group and an octal mode", name)
		}
	}
	return &p, nil
}

var component = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

const maxDepth = 6

// validName checks the dataset name syntax and that it lies inside an allowed pool.
func (p *Policy) validName(name string) error {
	parts := strings.Split(name, "/")
	if len(parts) > maxDepth+1 {
		return fmt.Errorf("%q is nested too deep", name)
	}
	for _, c := range parts {
		if !component.MatchString(c) {
			return fmt.Errorf("%q: each part must start with a letter or digit and use only letters, digits, '.', '_' or '-'", name)
		}
	}
	if !slices.Contains(p.Pools, parts[0]) {
		return fmt.Errorf("%q is not in an allowed pool (%s)", name, strings.Join(p.Pools, ", "))
	}
	return nil
}

func within(name, root string) bool { return name == root || strings.HasPrefix(name, root+"/") }

func (p *Policy) reserved(name string) bool {
	return slices.ContainsFunc(p.Reserved, func(r string) bool { return within(name, r) })
}

// CanCreateUnder reports whether a new child may be created under parent.
func (p *Policy) CanCreateUnder(parent string) error {
	if err := p.validName(parent); err != nil {
		return err
	}
	if p.reserved(parent) {
		return fmt.Errorf("%q is reserved for the platform", parent)
	}
	return nil
}

// CanModify reports whether name may be edited or deleted by the Console.
func (p *Policy) CanModify(name string) error {
	if err := p.validName(name); err != nil {
		return err
	}
	switch {
	case !strings.Contains(name, "/"):
		return fmt.Errorf("%q is a pool root", name)
	case slices.Contains(p.Protected, name):
		return fmt.Errorf("%q is managed by Ansible", name)
	case p.reserved(name):
		return fmt.Errorf("%q is reserved for the platform", name)
	}
	return nil
}

// Public is what the web process may know about the policy.
type Public struct {
	Pools     []string `json:"pools"`
	Protected []string `json:"protected"`
	Reserved  []string `json:"reserved"`
	Presets   []string `json:"presets"`
	UserGroup string   `json:"user_group"`
	UIDMin    int      `json:"user_uid_min"`
	UIDMax    int      `json:"user_uid_max"`
}

// Public returns the policy without socket or identity details.
func (p *Policy) Public() Public {
	var names []string
	for n := range p.Presets {
		names = append(names, n)
	}
	slices.Sort(names)
	return Public{Pools: p.Pools, Protected: p.Protected, Reserved: p.Reserved, Presets: names,
		UserGroup: p.UserGroup, UIDMin: p.UserUIDMin, UIDMax: p.UserUIDMax}
}

// CanCreateUnder mirrors Policy.CanCreateUnder for the web (display only; the helper decides).
func (p Public) CanCreateUnder(parent string) bool {
	full := &Policy{Pools: p.Pools, Protected: p.Protected, Reserved: p.Reserved}
	return full.CanCreateUnder(parent) == nil
}

// CanModify mirrors Policy.CanModify for the web (display only; the helper decides).
func (p Public) CanModify(name string) bool {
	full := &Policy{Pools: p.Pools, Protected: p.Protected, Reserved: p.Reserved}
	return full.CanModify(name) == nil
}
