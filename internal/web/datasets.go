package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/v-antonichuk/bedrock-console/internal/helper"
)

// Helper is the privileged side as the web sees it (helper.Client in production).
type Helper interface {
	Policy(ctx context.Context) (helper.Public, error)
	Call(ctx context.Context, op string, args, out any) error
}

var (
	compressionChoices = []string{"inherit", "off", "lz4", "zstd", "gzip", "zle"}
	recordsizeChoices  = []string{"inherit", "4K", "8K", "16K", "32K", "64K", "128K", "256K", "512K", "1M"}
	atimeChoices       = []string{"inherit", "on", "off"}
)

func withTimeout(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 90*time.Second)
}

// policy returns the helper policy, or the reason changes are unavailable.
func (s *Server) policy(ctx context.Context) (*helper.Public, string) {
	if s.Helper == nil {
		return nil, "Changes are off: helper_socket is not configured."
	}
	p, err := s.Helper.Policy(ctx)
	if err != nil {
		return nil, "Changes are unavailable: " + err.Error()
	}
	return &p, ""
}

func done(w http.ResponseWriter, r *http.Request, action, name string) {
	http.Redirect(w, r, "/storage?"+url.Values{action: {name}}.Encode(), http.StatusSeeOther)
}

func (s *Server) datasetNewPage(w http.ResponseWriter, r *http.Request) {
	s.datasetNewForm(w, r, http.StatusOK, map[string]any{"Parent": r.URL.Query().Get("parent"),
		"Preset": "", "Compression": "inherit", "Recordsize": "inherit", "Atime": "inherit"})
}

func (s *Server) datasetNewForm(w http.ResponseWriter, r *http.Request, status int, data map[string]any) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	pol, off := s.policy(ctx)
	if pol == nil {
		data["Errors"] = []string{off}
		s.render(w, r, "dataset_new", http.StatusServiceUnavailable, data)
		return
	}
	ds, err := s.ZFS.Datasets(ctx, s.Cfg.HiddenPrefix)
	if err != nil {
		data["Errors"] = []string{"datasets: " + err.Error()}
	}
	var parents []string
	for _, d := range ds {
		if pol.CanCreateUnder(d.Name) {
			parents = append(parents, d.Name)
		}
	}
	data["Parents"], data["Presets"] = parents, pol.Presets
	data["Compressions"], data["Recordsizes"], data["Atimes"] = compressionChoices, recordsizeChoices, atimeChoices
	s.render(w, r, "dataset_new", status, data)
}

func (s *Server) datasetCreate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	a := helper.CreateArgs{Parent: r.PostFormValue("parent"), Name: strings.TrimSpace(r.PostFormValue("name")),
		Preset: r.PostFormValue("preset"), Props: helper.Props{Compression: r.PostFormValue("compression"),
			Quota: quota(r.PostFormValue("quota")), Recordsize: r.PostFormValue("recordsize"), Atime: r.PostFormValue("atime")}}
	var name string
	if err := s.call(ctx, r, "dataset.create", a, &name); err != nil {
		s.datasetNewForm(w, r, http.StatusUnprocessableEntity, map[string]any{"Error": err.Error(),
			"Parent": a.Parent, "Name": a.Name, "Preset": a.Preset, "Compression": a.Compression,
			"Quota": r.PostFormValue("quota"), "Recordsize": a.Recordsize, "Atime": a.Atime})
		return
	}
	done(w, r, "created", name)
}

// quota maps an empty field to "none" (no limit).
func quota(v string) string {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v == "" || v == "NONE" {
		return "none"
	}
	return v
}

func (s *Server) datasetEditPage(w http.ResponseWriter, r *http.Request) {
	s.datasetEditForm(w, r, http.StatusOK, r.URL.Query().Get("name"), "")
}

func (s *Server) datasetEditForm(w http.ResponseWriter, r *http.Request, status int, name, formErr string) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	data := map[string]any{"Name": name, "Error": formErr, "Compressions": compressionChoices,
		"Recordsizes": recordsizeChoices, "Atimes": atimeChoices}
	pol, off := s.policy(ctx)
	switch {
	case pol == nil:
		data["Errors"] = []string{off}
		s.render(w, r, "dataset_edit", http.StatusServiceUnavailable, data)
		return
	case !pol.CanModify(name):
		data["Errors"] = []string{name + " cannot be changed here (pool root, Ansible-managed or reserved)."}
		s.render(w, r, "dataset_edit", http.StatusForbidden, data)
		return
	}
	props, err := s.ZFS.Props(ctx, name)
	if err != nil {
		data["Errors"] = []string{"properties: " + err.Error()}
		s.render(w, r, "dataset_edit", http.StatusNotFound, data)
		return
	}
	data["Props"] = props
	s.render(w, r, "dataset_edit", status, data)
}

func (s *Server) datasetUpdate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.PostFormValue("name")
	cur, err := s.ZFS.Props(ctx, name)
	if err != nil {
		s.datasetEditForm(w, r, http.StatusNotFound, name, err.Error())
		return
	}
	// Send only what changed, so an untouched inherited value stays inherited.
	changed := func(prop, v string) string {
		c := cur[prop]
		switch {
		case v == "inherit" && !c.Local, c.Local && v == c.Value, prop == "quota" && v == c.Value:
			return ""
		}
		return v
	}
	a := helper.UpdateArgs{Name: name, Props: helper.Props{Compression: changed("compression", r.PostFormValue("compression")),
		Quota: changed("quota", quota(r.PostFormValue("quota"))), Recordsize: changed("recordsize", r.PostFormValue("recordsize")),
		Atime: changed("atime", r.PostFormValue("atime"))}}
	if a.Props == (helper.Props{}) {
		done(w, r, "unchanged", name)
		return
	}
	if err := s.call(ctx, r, "dataset.update", a, nil); err != nil {
		s.datasetEditForm(w, r, http.StatusUnprocessableEntity, name, err.Error())
		return
	}
	done(w, r, "updated", name)
}

func (s *Server) datasetDeletePage(w http.ResponseWriter, r *http.Request) {
	s.datasetDeleteForm(w, r, http.StatusOK, r.URL.Query().Get("name"), "")
}

func (s *Server) datasetDeleteForm(w http.ResponseWriter, r *http.Request, status int, name, formErr string) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	data := map[string]any{"Name": name, "Error": formErr}
	if s.Helper == nil {
		data["Errors"] = []string{"Changes are off: helper_socket is not configured."}
		s.render(w, r, "dataset_delete", http.StatusServiceUnavailable, data)
		return
	}
	var u helper.Usage
	if err := s.Helper.Call(ctx, "dataset.usage", name, &u); err != nil {
		data["Errors"] = []string{err.Error()}
		s.render(w, r, "dataset_delete", http.StatusUnprocessableEntity, data)
		return
	}
	data["Usage"] = u
	s.render(w, r, "dataset_delete", status, data)
}

func (s *Server) datasetDestroy(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.PostFormValue("name")
	if r.PostFormValue("confirm") != name {
		s.datasetDeleteForm(w, r, http.StatusUnprocessableEntity, name, "Type the dataset name exactly to confirm.")
		return
	}
	snaps, _ := strconv.Atoi(r.PostFormValue("snapshots"))
	if err := s.call(ctx, r, "dataset.destroy", helper.DestroyArgs{Name: name, Snapshots: snaps}, nil); err != nil {
		s.datasetDeleteForm(w, r, http.StatusUnprocessableEntity, name, err.Error())
		return
	}
	done(w, r, "deleted", name)
}

// call runs a change through the helper and records who asked for it.
func (s *Server) call(ctx context.Context, r *http.Request, op string, args, out any) error {
	if s.Helper == nil {
		return errHelperOff
	}
	err := s.Helper.Call(ctx, op, args, out)
	s.Log.Info("change", "op", op, "user", session(r).User, "client", clientIP(r), "ok", err == nil)
	return err
}
