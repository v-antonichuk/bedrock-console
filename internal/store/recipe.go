package store

import (
	"embed"
	"fmt"
	"path"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

//go:embed recipes/*.yaml
var recipeFiles embed.FS

// Recipe is Bedrock's tested adjustment of a translated TrueNAS app: storage sizes, media access, extra
// settings and the questions its install form asks. The image still comes from the TrueNAS catalog.
type Recipe struct {
	Name      string            `yaml:"name"`
	Tested    string            `yaml:"tested"`
	Port      int               `yaml:"port"`
	Sizes     map[string]string `yaml:"volume_sizes"`
	Volumes   []Volume          `yaml:"volumes"`
	DropVols  []string          `yaml:"drop_volumes"` // TrueNAS volumes replaced by the media share
	Env       map[string]string `yaml:"env"`
	DropEnv   []string          `yaml:"drop_env"`
	Media     string            `yaml:"media"`
	MediaMode string            `yaml:"media_mode"`
	Memory    string            `yaml:"memory"`
	Notes     []string          `yaml:"notes"`
	Questions []Question        `yaml:"questions"`
	// IgnoreImages are TrueNAS side images the app runs without here (e.g. SQLite instead of Postgres).
	IgnoreImages []string  `yaml:"ignore_images"`
	Caps         *[]string `yaml:"caps"` // replaces the capabilities TrueNAS asks for
	Command      []string  `yaml:"command"`
	Args         []string  `yaml:"args"`
}

// Question is one field of a recipe's install form; its answer becomes the environment variable Env.
type Question struct {
	Key         string   `yaml:"key"`
	Label       string   `yaml:"label"`
	Description string   `yaml:"description"`
	Type        string   `yaml:"type"` // text, password, bool or select
	Env         string   `yaml:"env"`
	Default     string   `yaml:"default"`
	Options     []string `yaml:"options"`
}

// Recipes loads the embedded recipes; a broken recipe is a build defect, caught by the tests.
func Recipes() map[string]Recipe {
	out := map[string]Recipe{}
	entries, _ := recipeFiles.ReadDir("recipes")
	for _, e := range entries {
		raw, err := recipeFiles.ReadFile(path.Join("recipes", e.Name()))
		if err != nil {
			continue
		}
		var r Recipe
		if err := yaml.Unmarshal(raw, &r); err == nil && r.Name != "" {
			out[r.Name] = r
		}
	}
	return out
}

// check reports problems in a recipe (tests run it over every embedded file).
func (r Recipe) check() error {
	if !safeName.MatchString(r.Name) || r.Tested == "" {
		return fmt.Errorf("recipe %q needs a name and a tested date", r.Name)
	}
	for _, q := range r.Questions {
		ok := map[string]bool{"text": true, "password": true, "bool": true, "select": true}[q.Type]
		if !ok || q.Key == "" || q.Label == "" || !envName.MatchString(q.Env) ||
			(q.Type == "select") != (len(q.Options) > 0) {
			return fmt.Errorf("recipe %s: question %q is incomplete", r.Name, q.Key)
		}
	}
	if r.Media != "" && (!cleanPath(r.Media) || (r.MediaMode != "ro" && r.MediaMode != "rw")) {
		return fmt.Errorf("recipe %s: media path %q or mode %q", r.Name, r.Media, r.MediaMode)
	}
	if r.Caps != nil {
		for _, c := range *r.Caps {
			if !BaselineCaps[c] {
				return fmt.Errorf("recipe %s: capability %s is not allowed by Pod Security baseline", r.Name, c)
			}
		}
	}
	return nil
}

// finish applies the recipe (if any) and turns what is still missing into blockers.
func (d *Details) finish(r *Recipe) {
	if r != nil {
		d.Warnings = nil // a recipe is tested as a whole
		r.apply(d)
		if r.Caps != nil {
			d.caps = *r.Caps
		}
		if len(r.Command) > 0 || len(r.Args) > 0 {
			d.Spec.Command, d.Spec.Args, d.cmdUnread = r.Command, r.Args, false
		}
	}
	var extra []string
	for _, img := range d.extra {
		if r == nil || !contains(r.IgnoreImages, img) {
			extra = append(extra, img)
		}
	}
	if len(extra) > 0 {
		d.Blockers = append(d.Blockers, "also needs "+strings.Join(extra, ", ")+" (several images)")
	}
	d.Spec.Caps = nil
	for _, c := range d.caps {
		if !BaselineCaps[c] {
			d.Blockers = append(d.Blockers, "needs capability "+c)
		} else if !contains(d.Spec.Caps, c) {
			d.Spec.Caps = append(d.Spec.Caps, c)
		}
	}
	if d.cmdUnread {
		d.Blockers = append(d.Blockers, "starts with a command Bedrock cannot read")
	}
	if d.Spec.Port == 0 {
		d.Warnings = append(d.Warnings, "No web port found; enter the port the app listens on.")
	}
}

// apply overlays the recipe on a translated spec.
func (r Recipe) apply(d *Details) {
	s := &d.Spec
	if r.Port != 0 {
		s.Port = r.Port
	}
	for i := range s.Volumes {
		if size, ok := r.Sizes[s.Volumes[i].Name]; ok && !s.Volumes[i].Temp {
			s.Volumes[i].Size = size
		}
	}
	var vols []Volume
	for _, v := range s.Volumes {
		if !contains(r.DropVols, v.Name) {
			vols = append(vols, v)
		}
	}
	s.Volumes = append(vols, r.Volumes...)
	env := newEnv()
	drop := map[string]bool{}
	for _, k := range r.DropEnv {
		drop[k] = true
		d.Warnings = without(d.Warnings, "TrueNAS sets "+k+" ")
	}
	for _, e := range s.Env {
		if !drop[e.Name] {
			env.set(e.Name, e.Value)
		}
	}
	keys := make([]string, 0, len(r.Env))
	for k := range r.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env.set(k, r.Env[k])
	}
	for _, q := range r.Questions {
		env.set(q.Env, q.Default)
	}
	s.Env = env.list()
	if r.Media != "" {
		s.Media, s.MediaPath = r.MediaMode, r.Media
	}
	s.Memory = r.Memory
}

func without(list []string, prefix string) []string {
	var out []string
	for _, s := range list {
		if !strings.HasPrefix(s, prefix) {
			out = append(out, s)
		}
	}
	return out
}
