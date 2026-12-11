// Package store is the app store behind Apps → Discover (bedrock-console ADR 0004, 0005): app metadata,
// icons and screenshots from public catalogs (TrueNAS apps, Unraid Community Applications), and an install
// Spec that renders bjw-s app-template values for the cluster.
package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	cacheTTL = 6 * time.Hour
	retryIn  = 2 * time.Minute
	PageSize = 48
)

// Sources, in the order Discover lists them.
const (
	TrueNAS = "truenas"
	Unraid  = "unraid"
)

// SourceTitles names each source on the pages.
var SourceTitles = map[string]string{TrueNAS: "TrueNAS", Unraid: "Unraid"}

// Getter fetches a public HTTPS URL with a size limit (catalog.Fetcher.Get in production).
type Getter func(ctx context.Context, url string, limit int64) ([]byte, error)

// App is one catalog entry as the Discover pages show it. ID is unique across sources and is what links
// and installed apps refer to; Name is the app name the install form suggests.
type App struct {
	ID, Name, Source, Train, Title, Description, Home, Icon string
	Version, AppVersion, Updated, Maintainer, Support       string
	Categories, Screenshots, Risks, Readme                  []string
	Downloads                                               int64
	UID, GID                                                int
	Recipe                                                  bool

	tpl *unraidTemplate // Unraid: the template itself (the feed carries every setting)
}

// Options are the Node facts a translation needs.
type Options struct {
	MediaGID int // group that may write the NAS media share; Unraid images get it as PGID when media is mounted
}

// feed is one source's catalog with its own cache and back-off.
type feed struct {
	source, url string
	limit       int64
	parse       func(raw []byte, recipes map[string]Recipe) ([]App, error)

	apps   []App
	at     time.Time
	failed time.Time
	err    error
}

// Store caches the catalogs and per-app details. The zero value is not usable; call New.
type Store struct {
	get     Getter
	opt     Options
	recipes map[string]Recipe
	now     func() time.Time

	mu      sync.Mutex
	feeds   []*feed
	merged  []App
	index   map[string]int
	details map[string]cachedDetails
	media   *mediaCache
}

// New builds a store over both sources that fetches through get.
func New(get Getter, opt Options) *Store {
	return &Store{get: get, opt: opt, recipes: Recipes(), now: time.Now, details: map[string]cachedDetails{},
		media: newMediaCache(), feeds: []*feed{
			{source: TrueNAS, url: CatalogURL, limit: maxCatalog, parse: parseCatalog},
			{source: Unraid, url: UnraidFeedURL, limit: maxUnraidFeed, parse: parseUnraid},
		}}
}

// refresh reloads one feed when stale; a failed reload keeps the last copy. It reports whether apps changed.
func (s *Store) refresh(ctx context.Context, f *feed) bool {
	s.mu.Lock()
	stale := f.apps == nil || s.now().Sub(f.at) >= cacheTTL
	wait := f.apps == nil && !f.failed.IsZero() && s.now().Sub(f.failed) < retryIn
	s.mu.Unlock()
	if !stale || wait {
		return false
	}
	raw, err := s.get(ctx, f.url, f.limit)
	var apps []App
	if err == nil {
		apps, err = f.parse(raw, s.recipes)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		f.failed, f.err = s.now(), fmt.Errorf("cannot load the %s catalog: %w", SourceTitles[f.source], err)
		return false
	}
	f.apps, f.at, f.err = apps, s.now(), nil
	return true
}

// Apps returns every source's apps; it fails only when no source could be loaded.
func (s *Store) Apps(ctx context.Context) ([]App, error) {
	changed := false
	for _, f := range s.feeds {
		changed = s.refresh(ctx, f) || changed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if changed || s.merged == nil {
		s.merge()
	}
	if len(s.merged) == 0 {
		var errs []error
		for _, f := range s.feeds {
			errs = append(errs, f.err)
		}
		return nil, errors.Join(errs...)
	}
	return s.merged, nil
}

// Problems lists sources that are failing (their last copy, if any, is still shown).
func (s *Store) Problems() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, f := range s.feeds {
		if f.err != nil {
			out = append(out, f.err.Error())
		}
	}
	return out
}

// merge sorts all apps by title, TrueNAS before Unraid, popular templates first. Caller holds mu.
func (s *Store) merge() {
	var all []App
	for _, f := range s.feeds {
		all = append(all, f.apps...)
	}
	rank := map[string]int{TrueNAS: 0, Unraid: 1}
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if ta, tb := strings.ToLower(a.Title), strings.ToLower(b.Title); ta != tb {
			return ta < tb
		}
		if a.Source != b.Source {
			return rank[a.Source] < rank[b.Source]
		}
		if a.Downloads != b.Downloads {
			return a.Downloads > b.Downloads
		}
		return a.ID < b.ID
	})
	s.merged, s.index = all, make(map[string]int, len(all))
	for i, a := range all {
		s.index[a.ID] = i
	}
}

// Find returns the app with id.
func (s *Store) Find(ctx context.Context, id string) (App, error) {
	if _, err := s.Apps(ctx); err != nil {
		return App{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if i, ok := s.index[id]; ok {
		return s.merged[i], nil
	}
	return App{}, fmt.Errorf("the catalog has no app %q", id)
}

// Search filters by source, category and words in the name, title or description; recipes come first.
func Search(apps []App, q, category, source string) []App {
	words := strings.Fields(strings.ToLower(q))
	var out []App
	for _, a := range apps {
		if (category != "" && !contains(a.Categories, category)) || (source != "" && a.Source != source) {
			continue
		}
		text := strings.ToLower(a.Name + " " + a.Title + " " + a.Description + " " + a.Maintainer)
		ok := true
		for _, w := range words {
			ok = ok && strings.Contains(text, w)
		}
		if ok {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Recipe && !out[j].Recipe })
	return out
}

// Categories lists the categories in use, sorted.
func Categories(apps []App) []string {
	set := map[string]bool{}
	for _, a := range apps {
		for _, c := range a.Categories {
			set[c] = true
		}
	}
	out := make([]string, 0, len(set))
	for c := range set {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
