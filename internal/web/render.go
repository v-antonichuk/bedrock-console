package web

import (
	"bytes"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/v-antonichuk/bedrock-console/internal/source"
)

var pageNames = []string{"login", "overview", "storage", "shares", "cluster",
	"dataset_new", "dataset_edit", "dataset_delete", "users", "user_new", "user_password", "user_delete",
	"apps", "app", "app_new", "app_edit", "app_delete", "app_repo_new", "app_browse",
	"store", "store_app", "store_install"}

// partials are shared blocks some pages include.
var partials = map[string][]string{"app_new": {"app_form"}, "app_edit": {"app_form"}}

func parsePages() (map[string]*template.Template, error) {
	pages := map[string]*template.Template{}
	for _, name := range pageNames {
		files := []string{"assets/templates/layout.html", "assets/templates/" + name + ".html"}
		for _, p := range partials[name] {
			files = append(files, "assets/templates/"+p+".html")
		}
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(assets, files...)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}
		pages[name] = t
	}
	return pages, nil
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, page string, status int, data map[string]any) {
	data["Page"] = page
	data["Node"] = s.Cfg.NodeName
	data["Version"] = s.Version
	data["Session"] = session(r)
	data["Writable"] = s.Helper != nil
	// Forms must not be replaced while typing.
	data["NoRefresh"] = strings.HasPrefix(page, "dataset_") || strings.HasPrefix(page, "user_") ||
		strings.HasPrefix(page, "app_") || strings.HasPrefix(page, "store")
	var buf bytes.Buffer
	if err := s.pages[page].Execute(&buf, data); err != nil {
		s.Log.Error("render", "page", page, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

var funcs = template.FuncMap{
	"bytes": humanBytes,
	"pct":   func(v float64) string { return fmt.Sprintf("%.0f%%", v*100) },
	"num":   func(v float64) string { return fmt.Sprintf("%.2f", v) },
	"ago":   ago,
	"duration": func(sec float64) string {
		d := time.Duration(sec) * time.Second
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	},
	"chart": chart,
	"dict":  dict,
	"media": mediaLink,
	"add":   func(a, b int) int { return a + b },
}

// dict builds a map for passing several values to a sub-template.
func dict(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		k, _ := kv[i].(string)
		m[k] = kv[i+1]
	}
	return m
}

func humanBytes(v any) string {
	var f float64
	switch n := v.(type) {
	case uint64:
		f = float64(n)
	case float64:
		f = n
	case int:
		f = float64(n)
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", f, units[i])
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}
}

// chart draws a line chart as inline SVG. fixedMax > 0 pins the y axis (e.g. 1 for ratios).
// Presentation uses classes only, so the CSP needs no 'unsafe-inline'.
func chart(title string, points []source.Point, fixedMax float64, format string) template.HTML {
	const w, h = 300.0, 80.0
	if len(points) < 2 {
		return template.HTML(`<p class="muted">No data for ` + template.HTMLEscapeString(title) + `.</p>`)
	}
	lo, hi := points[0].T, points[len(points)-1].T
	maxV := fixedMax
	for _, p := range points {
		if fixedMax <= 0 && p.V > maxV {
			maxV = p.V
		}
	}
	if maxV <= 0 {
		maxV = 1
	}
	span := hi.Sub(lo).Seconds()
	var line strings.Builder
	for i, p := range points {
		x := w * p.T.Sub(lo).Seconds() / span
		y := h - h*math.Min(p.V, maxV)/maxV
		fmt.Fprintf(&line, "%s%.1f,%.1f ", map[bool]string{true: "M", false: "L"}[i == 0], x, y)
	}
	last := points[len(points)-1].V
	label := formatValue(last, format)
	path := strings.TrimSpace(line.String())
	area := fmt.Sprintf("%s L%.1f,%.1f L0,%.1f Z", path, w, h, h)
	esc := template.HTMLEscapeString
	return template.HTML(fmt.Sprintf(`<figure class="chart"><figcaption>%s <strong>%s</strong></figcaption>`+
		`<svg viewBox="0 0 %.0f %.0f" preserveAspectRatio="none" role="img" aria-label="%s, now %s, max %s">`+
		`<path class="area" d="%s"/><path class="line" d="%s"/></svg>`+
		`<div class="axis"><span>%s</span><span>max %s</span></div></figure>`,
		esc(title), esc(label), w, h, esc(title), esc(label), esc(formatValue(maxV, format)),
		area, path, esc(lo.Format("15:04")), esc(formatValue(maxV, format))))
}

func formatValue(v float64, format string) string {
	switch format {
	case "pct":
		return fmt.Sprintf("%.0f%%", v*100)
	case "bytes/s":
		return humanBytes(v) + "/s"
	default:
		return fmt.Sprintf("%.2f", v)
	}
}
