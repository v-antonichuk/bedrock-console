package web

import (
	"net/http"

	"github.com/v-antonichuk/bedrock-console/internal/catalog"
	"github.com/v-antonichuk/bedrock-console/internal/source"
)

// appPage shows one app's sync and health, Argo CD's messages and the objects it manages.
func (s *Server) appPage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.URL.Query().Get("name")
	data := map[string]any{"Name": name}
	if !s.catalogOn() {
		data["Errors"] = []string{errCatalogOff.Error()}
		s.render(w, r, "app", http.StatusServiceUnavailable, data)
		return
	}
	app, err := s.Kube.CatalogApp(ctx, s.Cfg.CatalogNamespace, name, catalog.RepoAnnotation)
	if err != nil {
		data["Errors"] = []string{friendly(err)}
		s.render(w, r, "app", http.StatusNotFound, data)
		return
	}
	app.Chart = catalog.ChartOf(app.RepoURL, app.Chart)
	data["App"] = app
	s.render(w, r, "app", http.StatusOK, data)
}

// volumes are the claims Argo CD deletes with the app; on bedrock-zfs that destroys the dataset.
func volumes(app source.CatalogApp) []source.AppResource {
	var out []source.AppResource
	for _, res := range app.Resources {
		if res.Kind == "PersistentVolumeClaim" {
			out = append(out, res)
		}
	}
	return out
}

func (s *Server) appDeletePage(w http.ResponseWriter, r *http.Request) {
	s.appDeleteForm(w, r, http.StatusOK, r.URL.Query().Get("name"), "")
}

func (s *Server) appDeleteForm(w http.ResponseWriter, r *http.Request, status int, name, formErr string) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	data := map[string]any{"Name": name, "Error": formErr}
	if !s.catalogOn() {
		data["Errors"] = []string{errCatalogOff.Error()}
		s.render(w, r, "app_delete", http.StatusServiceUnavailable, data)
		return
	}
	app, err := s.Kube.CatalogApp(ctx, s.Cfg.CatalogNamespace, name, catalog.RepoAnnotation)
	if err != nil {
		data["Errors"] = []string{friendly(err)}
		s.render(w, r, "app_delete", http.StatusNotFound, data)
		return
	}
	data["App"], data["Volumes"] = app, volumes(app)
	s.render(w, r, "app_delete", status, data)
}

func (s *Server) appDelete(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.PostFormValue("name")
	if r.PostFormValue("confirm") != name {
		s.appDeleteForm(w, r, http.StatusUnprocessableEntity, name, "Type the app name exactly to confirm.")
		return
	}
	err := errCatalogOff
	if s.catalogOn() {
		err = s.Kube.DeleteApplication(ctx, s.Cfg.CatalogNamespace, name)
	}
	s.audit(r, "app.delete", name, err)
	if err != nil {
		s.appDeleteForm(w, r, http.StatusUnprocessableEntity, name, friendly(err))
		return
	}
	appsDone(w, r, "deleted", name)
}
