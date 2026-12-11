package catalog

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var semverRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

type semver struct {
	n   [3]int
	pre string
}

func parseSemver(s string) (semver, bool) {
	m := semverRe.FindStringSubmatch(s)
	if m == nil {
		return semver{}, false
	}
	var v semver
	for i := range 3 {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return semver{}, false
		}
		v.n[i] = n
	}
	v.pre = m[4]
	return v, true
}

// less orders by number, then a release after its pre-releases, then pre-release text.
func (a semver) less(b semver) bool {
	for i := range 3 {
		if a.n[i] != b.n[i] {
			return a.n[i] < b.n[i]
		}
	}
	switch {
	case a.pre == b.pre:
		return false
	case a.pre == "":
		return false
	case b.pre == "":
		return true
	}
	return a.pre < b.pre
}

// SortVersions keeps semantic versions only (registry tags also hold signatures and "latest"),
// newest first, and drops duplicates.
func SortVersions(tags []string) []string {
	seen := map[string]bool{}
	type pair struct {
		tag string
		v   semver
	}
	var vs []pair
	for _, t := range tags {
		t = strings.TrimSpace(t)
		v, ok := parseSemver(t)
		if !ok || seen[t] {
			continue
		}
		seen[t] = true
		vs = append(vs, pair{t, v})
	}
	sort.Slice(vs, func(i, j int) bool { return vs[j].v.less(vs[i].v) })
	out := make([]string, len(vs))
	for i, p := range vs {
		out[i] = p.tag
	}
	return out
}

// Stable reports whether a version has no pre-release part.
func Stable(version string) bool {
	v, ok := parseSemver(version)
	return ok && v.pre == ""
}
