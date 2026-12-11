package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// SpecAnnotation stores the install form's Spec on the Application, for Configure.
const (
	AppAnnotation  = "bedrock.io/store-app"
	SpecAnnotation = "bedrock.io/store-spec"
	MaxVolumeRows  = 16
	maxSpecJSON    = 32 << 10
)

// Form is what the install and configure pages show.
type Form struct {
	Spec      Spec
	EnvText   string
	Answers   map[string]string
	Questions []Question
	Rows      []Volume // the volumes plus two empty rows to add more
}

// NewForm prepares spec for display; environment variables a question owns are shown as that question.
func NewForm(spec Spec, r *Recipe) Form {
	f := Form{Spec: spec, Answers: map[string]string{}}
	owned := map[string]string{}
	if r != nil {
		f.Questions = r.Questions
		for _, q := range r.Questions {
			owned[q.Env] = q.Key
		}
	}
	var lines []string
	for _, e := range spec.Env {
		if key, ok := owned[e.Name]; ok {
			f.Answers[key] = e.Value
			continue
		}
		lines = append(lines, e.Name+"="+e.Value)
	}
	f.EnvText = strings.Join(lines, "\n")
	f.Rows = append(append([]Volume{}, spec.Volumes...), Volume{}, Volume{})
	if len(f.Rows) > MaxVolumeRows {
		f.Rows = f.Rows[:MaxVolumeRows]
	}
	return f
}

// ParseForm reads a submitted install or configure form over base, which supplies what the form does not
// edit (catalog app, command, capabilities). The result is validated.
func ParseForm(v url.Values, base Spec, r *Recipe) (Spec, error) {
	s := base
	s.Image, s.Tag = strings.TrimSpace(v.Get("image")), strings.TrimSpace(v.Get("tag"))
	var err error
	if s.Port, err = strconv.Atoi(strings.TrimSpace(v.Get("port"))); err != nil {
		return s, errors.New("the web port must be a number")
	}
	s.RunAsUser = v.Get("run_as_user") == "on"
	if s.UID, err = strconv.Atoi(strings.TrimSpace(v.Get("uid"))); err != nil {
		return s, errors.New("the user id must be a number")
	}
	if s.GID, err = strconv.Atoi(strings.TrimSpace(v.Get("gid"))); err != nil {
		return s, errors.New("the group id must be a number")
	}
	env := newEnv()
	for i, line := range strings.Split(strings.ReplaceAll(v.Get("env"), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			return s, fmt.Errorf("environment line %d needs NAME=value", i+1)
		}
		env.set(strings.TrimSpace(name), value)
	}
	if r != nil {
		for _, q := range r.Questions {
			answer := v.Get("q_" + q.Key)
			if q.Type == "bool" {
				answer = strconv.FormatBool(answer == "on")
			}
			if q.Type == "select" && !contains(q.Options, answer) {
				return s, fmt.Errorf("%s: pick one of the offered values", q.Label)
			}
			env.set(q.Env, answer)
		}
	}
	s.Env = env.list()
	s.Volumes = nil
	for i := 0; i < MaxVolumeRows; i++ {
		n := strconv.Itoa(i)
		vol := Volume{Name: strings.TrimSpace(v.Get("vol_name_" + n)), Path: strings.TrimSpace(v.Get("vol_path_" + n)),
			Size: strings.TrimSpace(v.Get("vol_size_" + n)), Temp: v.Get("vol_temp_"+n) == "on"}
		if vol.Name == "" && vol.Path == "" {
			continue
		}
		if vol.Temp {
			vol.Size = ""
		}
		s.Volumes = append(s.Volumes, vol)
	}
	s.Media, s.MediaPath = v.Get("media"), strings.TrimSpace(v.Get("media_path"))
	if s.Media == "" {
		s.MediaPath = ""
	}
	s.Expose = v.Get("expose") == "on"
	s.Memory = strings.TrimSpace(v.Get("memory"))
	return s, s.Validate()
}

// EncodeSpec is the annotation value; DecodeSpec reads it back.
func EncodeSpec(s Spec) (string, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	if len(b) > maxSpecJSON {
		return "", errors.New("the settings are larger than 32 KiB")
	}
	return string(b), nil
}

// DecodeSpec parses a stored Spec; an app edited by hand has none.
func DecodeSpec(raw string) (Spec, error) {
	var s Spec
	if raw == "" {
		return s, errors.New("this app's values were edited by hand, so the install form no longer applies; use Edit values")
	}
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return s, fmt.Errorf("the stored settings are unreadable: %w", err)
	}
	return s, nil
}
