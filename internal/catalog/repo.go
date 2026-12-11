// Package catalog reads public chart sources (HTTPS Helm repositories and OCI registries) and builds the
// Argo CD Applications the Console deploys from them (ADR 0003).
package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Repo is a chart source: an HTTPS Helm repository with an index.yaml, or an OCI path holding charts.
type Repo struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// OCI reports whether the repository is an OCI registry path (no index; charts are named by hand).
func (r Repo) OCI() bool { return strings.HasPrefix(r.URL, "oci://") }

var repoName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// ValidateRepo accepts https:// and oci:// URLs without credentials, query or fragment.
func ValidateRepo(r Repo) error {
	if !repoName.MatchString(r.Name) {
		return errors.New("the name must be 1 to 32 lowercase letters, digits or '-'")
	}
	if len(r.URL) > 256 {
		return errors.New("the URL is too long")
	}
	u, err := url.Parse(r.URL)
	if err != nil {
		return fmt.Errorf("the URL does not parse: %w", err)
	}
	switch {
	case u.Scheme != "https" && u.Scheme != "oci":
		return errors.New("the URL must start with https:// (Helm repository) or oci:// (OCI registry)")
	case u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return errors.New("the URL needs a host and no credentials, query or fragment")
	case u.Scheme == "oci" && strings.Trim(u.Path, "/") == "":
		return errors.New("an OCI URL needs a path, e.g. oci://ghcr.io/bjw-s-labs/helm")
	}
	return nil
}

// Normalize trims the URL to the form stored and compared.
func Normalize(r Repo) Repo {
	return Repo{Name: strings.TrimSpace(r.Name), URL: strings.TrimRight(strings.TrimSpace(r.URL), "/")}
}

// ParseRepos reads the stored list; an empty document is an empty list.
func ParseRepos(doc string) ([]Repo, error) {
	var repos []Repo
	if strings.TrimSpace(doc) == "" {
		return repos, nil
	}
	if err := json.Unmarshal([]byte(doc), &repos); err != nil {
		return nil, fmt.Errorf("catalog: stored repositories: %w", err)
	}
	return repos, nil
}

// AddRepo returns the list with r added, refusing duplicate names or URLs.
func AddRepo(repos []Repo, r Repo) ([]Repo, error) {
	r = Normalize(r)
	if err := ValidateRepo(r); err != nil {
		return nil, err
	}
	for _, x := range repos {
		if x.Name == r.Name || x.URL == r.URL {
			return nil, fmt.Errorf("%s is already registered as %s", x.URL, x.Name)
		}
	}
	out := append(append([]Repo{}, repos...), r)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// RemoveRepo returns the list without the named repository.
func RemoveRepo(repos []Repo, name string) ([]Repo, error) {
	out := make([]Repo, 0, len(repos))
	for _, x := range repos {
		if x.Name != name {
			out = append(out, x)
		}
	}
	if len(out) == len(repos) {
		return nil, fmt.Errorf("no repository named %q", name)
	}
	return out, nil
}

// Find returns the named repository.
func Find(repos []Repo, name string) (Repo, bool) {
	for _, x := range repos {
		if x.Name == name {
			return x, true
		}
	}
	return Repo{}, false
}

// EncodeRepos is the stored form.
func EncodeRepos(repos []Repo) string {
	b, _ := json.MarshalIndent(repos, "", "  ")
	return string(b) + "\n"
}
