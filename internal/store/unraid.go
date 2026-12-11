package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Unraid Community Applications: one feed with every Docker template, rebuilt daily. It has no licence of
// its own (each template belongs to its author's repository), so Bedrock reads it at runtime and never
// ships it. The small feed lacks the settings, so the full one is fetched.
const (
	UnraidFeedURL = "https://raw.githubusercontent.com/Squidly271/AppFeed/master/applicationFeed.json"
	maxUnraidFeed = 48 << 20
)

type unraidConfig struct {
	Value any            `json:"value"`
	Attr  map[string]any `json:"@attributes"`
}

// unraidTemplate is the part of a feed entry Bedrock reads. Field types vary between templates, so the
// loose ones are any and read through str.
type unraidTemplate struct {
	Name         any             `json:"Name"`
	Repo         string          `json:"Repo"`
	Repository   string          `json:"Repository"`
	WebUI        string          `json:"WebUI"`
	Network      any             `json:"Network"`
	Privileged   any             `json:"Privileged"`
	ExtraParams  string          `json:"ExtraParams"`
	PostArgs     string          `json:"PostArgs"`
	Requires     string          `json:"Requires"`
	Overview     string          `json:"Overview"`
	Icon         string          `json:"Icon"`
	Screenshot   json.RawMessage `json:"Screenshot"`
	CategoryList []string        `json:"CategoryList"`
	Project      string          `json:"Project"`
	Support      string          `json:"Support"`
	Plugin       any             `json:"Plugin"`
	Deprecated   any             `json:"Deprecated"`
	Blacklist    any             `json:"Blacklist"`
	Downloads    float64         `json:"downloads"`
	LastUpdate   int64           `json:"LastUpdate"`
	TemplatePath string          `json:"TemplatePath"`
	Config       json.RawMessage `json:"Config"`
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		return fmt.Sprint(x)
	case bool:
		return fmt.Sprint(x)
	}
	return ""
}

func truthy(v any) bool { return strings.EqualFold(str(v), "true") }

// configs returns the template's settings (the feed holds a list, or one object when there is one).
func (t *unraidTemplate) configs() []unraidConfig {
	var list []unraidConfig
	if json.Unmarshal(t.Config, &list) == nil {
		return list
	}
	var one unraidConfig
	if json.Unmarshal(t.Config, &one) == nil && one.Attr != nil {
		return []unraidConfig{one}
	}
	return nil
}

var (
	nonSlug   = regexp.MustCompile(`[^a-z0-9]+`)
	camelCase = regexp.MustCompile(`([a-z])([A-Z])`)
)

func slug(s string, n int) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > n {
		s = strings.TrimRight(s[:n], "-")
	}
	return s
}

// maintainer turns "linuxserver's Repository" into "linuxserver".
func maintainer(repo string) string {
	for _, suffix := range []string{"'s Repository", "' Repository", " Repository"} {
		repo = strings.TrimSuffix(repo, suffix)
	}
	return strings.TrimSpace(repo)
}

// splitImage reads "registry/name:tag" (tag defaults to latest) and checks both parts.
func splitImage(ref string) (string, string, bool) {
	ref = strings.TrimSpace(ref)
	name, tag := ref, "latest"
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		name, tag = ref[:i], ref[i+1:]
	}
	name = strings.ToLower(name)
	return name, tag, len(name) <= 255 && imageRepo.MatchString(name) && imageTag.MatchString(tag)
}

// category turns "MediaServer-Video" or "Tools:Utilities" into "Media Server".
func category(c string) string {
	c = strings.FieldsFunc(c, func(r rune) bool { return r == '-' || r == ':' })[0]
	return camelCase.ReplaceAllString(c, "$1 $2")
}

// parseUnraid keeps the Docker templates that are not deprecated or blacklisted and name a valid image.
// IDs are "ur-<name>-<maintainer>"; when two templates still clash, the most downloaded one is kept.
func parseUnraid(raw []byte, _ map[string]Recipe) ([]App, error) {
	var doc struct {
		Applist []json.RawMessage `json:"applist"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("the Unraid feed is not valid JSON: %w", err)
	}
	var tpls []*unraidTemplate
	for _, entry := range doc.Applist {
		t := &unraidTemplate{}
		if json.Unmarshal(entry, t) != nil || t.Plugin != nil || truthy(t.Deprecated) || truthy(t.Blacklist) ||
			slug(str(t.Name), 40) == "" {
			continue
		}
		if _, _, ok := splitImage(t.Repository); ok {
			tpls = append(tpls, t)
		}
	}
	sort.SliceStable(tpls, func(i, j int) bool {
		if tpls[i].Downloads != tpls[j].Downloads {
			return tpls[i].Downloads > tpls[j].Downloads
		}
		return tpls[i].TemplatePath < tpls[j].TemplatePath
	})
	seen := map[string]bool{}
	var apps []App
	for _, t := range tpls {
		a := unraidApp(t)
		if !seen[a.ID] {
			seen[a.ID] = true
			apps = append(apps, a)
		}
	}
	if len(apps) == 0 {
		return nil, errors.New("the Unraid feed lists no Docker templates")
	}
	return apps, nil
}

func unraidApp(t *unraidTemplate) App {
	title, who := str(t.Name), maintainer(t.Repo)
	id := "ur-" + slug(title, 40)
	if s := slug(who, 40); s != "" {
		id += "-" + s
	}
	_, tag, _ := splitImage(t.Repository)
	readme := readmeText(markup(t.Overview))
	a := App{ID: id, Name: slug(title, 40), Source: Unraid, Train: Unraid, Title: title, Maintainer: who,
		Home: httpsOnly(t.Project), Support: httpsOnly(t.Support), Icon: mediaURL(t.Icon), AppVersion: tag,
		Readme: readme, Downloads: int64(t.Downloads), UID: 568, GID: 568, tpl: t}
	if len(readme) > 0 {
		a.Description = readme[0]
		if len(a.Description) > 300 {
			a.Description = strings.TrimSpace(a.Description[:297]) + "…"
		}
	}
	if t.LastUpdate > 0 {
		a.Updated = time.Unix(t.LastUpdate, 0).UTC().Format("2006-01-02")
	}
	for _, c := range t.CategoryList {
		if strings.Trim(c, "-:") != "" && !contains(a.Categories, category(c)) {
			a.Categories = append(a.Categories, category(c))
		}
	}
	var shots []string
	if json.Unmarshal(t.Screenshot, &shots) != nil {
		var one string
		if json.Unmarshal(t.Screenshot, &one) == nil {
			shots = []string{one}
		}
	}
	for _, s := range shots {
		if u := mediaURL(s); u != "" && len(a.Screenshots) < 12 {
			a.Screenshots = append(a.Screenshots, u)
		}
	}
	return a
}

var (
	bbcode   = regexp.MustCompile(`\[/?(b|i|u|br|center|color[^\]]*|font[^\]]*|size[^\]]*|url[^\]]*|img|list|\*)\]`)
	emphasis = regexp.MustCompile(`\*\*|__`)
)

// markup removes the BBCode and Markdown emphasis template authors use in descriptions.
func markup(s string) string { return emphasis.ReplaceAllString(bbcode.ReplaceAllString(s, ""), "") }
