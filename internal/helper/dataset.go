package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/v-antonichuk/bedrock-console/internal/source"
)

// Props are the dataset properties the Console edits. "" leaves a property alone; "inherit" resets it.
type Props struct {
	Compression string `json:"compression"`
	Quota       string `json:"quota"` // "none" or a size like 500G
	Recordsize  string `json:"recordsize"`
	Atime       string `json:"atime"`
}

// CreateArgs creates Parent/Name with Props, then applies Preset to its mountpoint.
type CreateArgs struct {
	Parent string `json:"parent"`
	Name   string `json:"name"`
	Preset string `json:"preset"`
	Props
}

// UpdateArgs changes Props on Name.
type UpdateArgs struct {
	Name string `json:"name"`
	Props
}

// DestroyArgs deletes Name. Snapshots must equal the snapshot count the user confirmed.
type DestroyArgs struct {
	Name      string `json:"name"`
	Snapshots int    `json:"snapshots"`
}

var (
	compressions = []string{"inherit", "off", "on", "lz4", "zstd", "gzip", "zle"}
	recordsizes  = []string{"inherit", "4K", "8K", "16K", "32K", "64K", "128K", "256K", "512K", "1M"}
	atimes       = []string{"inherit", "on", "off"}
	size         = regexp.MustCompile(`^[1-9][0-9]{0,5}(\.[0-9]{1,2})?[KMGT]$`)
)

func (p Props) validate() error {
	check := func(prop, v string, allowed []string) error {
		if v != "" && !slices.Contains(allowed, v) {
			return fmt.Errorf("%s %q is not one of %s", prop, v, strings.Join(allowed, ", "))
		}
		return nil
	}
	if p.Quota != "" && p.Quota != "none" && !size.MatchString(p.Quota) {
		return fmt.Errorf("quota %q must be none or a size like 500G", p.Quota)
	}
	return errors.Join(check("compression", p.Compression, compressions),
		check("recordsize", p.Recordsize, recordsizes), check("atime", p.Atime, atimes))
}

// set returns the props to set and the props to inherit.
func (p Props) split() (set map[string]string, inherit []string) {
	set = map[string]string{}
	for k, v := range map[string]string{"compression": p.Compression, "quota": p.Quota,
		"recordsize": p.Recordsize, "atime": p.Atime} {
		switch v {
		case "":
		case "inherit":
			inherit = append(inherit, k)
		default:
			set[k] = v
		}
	}
	slices.Sort(inherit)
	return set, inherit
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Datasets runs dataset operations. Chown and Chmod are swappable for tests.
type Datasets struct {
	Policy *Policy
	Run    source.Runner
	Shares source.Shares
	Chown  func(path string, uid, gid int) error
	Chmod  func(path string, mode os.FileMode) error
}

func (d *Datasets) exists(ctx context.Context, name string) bool {
	_, err := d.Run.Run(ctx, "zfs", "list", "-H", "-o", "name", name)
	return err == nil
}

// Create makes a new dataset and applies the ownership preset.
func (d *Datasets) Create(ctx context.Context, a CreateArgs) (string, error) {
	if err := d.Policy.CanCreateUnder(a.Parent); err != nil {
		return "", err
	}
	name := a.Parent + "/" + a.Name
	if err := d.Policy.validName(name); err != nil {
		return "", err
	}
	if err := a.validate(); err != nil {
		return "", err
	}
	preset, ok := d.Policy.Presets[a.Preset]
	if !ok {
		return "", fmt.Errorf("unknown permission preset %q", a.Preset)
	}
	if !d.exists(ctx, a.Parent) {
		return "", fmt.Errorf("parent %q does not exist", a.Parent)
	}
	set, _ := a.split() // inherit is the default for a new dataset
	args := []string{"create"}
	for _, k := range sortedKeys(set) {
		args = append(args, "-o", k+"="+set[k])
	}
	if _, err := d.Run.Run(ctx, "zfs", append(args, name)...); err != nil {
		return "", err
	}
	return name, d.applyPreset(ctx, name, preset)
}

func (d *Datasets) applyPreset(ctx context.Context, name string, pr Preset) error {
	out, err := d.Run.Run(ctx, "zfs", "get", "-H", "-o", "value", "mountpoint", name)
	if err != nil {
		return err
	}
	mp := strings.TrimSpace(string(out))
	if !filepath.IsAbs(mp) {
		return nil // "none" or "legacy": nothing mounted to own
	}
	u, err := user.Lookup(pr.User)
	if err != nil {
		return fmt.Errorf("preset user: %w", err)
	}
	g, err := user.LookupGroup(pr.Group)
	if err != nil {
		return fmt.Errorf("preset group: %w", err)
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(g.Gid)
	mode, _ := parseMode(pr.Mode)
	if err := d.Chown(mp, uid, gid); err != nil {
		return err
	}
	return d.Chmod(mp, mode)
}

// Update sets or inherits properties.
func (d *Datasets) Update(ctx context.Context, a UpdateArgs) error {
	if err := d.Policy.CanModify(a.Name); err != nil {
		return err
	}
	if err := a.validate(); err != nil {
		return err
	}
	set, inherit := a.split()
	for _, k := range sortedKeys(set) {
		if _, err := d.Run.Run(ctx, "zfs", "set", k+"="+set[k], a.Name); err != nil {
			return err
		}
	}
	for _, k := range inherit {
		if _, err := d.Run.Run(ctx, "zfs", "inherit", k, a.Name); err != nil {
			return err
		}
	}
	return nil
}
