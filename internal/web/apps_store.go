package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/v-antonichuk/bedrock-console/internal/catalog"
	"github.com/v-antonichuk/bedrock-console/internal/store"
)

// Store apps are app-template releases; the chart version comes from the bedrock versions file.
const defaultAppTemplate = "5.4.0"

var (
	storeRepo   = catalog.Repo{Name: "app-store", URL: "oci://ghcr.io/bjw-s-labs/helm"}
	errStoreOff = errors.New("the app store is off: the cluster or catalog_namespace is not configured")
)

func (s *Server) storeOn() bool { return s.catalogOn() && s.Store != nil }

func (s *Server) appTemplateVersion() string {
	if s.Cfg.AppTemplateVersion != "" {
		return s.Cfg.AppTemplateVersion
	}
	return defaultAppTemplate
}

func (s *Server) storeCluster() store.Cluster {
	tz := s.Cfg.Timezone
	if tz == "" {
		tz = "Etc/UTC"
	}
	return store.Cluster{Domain: s.Cfg.AppsDomain, NFSServer: s.Cfg.NFSServer, MediaExport: s.Cfg.MediaExport,
		MediaGID: s.Cfg.MediaGID, StorageClass: "bedrock-zfs", Timezone: tz}
}

// mediaLink is the Console URL that serves a catalog image.
func mediaLink(u string) string {
	if u == "" {
		return ""
	}
	return "/apps/media?" + url.Values{"u": {u}}.Encode()
}

// discover lists catalog apps, 48 per page, with Bedrock recipes first.
func (s *Server) discover(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	q, category, source := strings.TrimSpace(r.URL.Query().Get("q")), r.URL.Query().Get("category"), r.URL.Query().Get("source")
	if _, ok := store.SourceTitles[source]; !ok {
		source = ""
	}
	data := map[string]any{"Q": q, "Category": category, "Source": source, "Sources": store.SourceTitles}
	if !s.storeOn() {
		data["Errors"] = []string{errStoreOff.Error()}
		s.render(w, r, "store", http.StatusServiceUnavailable, data)
		return
	}
	apps, err := s.Store.Apps(ctx)
	if err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, "store", http.StatusBadGateway, data)
		return
	}
	data["Warnings"] = s.Store.Problems()
	found := store.Search(apps, q, category, source)
	pages := max(1, (len(found)+store.PageSize-1)/store.PageSize)
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = min(max(page, 1), pages)
	lo, hi := (page-1)*store.PageSize, min(page*store.PageSize, len(found))
	link := func(p int) string {
		return "/apps/discover?" + url.Values{"q": {q}, "category": {category}, "source": {source},
			"page": {strconv.Itoa(p)}}.Encode()
	}
	data["Apps"], data["Total"], data["Categories"] = found[lo:hi], len(found), store.Categories(apps)
	data["Page"], data["Pages"] = page, pages
	if page > 1 {
		data["Prev"] = link(page - 1)
	}
	if page < pages {
		data["Next"] = link(page + 1)
	}
	s.render(w, r, "store", http.StatusOK, data)
}

// discoverApp shows one app: screenshots, readme, and whether and how Bedrock can install it.
func (s *Server) discoverApp(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	data := map[string]any{"Name": r.URL.Query().Get("name"), "Sources": store.SourceTitles}
	if !s.storeOn() {
		data["Errors"] = []string{errStoreOff.Error()}
		s.render(w, r, "store_app", http.StatusServiceUnavailable, data)
		return
	}
	app, err := s.Store.Find(ctx, data["Name"].(string))
	if err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, "store_app", http.StatusNotFound, data)
		return
	}
	data["App"] = app
	if recipe, ok := s.Store.Recipe(app.ID); ok {
		data["Recipe"] = recipe
	}
	if d, err := s.Store.Details(ctx, app); err != nil {
		data["DetailsError"] = err.Error()
	} else {
		data["Details"] = d
	}
	s.render(w, r, "store_app", http.StatusOK, data)
}

// media serves a catalog icon or screenshot. The sandbox CSP keeps an SVG opened directly from running
// script in the Console's origin.
func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	if !s.storeOn() {
		http.Error(w, errStoreOff.Error(), http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := withTimeout(r)
	defer cancel()
	body, contentType, err := s.Store.Media(ctx, r.URL.Query().Get("u"))
	if err != nil {
		http.Error(w, "image unavailable", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(body)
}

// storeIcons maps installed store apps (name → catalog app ID) to their icons; an unavailable catalog just
// shows none.
func (s *Server) storeIcons(r *http.Request, apps map[string]string) map[string]string {
	icons := map[string]string{}
	if !s.storeOn() || len(apps) == 0 {
		return icons
	}
	ctx, cancel := withTimeout(r)
	defer cancel()
	for name, catalogName := range apps {
		if a, err := s.Store.Find(ctx, catalogName); err == nil {
			icons[name] = mediaLink(a.Icon)
		}
	}
	return icons
}
