package store

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Spec is everything an install form sets. It is stored on the Application (annotation) so the app can be
// reconfigured with the same form, and it renders the app-template values Argo CD deploys.
type Spec struct {
	App       string   `json:"app"`
	Train     string   `json:"train"`
	Image     string   `json:"image"`
	Tag       string   `json:"tag"`
	Port      int      `json:"port"`
	RunAsUser bool     `json:"run_as_user"`
	UID       int      `json:"uid"`
	GID       int      `json:"gid"`
	Command   []string `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	Caps      []string `json:"caps,omitempty"`
	Env       []EnvVar `json:"env,omitempty"`
	Volumes   []Volume `json:"volumes,omitempty"`
	Media     string   `json:"media,omitempty"` // "", "ro" or "rw"
	MediaPath string   `json:"media_path,omitempty"`
	Expose    bool     `json:"expose"`
	Memory    string   `json:"memory,omitempty"`
}

// EnvVar is one environment variable of the app container.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Volume is a ZFS-backed claim (or, Temp, an emptyDir) mounted at Path.
type Volume struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size string `json:"size,omitempty"`
	Temp bool   `json:"temp,omitempty"`
}

var (
	imageRepo = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?(:[0-9]{1,5})?(/[a-z0-9]([a-z0-9._-]*[a-z0-9])?)+$|^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`)
	imageTag  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}(@sha256:[a-f0-9]{64})?$`)
	envName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,127}$`)
	volName   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	mountPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]{0,250}$`)
	sizeGi    = regexp.MustCompile(`^[1-9][0-9]{0,3}Gi$`)
	memory    = regexp.MustCompile(`^[1-9][0-9]{0,4}(Mi|Gi)$`)
)

// Validate checks every field against what the form allows; the error names the field.
func (s Spec) Validate() error {
	var errs []string
	bad := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }
	if len(s.Image) > 255 || !imageRepo.MatchString(s.Image) {
		bad("image %q is not a valid image name", s.Image)
	}
	if !imageTag.MatchString(s.Tag) {
		bad("tag %q is not a valid image tag", s.Tag)
	}
	if s.Port < 1 || s.Port > 65535 {
		bad("the web port must be 1 to 65535")
	}
	if s.UID < 0 || s.UID > 65535 || s.GID < 0 || s.GID > 65535 {
		bad("user and group ids must be 0 to 65535")
	}
	if len(s.Command) > 32 || len(s.Args) > 32 || longest(s.Command) > 1024 || longest(s.Args) > 1024 {
		bad("command and arguments allow 32 items of up to 1024 characters")
	}
	for _, c := range s.Caps {
		if !BaselineCaps[c] {
			bad("capability %s is not allowed", c)
		}
	}
	if len(s.Env) > 64 {
		bad("at most 64 environment variables")
	}
	seenEnv := map[string]bool{}
	for _, e := range s.Env {
		if !envName.MatchString(e.Name) || len(e.Value) > 4096 || seenEnv[e.Name] {
			bad("environment variable %q is invalid, repeated or longer than 4096 characters", e.Name)
		}
		seenEnv[e.Name] = true
	}
	s.validateMounts(bad)
	if s.Memory != "" && !memory.MatchString(s.Memory) {
		bad("memory limit %q must look like 512Mi or 4Gi", s.Memory)
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (s Spec) validateMounts(bad func(string, ...any)) {
	if len(s.Volumes) > 16 {
		bad("at most 16 volumes")
	}
	names, paths := map[string]bool{"media": true}, map[string]bool{}
	for _, v := range s.Volumes {
		if !volName.MatchString(v.Name) || names[v.Name] {
			bad("volume name %q must be a unique short lowercase name (not media)", v.Name)
		}
		if !cleanPath(v.Path) || paths[v.Path] {
			bad("volume %s: mount path %q must be a unique absolute path", v.Name, v.Path)
		}
		if !v.Temp && !sizeGi.MatchString(v.Size) {
			bad("volume %s: size %q must look like 10Gi", v.Name, v.Size)
		}
		names[v.Name], paths[v.Path] = true, true
	}
	switch s.Media {
	case "":
	case "ro", "rw":
		if !cleanPath(s.MediaPath) || paths[s.MediaPath] {
			bad("media path %q must be an absolute path no volume uses", s.MediaPath)
		}
	default:
		bad("media access must be none, ro or rw")
	}
}

func cleanPath(p string) bool {
	return mountPath.MatchString(p) && p != "/" && !strings.Contains(p, "//") && !strings.Contains(p, "/..") &&
		!strings.Contains(p, "/./") && !strings.HasSuffix(p, "/.")
}

func longest(list []string) int {
	n := 0
	for _, s := range list {
		n = max(n, len(s))
	}
	return n
}

// envList keeps first-set order and lets later sets override.
type envList struct {
	order []string
	vals  map[string]string
}

func newEnv() *envList { return &envList{vals: map[string]string{}} }

func (e *envList) set(k, v string) {
	if _, ok := e.vals[k]; !ok {
		e.order = append(e.order, k)
	}
	e.vals[k] = v
}

func (e *envList) list() []EnvVar {
	out := make([]EnvVar, 0, len(e.order))
	for _, k := range e.order {
		out = append(out, EnvVar{Name: k, Value: e.vals[k]})
	}
	return out
}
