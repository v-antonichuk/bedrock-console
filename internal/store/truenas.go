package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
)

// The TrueNAS apps catalog (LGPL-3.0). Only these trains are offered: test, dev and enterprise are not.
const (
	CatalogURL = "https://raw.githubusercontent.com/truenas/apps/master/catalog.json"
	RawBase    = "https://raw.githubusercontent.com/truenas/apps/master/ix-dev/"
	MediaHost  = "media.sys.truenas.net"
	maxCatalog = 16 << 20
)

var trains = []string{"stable", "community"}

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
// A TrueNAS app's ID is its name, which is also what recipes and installs from v0.5 refer to.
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
			a := App{ID: key, Name: key, Source: TrueNAS, Train: train, Title: r.Title, Description: r.Description,
				Home: httpsOnly(r.Home), Icon: mediaURL(r.Icon), Version: r.Version, AppVersion: r.AppVersion,
				Updated: r.Updated, Categories: r.Categories, Readme: readmeText(r.Readme), UID: 568, GID: 568,
				Maintainer: "TrueNAS " + train}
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
	return apps, nil
}

func httpsOnly(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Scheme == "https" && u.Host != "" {
		return u.String()
	}
	return ""
}
