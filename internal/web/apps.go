package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/v-antonichuk/bedrock-console/internal/catalog"
	"github.com/v-antonichuk/bedrock-console/internal/source"
	"github.com/v-antonichuk/bedrock-console/internal/store"
)

// The repository list lives in one ConfigMap in the catalog namespace (created by the bedrock console role).
const (
	reposConfigMap = "catalog-repos"
	reposKey       = "repos.json"
)

var (
	errCatalogOff = errors.New("apps are off: the cluster or catalog_namespace is not configured")
	errNoRepo     = errors.New("that repository is no longer registered")
)

func (s *Server) catalogOn() bool {
	return s.Kube != nil && s.Cfg.CatalogNamespace != "" && s.Catalog != nil
}

func appsDone(w http.ResponseWriter, r *http.Request, action, name string) {
	http.Redirect(w, r, "/apps?"+url.Values{action: {name}}.Encode(), http.StatusSeeOther)
}

// audit records who changed what, like the helper changes.
func (s *Server) audit(r *http.Request, op, target string, err error) {
	s.Log.Info("change", "op", op, "target", target, "user", session(r).User, "client", clientIP(r), "ok", err == nil)
}

func (s *Server) repos(ctx context.Context) ([]catalog.Repo, string, error) {
	doc, rv, err := s.Kube.ConfigMapKey(ctx, s.Cfg.CatalogNamespace, reposConfigMap, reposKey)
	if err != nil {
		return nil, "", err
	}
	repos, err := catalog.ParseRepos(doc)
	return repos, rv, err
}

func (s *Server) apps(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	data := map[string]any{}
	if !s.catalogOn() {
		data["Errors"] = []string{errCatalogOff.Error()}
		s.render(w, r, "apps", http.StatusOK, data)
		return
	}
	var errs []string
	repos, _, err := s.repos(ctx)
	if err != nil {
		errs = append(errs, "repositories: "+err.Error())
	}
	apps, err := s.Kube.CatalogApps(ctx, s.Cfg.CatalogNamespace, catalog.ManagedBy, catalog.RepoAnnotation)
	if err != nil {
		errs = append(errs, "applications: "+err.Error())
	}
	fromStore := map[string]string{}
	for i := range apps {
		apps[i].Chart = catalog.ChartOf(apps[i].RepoURL, apps[i].Chart)
		if c := apps[i].Annotations[store.AppAnnotation]; c != "" {
			fromStore[apps[i].Name] = c
		}
	}
	data["Icons"], data["StoreOn"] = s.storeIcons(r, fromStore), s.storeOn()
	for _, action := range []string{"deployed", "updated", "deleted", "unchanged", "refreshed", "added", "removed"} {
		if name := r.URL.Query().Get(action); name != "" {
			data["Done"], data["DoneName"] = action, name
		}
	}
	data["Repos"], data["Apps"], data["Errors"] = repos, apps, errs
	s.render(w, r, "apps", http.StatusOK, data)
}

func (s *Server) repoNewPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "app_repo_new", http.StatusOK, map[string]any{})
}

func (s *Server) repoAdd(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	in := catalog.Repo{Name: r.PostFormValue("name"), URL: r.PostFormValue("url")}
	fail := func(msg string) {
		s.render(w, r, "app_repo_new", http.StatusUnprocessableEntity, map[string]any{"Name": in.Name, "URL": in.URL, "Error": msg})
	}
	if !s.catalogOn() {
		fail(errCatalogOff.Error())
		return
	}
	repos, rv, err := s.repos(ctx)
	if err != nil {
		fail(err.Error())
		return
	}
	next, err := catalog.AddRepo(repos, in)
	if err == nil {
		err = s.Kube.SetConfigMapKey(ctx, s.Cfg.CatalogNamespace, reposConfigMap, reposKey, catalog.EncodeRepos(next), rv)
	}
	s.audit(r, "repo.add", in.Name, err)
	if err != nil {
		fail(friendly(err))
		return
	}
	appsDone(w, r, "added", catalog.Normalize(in).Name)
}

func (s *Server) repoRemove(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.PostFormValue("name")
	if !s.catalogOn() {
		http.Error(w, errCatalogOff.Error(), http.StatusServiceUnavailable)
		return
	}
	repos, rv, err := s.repos(ctx)
	if err == nil {
		var next []catalog.Repo
		if next, err = catalog.RemoveRepo(repos, name); err == nil {
			err = s.Kube.SetConfigMapKey(ctx, s.Cfg.CatalogNamespace, reposConfigMap, reposKey, catalog.EncodeRepos(next), rv)
		}
	}
	s.audit(r, "repo.remove", name, err)
	if err != nil {
		s.render(w, r, "apps", http.StatusUnprocessableEntity, map[string]any{"Errors": []string{friendly(err)}})
		return
	}
	appsDone(w, r, "removed", name)
}

// browse lists an HTTPS repository's charts, or asks for a chart name in an OCI registry.
func (s *Server) browse(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name, q := r.URL.Query().Get("repo"), strings.TrimSpace(r.URL.Query().Get("q"))
	data := map[string]any{"RepoName": name, "Q": q}
	if !s.catalogOn() {
		data["Errors"] = []string{errCatalogOff.Error()}
		s.render(w, r, "app_browse", http.StatusServiceUnavailable, data)
		return
	}
	repos, _, err := s.repos(ctx)
	if err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, "app_browse", http.StatusBadGateway, data)
		return
	}
	repo, ok := catalog.Find(repos, name)
	if !ok {
		data["Errors"] = []string{"no repository named " + name}
		s.render(w, r, "app_browse", http.StatusNotFound, data)
		return
	}
	data["Repo"] = repo
	if chart := strings.TrimSpace(r.URL.Query().Get("chart")); chart != "" {
		http.Redirect(w, r, "/apps/new?"+url.Values{"repo": {repo.Name}, "chart": {chart}}.Encode(), http.StatusSeeOther)
		return
	}
	if !repo.OCI() {
		charts, err := s.Catalog.Search(ctx, repo, q)
		if err != nil {
			data["Errors"] = []string{err.Error()}
		}
		data["Charts"] = charts
	}
	s.render(w, r, "app_browse", http.StatusOK, data)
}

// friendly turns API errors into sentences for the form.
func friendly(err error) string {
	switch {
	case source.IsConflict(err):
		return "Someone changed this at the same time, or it already exists. Reload and try again."
	case source.IsNotFound(err):
		return "It no longer exists."
	}
	return err.Error()
}
