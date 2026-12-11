package store

import (
	"context"
	"fmt"
)

const maxAppFile = 1 << 20

type cachedDetails struct {
	d  Details
	at int64
}

// appFile is the raw URL of one of an app's files in the catalog repository. Train and name come from
// the parsed catalog (fixed list, safe-name pattern), so they cannot leave the ix-dev tree.
func appFile(a App, file string) string {
	return RawBase + a.Train + "/" + a.Name + "/" + file
}

// Details translates an app for the install form, with its recipe applied when Bedrock has one.
func (s *Store) Details(ctx context.Context, a App) (Details, error) {
	now := s.now().Unix()
	s.mu.Lock()
	c, ok := s.details[a.Name]
	s.mu.Unlock()
	if ok && now-c.at < int64(cacheTTL.Seconds()) {
		return c.d, nil
	}
	var files [3][]byte
	for i, f := range []string{"ix_values.yaml", "questions.yaml", "templates/docker-compose.yaml"} {
		b, err := s.get(ctx, appFile(a, f), maxAppFile)
		if err != nil {
			return Details{}, fmt.Errorf("cannot read %s of %s: %w", f, a.Name, err)
		}
		files[i] = b
	}
	d, err := translate(a, files[0], files[1], files[2])
	if err != nil {
		return Details{}, err
	}
	if r, ok := s.recipes[a.Name]; ok {
		d.finish(&r)
	} else {
		d.finish(nil)
	}
	s.mu.Lock()
	s.details[a.Name] = cachedDetails{d: d, at: now}
	s.mu.Unlock()
	return d, nil
}

// Recipe returns Bedrock's recipe for an app.
func (s *Store) Recipe(name string) (Recipe, bool) {
	r, ok := s.recipes[name]
	return r, ok
}
