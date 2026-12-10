package helper

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Usage is what stands in the way of, or is lost by, deleting a dataset.
type Usage struct {
	Name       string   `json:"name"`
	Mountpoint string   `json:"mountpoint"`
	Children   []string `json:"children"`
	Snapshots  int      `json:"snapshots"`
	SharedBy   []string `json:"shared_by"` // "smb:media", "nfs:/mnt/data/media"
}

// Usage reports children, snapshots and shares that use the dataset's mountpoint or anything below it.
func (d *Datasets) Usage(ctx context.Context, name string) (Usage, error) {
	if err := d.Policy.CanModify(name); err != nil {
		return Usage{}, err
	}
	u := Usage{Name: name}
	out, err := d.Run.Run(ctx, "zfs", "list", "-H", "-o", "name", "-t", "filesystem,volume", "-r", "-d", "1", name)
	if err != nil {
		return u, err
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line != "" && line != name {
			u.Children = append(u.Children, line)
		}
	}
	out, err = d.Run.Run(ctx, "zfs", "list", "-H", "-o", "name", "-t", "snapshot", "-d", "1", name)
	if err != nil {
		return u, err
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			u.Snapshots++
		}
	}
	out, err = d.Run.Run(ctx, "zfs", "get", "-H", "-o", "value", "mountpoint", name)
	if err != nil {
		return u, err
	}
	u.Mountpoint = strings.TrimSpace(string(out))
	if !strings.HasPrefix(u.Mountpoint, "/") {
		return u, nil
	}
	smb, err := d.Shares.SMB(ctx)
	if err != nil {
		return u, fmt.Errorf("cannot check Samba shares: %w", err)
	}
	for _, s := range smb {
		if under(s.Path, u.Mountpoint) {
			u.SharedBy = append(u.SharedBy, "smb:"+s.Name)
		}
	}
	nfs, err := d.Shares.NFS()
	if err != nil {
		return u, fmt.Errorf("cannot check NFS exports: %w", err)
	}
	for _, e := range nfs {
		if under(e.Path, u.Mountpoint) {
			u.SharedBy = append(u.SharedBy, "nfs:"+e.Path)
		}
	}
	return u, nil
}

func under(path, mount string) bool {
	path = strings.TrimRight(path, "/")
	return path == mount || strings.HasPrefix(path, mount+"/")
}

// Destroy deletes a dataset with no children and no shares. Its snapshots go with it, so the caller
// must confirm their exact count; a changed count means the user saw stale data.
func (d *Datasets) Destroy(ctx context.Context, a DestroyArgs) error {
	u, err := d.Usage(ctx, a.Name)
	if err != nil {
		return err
	}
	switch {
	case len(u.Children) > 0:
		return fmt.Errorf("%q has child datasets (%s); delete them first", a.Name, strings.Join(u.Children, ", "))
	case len(u.SharedBy) > 0:
		return fmt.Errorf("%q is shared (%s); remove the share first", a.Name, strings.Join(u.SharedBy, ", "))
	case u.Snapshots != a.Snapshots:
		return fmt.Errorf("%q has %s snapshots, not %s; reload and confirm again",
			a.Name, strconv.Itoa(u.Snapshots), strconv.Itoa(a.Snapshots))
	}
	args := []string{"destroy"}
	if u.Snapshots > 0 {
		args = append(args, "-r") // no children (checked above), so -r removes only its snapshots
	}
	_, err = d.Run.Run(ctx, "zfs", append(args, a.Name)...)
	return err
}
