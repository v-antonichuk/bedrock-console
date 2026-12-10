package helper

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// readOnly operations are not logged as changes.
var readOnly = map[string]bool{"policy": true, "dataset.usage": true, "user.list": true}

// decode runs fn on strictly decoded arguments and marshals its result.
func decode[T any](raw json.RawMessage, fn func(T) (any, error)) (json.RawMessage, error) {
	var a T
	if err := strictDecode(raw, &a); err != nil {
		return nil, err
	}
	out, err := fn(a)
	if err != nil || out == nil {
		return nil, err
	}
	return json.Marshal(out)
}

func (s *Server) dispatch(ctx context.Context, req Request) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	d, u := s.Datasets, s.Users
	switch req.Op {
	case "policy":
		return json.Marshal(s.Policy.Public())
	case "dataset.create":
		return decode(req.Args, func(a CreateArgs) (any, error) { return d.Create(ctx, a) })
	case "dataset.update":
		return decode(req.Args, func(a UpdateArgs) (any, error) { return nil, d.Update(ctx, a) })
	case "dataset.usage":
		return decode(req.Args, func(name string) (any, error) { return d.Usage(ctx, name) })
	case "dataset.destroy":
		return decode(req.Args, func(a DestroyArgs) (any, error) { return nil, d.Destroy(ctx, a) })
	}
	if u == nil {
		return nil, fmt.Errorf("unknown operation %q", req.Op)
	}
	switch req.Op {
	case "user.list":
		users, err := u.List(ctx)
		if err != nil {
			return nil, err
		}
		return json.Marshal(users)
	case "user.create":
		return decode(req.Args, func(a UserArgs) (any, error) { return u.Create(ctx, a) })
	case "user.password":
		return decode(req.Args, func(a PasswordArgs) (any, error) { return nil, u.SetPassword(ctx, a) })
	case "user.enable":
		return decode(req.Args, func(a EnableArgs) (any, error) { return nil, u.SetEnabled(ctx, a) })
	case "user.delete":
		return decode(req.Args, func(name string) (any, error) { return nil, u.Delete(ctx, name) })
	}
	return nil, fmt.Errorf("unknown operation %q", req.Op)
}

// redact returns the arguments for the log with every password field replaced.
func redact(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return string(raw)
	}
	for k := range m {
		if strings.Contains(strings.ToLower(k), "password") {
			m[k] = "[redacted]"
		}
	}
	out, _ := json.Marshal(m)
	return string(out)
}
