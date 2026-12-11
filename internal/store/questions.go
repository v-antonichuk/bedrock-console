package store

import (
	"fmt"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// question is one TrueNAS questions.yaml entry; only defaults are read, the forms are Bedrock's own.
type question struct {
	Variable string `yaml:"variable"`
	Schema   struct {
		Type    string     `yaml:"type"`
		Default any        `yaml:"default"`
		Attrs   []question `yaml:"attrs"`
	} `yaml:"schema"`
}

// sources is what a template's values.* expressions can be resolved from.
type sources struct {
	Questions []question
	Consts    map[string]any
	UID, GID  int
}

func parseQuestions(raw []byte) ([]question, error) {
	var doc struct {
		Questions []question `yaml:"questions"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("questions.yaml: %w", err)
	}
	return doc.Questions, nil
}

// lookup finds the default at a dotted path, e.g. network.web_port.port_number.
func lookup(qs []question, path []string) (any, bool) {
	for i, p := range path {
		var next *question
		for j := range qs {
			if qs[j].Variable == p {
				next = &qs[j]
				break
			}
		}
		if next == nil {
			return nil, false
		}
		if i == len(path)-1 {
			return next.Schema.Default, true
		}
		qs = next.Schema.Attrs
	}
	return nil, false
}

// scalar formats a YAML scalar the way the TrueNAS library writes environment values.
func scalar(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case int:
		return strconv.Itoa(x), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	}
	return "", false
}

// resolve evaluates one template expression: a quoted literal, a number, or a values.* reference whose
// value is fixed (consts, run_as, or a question default). Anything else is not resolvable.
func (s sources) resolve(expr string) (string, bool) {
	expr = strings.TrimSpace(expr)
	if n := len(expr); n >= 2 && (expr[0] == '"' && expr[n-1] == '"' || expr[0] == '\'' && expr[n-1] == '\'') {
		inner := expr[1 : n-1]
		return inner, !strings.ContainsAny(inner, `"'{}`)
	}
	if _, err := strconv.Atoi(expr); err == nil {
		return expr, true
	}
	if !strings.HasPrefix(expr, "values.") || strings.ContainsAny(expr, " |~()[]+") {
		return "", false
	}
	path := strings.Split(strings.TrimPrefix(expr, "values."), ".")
	switch {
	case path[0] == "consts" && len(path) == 2:
		return scalar(s.Consts[path[1]])
	case expr == "values.run_as.user":
		return strconv.Itoa(s.UID), true
	case expr == "values.run_as.group":
		return strconv.Itoa(s.GID), true
	}
	v, ok := lookup(s.Questions, path)
	if !ok {
		return "", false
	}
	return scalar(v)
}

// list parses a template list literal such as ["--port", values.network.web_port.port_number].
func (s sources) list(expr string) ([]string, bool) {
	expr = strings.TrimSpace(expr)
	if len(expr) < 2 || expr[0] != '[' || expr[len(expr)-1] != ']' {
		return nil, false
	}
	var out []string
	for _, item := range splitArgs(expr[1 : len(expr)-1]) {
		v, ok := s.resolve(item)
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

// splitArgs splits on top-level commas, keeping quoted strings and brackets whole.
func splitArgs(s string) []string {
	var out []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case c == ',' && depth == 0:
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	if rest := strings.TrimSpace(s[start:]); rest != "" {
		out = append(out, rest)
	}
	return out
}
