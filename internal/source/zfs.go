package source

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Pool is one zpool with its last scrub.
type Pool struct {
	Name                     string
	Size, Alloc, Free        uint64
	FragPct, CapPct          int
	Health                   string
	Scan                     string    // raw "scan:" text, "" when the pool was never scrubbed
	LastScrub                time.Time // zero when unknown or in progress
	ScrubErrors, ScrubRepair string
}

// Dataset is one filesystem or volume.
type Dataset struct {
	Name, Mountpoint, Compression string
	Used, Avail, Refer, Quota     uint64
	Ratio                         float64
	Snapshots                     int
	Depth                         int
}

// ZFS reads pools and datasets through the zpool and zfs CLIs (unprivileged reads work via /dev/zfs).
type ZFS struct{ Run Runner }

// Pools lists pools with health, usage and scrub state.
func (z ZFS) Pools(ctx context.Context) ([]Pool, error) {
	out, err := z.Run.Run(ctx, "zpool", "list", "-Hp", "-o", "name,size,alloc,free,frag,cap,health")
	if err != nil {
		return nil, err
	}
	var pools []Pool
	for _, f := range fields(out) {
		if len(f) != 7 {
			return nil, fmt.Errorf("zpool list: unexpected line %q", strings.Join(f, " "))
		}
		pools = append(pools, Pool{
			Name: f[0], Size: u64(f[1]), Alloc: u64(f[2]), Free: u64(f[3]),
			FragPct: atoi(f[4]), CapPct: atoi(f[5]), Health: f[6],
		})
	}
	status, err := z.Run.Run(ctx, "zpool", "status", "-p")
	if err != nil {
		return nil, err
	}
	scans := parseScans(status)
	for i := range pools {
		pools[i].Scan = scans[pools[i].Name]
		pools[i].LastScrub, pools[i].ScrubRepair, pools[i].ScrubErrors = parseScrub(pools[i].Scan)
	}
	return pools, nil
}

// Datasets lists filesystems and volumes, skipping names under any hidden prefix.
func (z ZFS) Datasets(ctx context.Context, hidden []string) ([]Dataset, error) {
	out, err := z.Run.Run(ctx, "zfs", "list", "-Hp", "-t", "filesystem,volume",
		"-o", "name,used,avail,refer,mountpoint,compression,compressratio,quota")
	if err != nil {
		return nil, err
	}
	snaps, err := z.Run.Run(ctx, "zfs", "list", "-H", "-t", "snapshot", "-o", "name")
	if err != nil {
		return nil, err
	}
	count := map[string]int{}
	for _, f := range fields(snaps) {
		count[strings.SplitN(f[0], "@", 2)[0]]++
	}
	var ds []Dataset
	for _, f := range fields(out) {
		if len(f) != 8 {
			return nil, fmt.Errorf("zfs list: unexpected line %q", strings.Join(f, " "))
		}
		if hasPrefix(f[0], hidden) {
			continue
		}
		ratio, _ := strconv.ParseFloat(f[6], 64)
		ds = append(ds, Dataset{
			Name: f[0], Used: u64(f[1]), Avail: u64(f[2]), Refer: u64(f[3]), Mountpoint: f[4],
			Compression: f[5], Ratio: ratio, Quota: u64(f[7]),
			Snapshots: count[f[0]], Depth: strings.Count(f[0], "/"),
		})
	}
	return ds, nil
}

func parseScans(status []byte) map[string]string {
	scans := map[string]string{}
	var pool string
	sc := bufio.NewScanner(bytes.NewReader(status))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "pool:"):
			pool = strings.TrimSpace(strings.TrimPrefix(line, "pool:"))
		case strings.HasPrefix(line, "scan:") && pool != "":
			scans[pool] = strings.TrimSpace(strings.TrimPrefix(line, "scan:"))
		}
	}
	return scans
}

// parseScrub reads "scrub repaired 0B in 00:00:11 with 0 errors on Mon Sep 28 22:06:01 2026".
func parseScrub(scan string) (time.Time, string, string) {
	if !strings.HasPrefix(scan, "scrub repaired") {
		return time.Time{}, "", ""
	}
	f := strings.Fields(scan)
	on := strings.Index(scan, " on ")
	if len(f) < 8 || on < 0 {
		return time.Time{}, "", ""
	}
	t, err := time.ParseInLocation("Mon Jan _2 15:04:05 2006", strings.TrimSpace(scan[on+4:]), time.Local)
	if err != nil {
		return time.Time{}, f[2], f[6]
	}
	return t, f[2], f[6]
}

func fields(out []byte) [][]string {
	var rows [][]string
	for line := range strings.SplitSeq(strings.TrimRight(string(out), "\n"), "\n") {
		if line != "" {
			rows = append(rows, strings.Split(line, "\t"))
		}
	}
	return rows
}

func hasPrefix(name string, prefixes []string) bool {
	for _, p := range prefixes {
		if p != "" && strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func u64(s string) uint64 { v, _ := strconv.ParseUint(s, 10, 64); return v }
func atoi(s string) int   { v, _ := strconv.Atoi(s); return v }

// Prop is one dataset property; Local is false when it is inherited or the default.
type Prop struct {
	Value string
	Local bool
}

// Props reads the properties the Console edits, in display units (e.g. 500G).
func (z ZFS) Props(ctx context.Context, name string) (map[string]Prop, error) {
	out, err := z.Run.Run(ctx, "zfs", "get", "-H", "-o", "property,value,source",
		"compression,quota,recordsize,atime", name)
	if err != nil {
		return nil, err
	}
	props := map[string]Prop{}
	for _, f := range fields(out) {
		if len(f) != 3 {
			return nil, fmt.Errorf("zfs get: unexpected line %q", strings.Join(f, " "))
		}
		props[f[0]] = Prop{Value: f[1], Local: f[2] == "local"}
	}
	return props, nil
}
