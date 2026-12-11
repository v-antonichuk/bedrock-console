package store

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestSurveyCatalog translates every app of a local TrueNAS apps checkout and reports what Bedrock can
// install. Maintenance only: set TRUENAS_APPS=<checkout> and TRUENAS_CATALOG=<catalog.json>.
func TestSurveyCatalog(t *testing.T) {
	dir, cat := os.Getenv("TRUENAS_APPS"), os.Getenv("TRUENAS_CATALOG")
	if dir == "" || cat == "" {
		t.Skip("TRUENAS_APPS and TRUENAS_CATALOG not set")
	}
	raw, err := os.ReadFile(cat)
	if err != nil {
		t.Fatal(err)
	}
	apps, err := parseCatalog(raw, Recipes())
	if err != nil {
		t.Fatal(err)
	}
	reasons, ok, failed := map[string]int{}, 0, 0
	show := strings.Split(os.Getenv("SHOW"), ",")
	for _, a := range apps {
		base := filepath.Join(dir, "ix-dev", a.Train, a.Name)
		read := func(f string) []byte { b, _ := os.ReadFile(filepath.Join(base, f)); return b }
		d, err := translate(a, read("ix_values.yaml"), read("questions.yaml"), read("templates/docker-compose.yaml"))
		if err != nil {
			failed++
			continue
		}
		if r, has := Recipes()[a.Name]; has {
			d.finish(&r)
		} else {
			d.finish(nil)
		}
		if len(d.Blockers) == 0 {
			ok++
		}
		for _, b := range d.Blockers {
			reasons[strings.SplitN(b, " (", 2)[0]]++
		}
		if contains(show, a.Name) {
			t.Logf("%s: %+v\n  blockers=%v\n  warnings=%v", a.Name, d.Spec, d.Blockers, d.Warnings)
		}
	}
	var keys []string
	for k := range reasons {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return reasons[keys[i]] > reasons[keys[j]] })
	t.Logf("apps %d, installable %d, unreadable %d", len(apps), ok, failed)
	for _, k := range keys {
		t.Logf("%4d %s", reasons[k], k)
	}
}
