package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/v-antonichuk/bedrock-console/internal/catalog"
	"github.com/v-antonichuk/bedrock-console/internal/store"
)

// deployForm fills versions and the chart's default values for repo/chart at the chosen version.
func (s *Server) deployForm(w http.ResponseWriter, r *http.Request, status int, data map[string]any) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	page := "app_new"
	if data["Edit"] == true {
		page = "app_edit"
	}
	if !s.catalogOn() {
		data["Errors"] = []string{errCatalogOff.Error()}
		s.render(w, r, page, http.StatusServiceUnavailable, data)
		return
	}
	repos, _, err := s.repos(ctx)
	if err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, page, http.StatusBadGateway, data)
		return
	}
	repo, ok := catalog.Find(repos, data["RepoName"].(string))
	if !ok && data["RepoName"] == storeRepo.Name {
		repo, ok = storeRepo, true
	}
	if !ok {
		data["Errors"] = []string{"no repository named " + data["RepoName"].(string) + "; add it again to change this app"}
		s.render(w, r, page, http.StatusNotFound, data)
		return
	}
	chart := data["Chart"].(string)
	versions, err := s.Catalog.Versions(ctx, repo, chart)
	if err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, page, http.StatusBadGateway, data)
		return
	}
	v, _ := data["ChartVersion"].(string)
	if v == "" && len(versions) > 0 {
		v = versions[0]
		for _, x := range versions {
			if catalog.Stable(x) {
				v = x
				break
			}
		}
	}
	data["ChartVersion"], data["Versions"], data["Repo"] = v, versions, repo
	if v != "" {
		if defaults, err := s.Catalog.Values(ctx, repo, chart, v); err != nil {
			data["DefaultsError"] = err.Error()
		} else {
			data["Defaults"] = defaults
		}
	}
	s.render(w, r, page, status, data)
}

func (s *Server) appNewPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.deployForm(w, r, http.StatusOK, map[string]any{"RepoName": q.Get("repo"), "Chart": strings.TrimSpace(q.Get("chart")),
		"ChartVersion": q.Get("version"), "Name": q.Get("name")})
}

func (s *Server) appCreate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	form := map[string]any{"RepoName": r.PostFormValue("repo"), "Chart": r.PostFormValue("chart"),
		"ChartVersion": r.PostFormValue("version"), "Name": strings.TrimSpace(r.PostFormValue("name")), "Values": r.PostFormValue("values")}
	in := catalog.Install{Name: form["Name"].(string), Chart: form["Chart"].(string), Version: form["ChartVersion"].(string),
		Values: form["Values"].(string)}
	err := catalog.ValidateName(in.Name)
	if err == nil {
		err = catalog.ValidateValues(in.Values)
	}
	if err == nil && !s.catalogOn() {
		err = errCatalogOff
	}
	if err == nil {
		repos, _, rerr := s.repos(ctx)
		repo, ok := catalog.Find(repos, form["RepoName"].(string))
		switch {
		case rerr != nil:
			err = rerr
		case !ok:
			err = errNoRepo
		default:
			in.Repo = repo
			err = s.Kube.CreateApplication(ctx, s.Cfg.CatalogNamespace, catalog.Application(s.Cfg.CatalogNamespace, in))
			s.audit(r, "app.create", in.Name, err)
		}
	}
	if err != nil {
		form["Error"] = friendly(err)
		s.deployForm(w, r, http.StatusUnprocessableEntity, form)
		return
	}
	appsDone(w, r, "deployed", in.Name)
}

func (s *Server) appEditPage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.URL.Query().Get("name")
	data := map[string]any{"Edit": true, "Name": name, "RepoName": "", "Chart": ""}
	if !s.catalogOn() {
		data["Errors"] = []string{errCatalogOff.Error()}
		s.render(w, r, "app_edit", http.StatusServiceUnavailable, data)
		return
	}
	app, err := s.Kube.CatalogApp(ctx, s.Cfg.CatalogNamespace, name, catalog.RepoAnnotation)
	if err != nil {
		data["Errors"] = []string{friendly(err)}
		s.render(w, r, "app_edit", http.StatusNotFound, data)
		return
	}
	data["RepoName"], data["Chart"], data["Values"], data["RV"] = app.Repo, catalog.ChartOf(app.RepoURL, app.Chart), app.Values, app.ResourceVersion
	data["ChartVersion"] = app.Version
	if v := r.URL.Query().Get("version"); v != "" {
		data["ChartVersion"] = v
	}
	s.deployForm(w, r, http.StatusOK, data)
}

func (s *Server) appUpdate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name, version, values := r.PostFormValue("name"), r.PostFormValue("version"), r.PostFormValue("values")
	form := map[string]any{"Edit": true, "Name": name, "RepoName": r.PostFormValue("repo"), "Chart": r.PostFormValue("chart"),
		"ChartVersion": version, "Values": values, "RV": r.PostFormValue("rv")}
	err := catalog.ValidateValues(values)
	if err == nil && !s.catalogOn() {
		err = errCatalogOff
	}
	if err == nil {
		// Hand-edited values no longer match the install form, so Configure is withdrawn.
		patch := map[string]any{"metadata": map[string]any{"resourceVersion": r.PostFormValue("rv"),
			"annotations": map[string]any{store.SpecAnnotation: nil}},
			"spec": map[string]any{"source": map[string]any{"targetRevision": version,
				"helm": map[string]any{"values": values}}}}
		err = s.Kube.PatchApplication(ctx, s.Cfg.CatalogNamespace, name, patch)
		s.audit(r, "app.update", name, err)
	}
	if err != nil {
		form["Error"] = friendly(err)
		s.deployForm(w, r, http.StatusUnprocessableEntity, form)
		return
	}
	appsDone(w, r, "updated", name)
}

// appRefresh asks Argo CD to compare with the source again now instead of at its next poll.
func (s *Server) appRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.PostFormValue("name")
	err := errCatalogOff
	if s.catalogOn() {
		err = s.Kube.PatchApplication(ctx, s.Cfg.CatalogNamespace, name,
			map[string]any{"metadata": map[string]any{"annotations": map[string]any{"argocd.argoproj.io/refresh": "normal"}}})
	}
	s.audit(r, "app.refresh", name, err)
	if err != nil {
		s.render(w, r, "apps", http.StatusUnprocessableEntity, map[string]any{"Errors": []string{friendly(err)}})
		return
	}
	http.Redirect(w, r, "/apps/app?"+url.Values{"name": {name}}.Encode(), http.StatusSeeOther)
}
