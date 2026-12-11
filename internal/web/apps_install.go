package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/v-antonichuk/bedrock-console/internal/catalog"
	"github.com/v-antonichuk/bedrock-console/internal/store"
)

var errNoMedia = errors.New("the NAS media share is not configured for apps (media_export)")

// storeApp loads a catalog app with its translation; blockers make it uninstallable.
func (s *Server) storeApp(ctx context.Context, name string) (store.App, store.Details, *store.Recipe, error) {
	app, err := s.Store.Find(ctx, name)
	if err != nil {
		return app, store.Details{}, nil, err
	}
	d, err := s.Store.Details(ctx, app)
	if err != nil {
		return app, d, nil, err
	}
	var recipe *store.Recipe
	if r, ok := s.Store.Recipe(app.Name); ok {
		recipe = &r
	}
	if len(d.Blockers) > 0 {
		return app, d, recipe, errors.New(app.Title + " cannot run in an app namespace: " + strings.Join(d.Blockers, "; "))
	}
	return app, d, recipe, nil
}

// installForm renders the install page (or, with configure, the configure page) for spec.
func (s *Server) installForm(w http.ResponseWriter, r *http.Request, status int, data map[string]any, spec store.Spec,
	recipe *store.Recipe) {
	data["Form"] = store.NewForm(spec, recipe)
	data["Recipe"] = recipe
	data["Cluster"] = s.storeCluster()
	data["MediaOn"] = s.Cfg.MediaExport != ""
	s.render(w, r, "store_install", status, data)
}

func (s *Server) installPage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.URL.Query().Get("name")
	data := map[string]any{"AppName": name}
	if !s.storeOn() {
		data["Errors"] = []string{errStoreOff.Error()}
		s.render(w, r, "store_install", http.StatusServiceUnavailable, data)
		return
	}
	app, d, recipe, err := s.storeApp(ctx, name)
	data["App"], data["Warnings"] = app, d.Warnings
	if err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, "store_install", http.StatusUnprocessableEntity, data)
		return
	}
	if catalog.ValidateName(app.Name) == nil {
		data["AppName"] = app.Name
	} else {
		data["AppName"] = ""
	}
	s.installForm(w, r, http.StatusOK, data, d.Spec, recipe)
}

// checkSpec adds the Node-dependent checks to the form's own validation.
func (s *Server) checkSpec(name string, spec store.Spec) error {
	if err := catalog.ValidateName(name); err != nil {
		return err
	}
	if spec.Media != "" && s.Cfg.MediaExport == "" {
		return errNoMedia
	}
	return nil
}

func (s *Server) install(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name, catalogName := strings.TrimSpace(r.PostFormValue("name")), r.PostFormValue("app")
	data := map[string]any{"AppName": name}
	if !s.storeOn() {
		data["Errors"] = []string{errStoreOff.Error()}
		s.render(w, r, "store_install", http.StatusServiceUnavailable, data)
		return
	}
	app, d, recipe, err := s.storeApp(ctx, catalogName)
	data["App"] = app
	if err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, "store_install", http.StatusUnprocessableEntity, data)
		return
	}
	// Command, capabilities and the catalog app come from the server-side translation, never the form.
	spec, err := store.ParseForm(r.PostForm, d.Spec, recipe)
	if err == nil {
		err = s.checkSpec(name, spec)
	}
	var in catalog.Install
	if err == nil {
		in, err = s.storeInstall(name, app.Name, spec)
	}
	if err == nil {
		err = s.Kube.CreateApplication(ctx, s.Cfg.CatalogNamespace, catalog.Application(s.Cfg.CatalogNamespace, in))
		s.audit(r, "app.install", name+" ("+app.Name+")", err)
	}
	if err != nil {
		data["Error"] = friendly(err)
		s.installForm(w, r, http.StatusUnprocessableEntity, data, spec, recipe)
		return
	}
	appsDone(w, r, "deployed", name)
}

// storeInstall renders the values and the annotations that let Configure reopen the form.
func (s *Server) storeInstall(name, catalogName string, spec store.Spec) (catalog.Install, error) {
	values, err := spec.Values(name, s.storeCluster())
	if err != nil {
		return catalog.Install{}, err
	}
	encoded, err := store.EncodeSpec(spec)
	if err != nil {
		return catalog.Install{}, err
	}
	return catalog.Install{Name: name, Chart: "app-template", Version: s.appTemplateVersion(), Values: values,
		Repo: storeRepo, Annotations: map[string]string{store.AppAnnotation: catalogName, store.SpecAnnotation: encoded}}, nil
}

// installed reads an installed store app's stored spec and recipe.
func (s *Server) installed(ctx context.Context, name string) (store.Spec, *store.Recipe, string, error) {
	app, err := s.Kube.CatalogApp(ctx, s.Cfg.CatalogNamespace, name, catalog.RepoAnnotation)
	if err != nil {
		return store.Spec{}, nil, "", errors.New(friendly(err))
	}
	spec, err := store.DecodeSpec(app.Annotations[store.SpecAnnotation])
	if err != nil {
		return spec, nil, app.ResourceVersion, err
	}
	var recipe *store.Recipe
	if r, ok := s.Store.Recipe(spec.App); ok {
		recipe = &r
	}
	return spec, recipe, app.ResourceVersion, nil
}

// configurePage reopens the install form; ?update=1 takes the image the catalog offers now.
func (s *Server) configurePage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.URL.Query().Get("name")
	data := map[string]any{"AppName": name, "Configure": true}
	if !s.storeOn() {
		data["Errors"] = []string{errStoreOff.Error()}
		s.render(w, r, "store_install", http.StatusServiceUnavailable, data)
		return
	}
	spec, recipe, rv, err := s.installed(ctx, name)
	if err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, "store_install", http.StatusUnprocessableEntity, data)
		return
	}
	data["RV"] = rv
	if app, err := s.Store.Find(ctx, spec.App); err == nil {
		data["App"] = app
		if d, err := s.Store.Details(ctx, app); err == nil && (d.Spec.Image != spec.Image || d.Spec.Tag != spec.Tag) {
			data["Update"] = d.Spec.Image + ":" + d.Spec.Tag
			if r.URL.Query().Get("update") == "1" {
				spec.Image, spec.Tag = d.Spec.Image, d.Spec.Tag
				data["Updating"] = true
			}
		}
	}
	s.installForm(w, r, http.StatusOK, data, spec, recipe)
}

func (s *Server) configure(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.PostFormValue("name")
	data := map[string]any{"AppName": name, "Configure": true, "RV": r.PostFormValue("rv")}
	if !s.storeOn() {
		data["Errors"] = []string{errStoreOff.Error()}
		s.render(w, r, "store_install", http.StatusServiceUnavailable, data)
		return
	}
	base, recipe, _, err := s.installed(ctx, name)
	if err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, "store_install", http.StatusUnprocessableEntity, data)
		return
	}
	spec, err := store.ParseForm(r.PostForm, base, recipe)
	if err == nil {
		err = s.checkSpec(name, spec)
	}
	var in catalog.Install
	if err == nil {
		in, err = s.storeInstall(name, base.App, spec)
	}
	if err == nil {
		patch := map[string]any{
			"metadata": map[string]any{"resourceVersion": r.PostFormValue("rv"),
				"annotations": map[string]any{store.SpecAnnotation: in.Annotations[store.SpecAnnotation]}},
			"spec": map[string]any{"source": map[string]any{"targetRevision": in.Version,
				"helm": map[string]any{"values": in.Values}}}}
		err = s.Kube.PatchApplication(ctx, s.Cfg.CatalogNamespace, name, patch)
		s.audit(r, "app.configure", name, err)
	}
	if err != nil {
		data["Error"] = friendly(err)
		s.installForm(w, r, http.StatusUnprocessableEntity, data, spec, recipe)
		return
	}
	appsDone(w, r, "updated", name)
}
