package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/v-antonichuk/bedrock-console/internal/helper"
)

func usersDone(w http.ResponseWriter, r *http.Request, action, name string) {
	http.Redirect(w, r, "/users?"+url.Values{action: {name}}.Encode(), http.StatusSeeOther)
}

func (s *Server) users(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	data := map[string]any{}
	pol, off := s.policy(ctx)
	switch {
	case pol == nil:
		data["Errors"] = []string{off}
	case pol.UserGroup == "":
		data["Errors"] = []string{"NAS users are not enabled in the helper policy."}
	default:
		var list []helper.NASUser
		if err := s.Helper.Call(ctx, "user.list", nil, &list); err != nil {
			data["Errors"] = []string{"users: " + err.Error()}
		}
		data["Users"], data["Policy"] = list, pol
	}
	for _, action := range []string{"created", "password", "enabled", "disabled", "deleted"} {
		if name := r.URL.Query().Get(action); name != "" {
			data["Done"], data["DoneName"] = action, name
		}
	}
	s.render(w, r, "users", http.StatusOK, data)
}

func (s *Server) userNewPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "user_new", http.StatusOK, map[string]any{})
}

func (s *Server) userCreate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	a := helper.UserArgs{Name: strings.TrimSpace(r.PostFormValue("name")),
		FullName: strings.TrimSpace(r.PostFormValue("full_name")), Password: r.PostFormValue("password")}
	form := map[string]any{"Name": a.Name, "FullName": a.FullName, "UID": r.PostFormValue("uid")}
	if v := strings.TrimSpace(r.PostFormValue("uid")); v != "" {
		uid, err := strconv.Atoi(v)
		if err != nil {
			form["Error"] = "The uid must be a number."
			s.render(w, r, "user_new", http.StatusUnprocessableEntity, form)
			return
		}
		a.UID = uid
	}
	if a.Password != r.PostFormValue("confirm") {
		form["Error"] = "The two passwords differ."
		s.render(w, r, "user_new", http.StatusUnprocessableEntity, form)
		return
	}
	if err := s.call(ctx, r, "user.create", a, nil); err != nil {
		form["Error"] = err.Error()
		s.render(w, r, "user_new", http.StatusUnprocessableEntity, form)
		return
	}
	usersDone(w, r, "created", a.Name)
}

func (s *Server) userPasswordPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "user_password", http.StatusOK, map[string]any{"Name": r.URL.Query().Get("name")})
}

func (s *Server) userPassword(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	a := helper.PasswordArgs{Name: r.PostFormValue("name"), Password: r.PostFormValue("password")}
	form := map[string]any{"Name": a.Name}
	if a.Password != r.PostFormValue("confirm") {
		form["Error"] = "The two passwords differ."
		s.render(w, r, "user_password", http.StatusUnprocessableEntity, form)
		return
	}
	if err := s.call(ctx, r, "user.password", a, nil); err != nil {
		form["Error"] = err.Error()
		s.render(w, r, "user_password", http.StatusUnprocessableEntity, form)
		return
	}
	usersDone(w, r, "password", a.Name)
}

func (s *Server) userEnable(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	a := helper.EnableArgs{Name: r.PostFormValue("name"), Enabled: r.PostFormValue("enabled") == "true"}
	if err := s.call(ctx, r, "user.enable", a, nil); err != nil {
		s.render(w, r, "users", http.StatusUnprocessableEntity, map[string]any{"Errors": []string{err.Error()}})
		return
	}
	action := "disabled"
	if a.Enabled {
		action = "enabled"
	}
	usersDone(w, r, action, a.Name)
}

func (s *Server) userDeletePage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "user_delete", http.StatusOK, map[string]any{"Name": r.URL.Query().Get("name")})
}

func (s *Server) userDelete(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	name := r.PostFormValue("name")
	form := map[string]any{"Name": name}
	if r.PostFormValue("confirm") != name {
		form["Error"] = "Type the user name exactly to confirm."
		s.render(w, r, "user_delete", http.StatusUnprocessableEntity, form)
		return
	}
	if err := s.call(ctx, r, "user.delete", name, nil); err != nil {
		form["Error"] = err.Error()
		s.render(w, r, "user_delete", http.StatusUnprocessableEntity, form)
		return
	}
	usersDone(w, r, "deleted", name)
}
