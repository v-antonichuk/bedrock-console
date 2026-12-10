package source

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"sort"
	"strings"
)

// SMBShare is one [section] of the effective Samba config, minus [global].
type SMBShare struct {
	Name, Path, Comment, ValidUsers string
	ReadOnly                        bool
	Options                         map[string]string
}

// NFSExport is one line of the kernel's export table.
type NFSExport struct {
	Path, Client string
	ReadOnly     bool
	Options      []string
}

// Shares reads Samba through testparm and NFS from the export table.
type Shares struct {
	Run      Runner
	EtabPath string
}

// SMB returns the effective Samba shares. testparm -s omits defaults, so a missing "read only" means yes.
func (s Shares) SMB(ctx context.Context) ([]SMBShare, error) {
	out, err := s.Run.Run(ctx, "testparm", "-s", "--suppress-prompt")
	if err != nil {
		return nil, err
	}
	return parseTestparm(out), nil
}

// NFS returns the active exports.
func (s Shares) NFS() ([]NFSExport, error) {
	raw, err := os.ReadFile(s.EtabPath)
	if err != nil {
		return nil, err
	}
	return parseEtab(raw), nil
}

func parseTestparm(out []byte) []SMBShare {
	var shares []SMBShare
	var cur *SMBShare
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := line[1 : len(line)-1]
			cur = nil
			if !strings.EqualFold(name, "global") {
				shares = append(shares, SMBShare{Name: name, ReadOnly: true, Options: map[string]string{}})
				cur = &shares[len(shares)-1]
			}
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if cur == nil || !ok {
			continue
		}
		key, val = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(val)
		switch key {
		case "path":
			cur.Path = val
		case "comment":
			cur.Comment = val
		case "valid users":
			cur.ValidUsers = val
		case "read only":
			cur.ReadOnly = yes(val)
		case "writeable", "writable", "write ok":
			cur.ReadOnly = !yes(val)
		default:
			cur.Options[key] = val
		}
	}
	return shares
}

func parseEtab(raw []byte) []NFSExport {
	var exports []NFSExport
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		path, rest, ok := strings.Cut(line, "\t")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		client, optStr, _ := strings.Cut(strings.TrimSpace(rest), "(")
		seen := map[string]bool{}
		var opts []string
		for o := range strings.SplitSeq(strings.TrimSuffix(optStr, ")"), ",") {
			if o != "" && !seen[o] {
				seen[o] = true
				opts = append(opts, o)
			}
		}
		sort.Strings(opts)
		exports = append(exports, NFSExport{Path: path, Client: client, ReadOnly: seen["ro"], Options: opts})
	}
	return exports
}

func yes(v string) bool {
	switch strings.ToLower(v) {
	case "yes", "true", "1":
		return true
	}
	return false
}
