package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type helmIndex struct {
	Entries map[string][]indexEntry `yaml:"entries"`
}

type indexEntry struct {
	Name        string   `yaml:"name"`
	Version     string   `yaml:"version"`
	AppVersion  string   `yaml:"appVersion"`
	Description string   `yaml:"description"`
	Deprecated  bool     `yaml:"deprecated"`
	URLs        []string `yaml:"urls"`
}

// Chart is one chart of a repository at its newest stable version.
type Chart struct {
	Name, Version, AppVersion, Description string
	Deprecated                             bool
}

var chartName = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`)

func validChart(name string) error {
	if !chartName.MatchString(name) {
		return fmt.Errorf("%q is not a chart name", name)
	}
	return nil
}

func (f *Fetcher) index(ctx context.Context, repo Repo) (*helmIndex, error) {
	if repo.OCI() {
		return nil, errors.New("OCI registries have no index: type the chart name")
	}
	f.mu.Lock()
	c, ok := f.indexes[repo.URL]
	f.mu.Unlock()
	if ok && time.Since(c.at) < indexTTL {
		return c.ix, nil
	}
	body, _, err := f.get(ctx, repo.URL+"/index.yaml", maxIndex, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", repo.Name, err)
	}
	var ix helmIndex
	if err := yaml.Unmarshal(body, &ix); err != nil {
		return nil, fmt.Errorf("%s: index.yaml: %w", repo.Name, err)
	}
	f.mu.Lock()
	if f.indexes == nil {
		f.indexes = map[string]cachedIndex{}
	}
	f.indexes[repo.URL] = cachedIndex{at: time.Now(), ix: &ix}
	f.mu.Unlock()
	return &ix, nil
}

// Search lists the repository's charts whose name or description contains q (all when q is empty),
// each at its newest stable version, or newest version when there is no stable one.
func (f *Fetcher) Search(ctx context.Context, repo Repo, q string) ([]Chart, error) {
	ix, err := f.index(ctx, repo)
	if err != nil {
		return nil, err
	}
	q = strings.ToLower(strings.TrimSpace(q))
	var out []Chart
	for name, entries := range ix.Entries {
		best := newest(entries)
		if best == nil {
			continue
		}
		if q != "" && !strings.Contains(name, q) && !strings.Contains(strings.ToLower(best.Description), q) {
			continue
		}
		out = append(out, Chart{Name: name, Version: best.Version, AppVersion: best.AppVersion,
			Description: best.Description, Deprecated: best.Deprecated})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func newest(entries []indexEntry) *indexEntry {
	var tags []string
	byTag := map[string]*indexEntry{}
	for i := range entries {
		tags = append(tags, entries[i].Version)
		byTag[entries[i].Version] = &entries[i]
	}
	sorted := SortVersions(tags)
	for _, t := range sorted {
		if Stable(t) {
			return byTag[t]
		}
	}
	if len(sorted) > 0 {
		return byTag[sorted[0]]
	}
	return nil
}

func (f *Fetcher) indexChart(ctx context.Context, repo Repo, chart, version string) ([]byte, error) {
	ix, err := f.index(ctx, repo)
	if err != nil {
		return nil, err
	}
	for _, e := range ix.Entries[chart] {
		if e.Version != version || len(e.URLs) == 0 {
			continue
		}
		base, _ := url.Parse(repo.URL + "/")
		ref, err := url.Parse(e.URLs[0])
		if err != nil {
			return nil, fmt.Errorf("%s %s: chart URL: %w", chart, version, err)
		}
		body, _, err := f.get(ctx, base.ResolveReference(ref).String(), maxChart, nil)
		return body, err
	}
	return nil, fmt.Errorf("%s has no %s %s", repo.Name, chart, version)
}
