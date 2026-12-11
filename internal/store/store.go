// Package store is the app store behind Apps → Discover (ADR 0004): app metadata, icons and screenshots
// from the TrueNAS apps catalog, and an install Spec that renders bjw-s app-template values for the cluster.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Where app information comes from. Only these trains are offered: test, dev and enterprise are not.
const (
	CatalogURL = "https://raw.githubusercontent.com/truenas/apps/master/catalog.json"
	RawBase    = "https://raw.githubusercontent.com/truenas/apps/master/ix-dev/"
	MediaHost  = "media.sys.truenas.net"
	maxCatalog = 16 << 20
	cacheTTL   = 6 * time.Hour
	PageSize   = 48
)

var trains = []string{"stable", "community"}

// Getter fetches a public HTTPS URL with a size limit (catalog.Fetcher.Get in production).
type Getter func(ctx context.Context, url string, limit int64) ([]byte, error)

// App is one catalog entry as the Discover pages show it.
type App struct {
	Name, Train, Title, Description, Home, Icon string
	Version, AppVersion, Updated                string
	Categories, Screenshots, Risks              []string
	Readme                                      []string
	UID, GID                                    int
	Recipe                                      bool
}

// Store caches the catalog index and per-app details. The zero value is not usable; call New.
type Store struct {
	get     Getter
	recipes map[string]Recipe
	now     func() time.Time

	mu      sync.Mutex
	apps    []App
	at      time.Time
	failed  time.Time // last failed load while nothing is cached
	lastErr error
	details map[string]cachedDetails
	media   *mediaCache
}

// New builds a store that fetches through get.
func New(get Getter) *Store {
	return &Store{get: get, recipes: Recipes(), now: time.Now, details: map[string]cachedDetails{}, media: newMediaCache()}
}

var safeName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

type rawApp struct {
	Name         string   `json:"name"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Home         string   `json:"home"`
	Icon         string   `json:"icon_url"`
	Version      string   `json:"latest_version"`
	AppVersion   string   `json:"latest_app_version"`
	Updated      string   `json:"last_update"`
	Categories   []string `json:"categories"`
	Screenshots  []string `json:"screenshots"`
	Readme       string   `json:"app_readme"`
	Healthy      bool     `json:"healthy"`
	Risks        []struct{ Key string }
	RunAsContext []struct{ UID, GID int } `json:"run_as_context"`
}

// parseCatalog keeps healthy apps of the offered trains with safe names; stable wins a name clash.
func parseCatalog(raw []byte, recipes map[string]Recipe) ([]App, error) {
	var doc map[string]map[string]rawApp
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("the TrueNAS catalog is not valid JSON: %w", err)
	}
	seen := map[string]bool{}
	var apps []App
	for _, train := range trains {
		for key, r := range doc[train] {
			if !r.Healthy || r.Name != key || !safeName.MatchString(key) || seen[key] {
				continue
			}
			seen[key] = true
			a := App{Name: key, Train: train, Title: r.Title, Description: r.Description, Home: httpsOnly(r.Home),
				Icon: mediaURL(r.Icon), Version: r.Version, AppVersion: r.AppVersion, Updated: r.Updated,
				Categories: r.Categories, Readme: readmeText(r.Readme), UID: 568, GID: 568}
			if a.Title == "" {
				a.Title = key
			}
			for _, s := range r.Screenshots {
				if u := mediaURL(s); u != "" {
					a.Screenshots = append(a.Screenshots, u)
				}
			}
			for _, risk := range r.Risks {
				a.Risks = append(a.Risks, risk.Key)
			}
			if len(r.RunAsContext) > 0 {
				a.UID, a.GID = r.RunAsContext[0].UID, r.RunAsContext[0].GID
			}
			_, a.Recipe = recipes[key]
			apps = append(apps, a)
		}
	}
	if len(apps) == 0 {
		return nil, errors.New("the TrueNAS catalog lists no apps")
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
	return apps, nil
}

func httpsOnly(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Scheme == "https" && u.Host != "" {
		return u.String()
	}
	return ""
}

// Apps returns the catalog, refreshed every 6 hours; a failed refresh keeps serving the last copy.
func (s *Store) Apps(ctx context.Context) ([]App, error) {
	s.mu.Lock()
	apps, at, failed, lastErr := s.apps, s.at, s.failed, s.lastErr
	s.mu.Unlock()
	if apps != nil && s.now().Sub(at) < cacheTTL {
		return apps, nil
	}
	if apps == nil && s.now().Sub(failed) < 2*time.Minute {
		return nil, lastErr
	}
	raw, err := s.get(ctx, CatalogURL, maxCatalog)
	if err == nil {
		var fresh []App
		if fresh, err = parseCatalog(raw, s.recipes); err == nil {
			s.mu.Lock()
			s.apps, s.at = fresh, s.now()
			s.mu.Unlock()
			return fresh, nil
		}
	}
	if apps != nil {
		return apps, nil
	}
	err = fmt.Errorf("cannot load the app catalog: %w", err)
	s.mu.Lock()
	s.failed, s.lastErr = s.now(), err
	s.mu.Unlock()
	return nil, err
}

// Find returns the app called name.
func (s *Store) Find(ctx context.Context, name string) (App, error) {
	apps, err := s.Apps(ctx)
	if err != nil {
		return App{}, err
	}
	i := sort.Search(len(apps), func(i int) bool { return apps[i].Name >= name })
	if i < len(apps) && apps[i].Name == name {
		return apps[i], nil
	}
	return App{}, fmt.Errorf("the catalog has no app named %q", name)
}

// Search filters by category and by words in the name, title or description; recipes come first.
func Search(apps []App, q, category string) []App {
	words := strings.Fields(strings.ToLower(q))
	var out []App
	for _, a := range apps {
		if category != "" && !contains(a.Categories, category) {
			continue
		}
		text := strings.ToLower(a.Name + " " + a.Title + " " + a.Description)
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
