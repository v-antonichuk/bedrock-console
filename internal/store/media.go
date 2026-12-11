package store

import (
	"context"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Icons and screenshots are fetched by the Console and served from its own origin: the page CSP stays
// img-src 'self' and browsers never contact the catalog's media host.
const (
	maxMedia      = 5 << 20
	maxMediaCache = 64 << 20
	mediaTTL      = 24 * time.Hour
)

var mediaPath = regexp.MustCompile(`^/apps/[A-Za-z0-9._/-]+\.(png|jpe?g|webp|gif|svg)$`)

var mediaTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".webp": "image/webp", ".gif": "image/gif", ".svg": "image/svg+xml"}

// mediaURL returns raw when it is an image on the catalog's media host, else "".
func mediaURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != MediaHost || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.Contains(u.Path, "..") || !mediaPath.MatchString(u.Path) {
		return ""
	}
	return u.String()
}

// MediaType is the content type served for an allowed media URL (from its extension, not the upstream).
func MediaType(raw string) string {
	return mediaTypes[strings.ToLower(path.Ext(raw))]
}

type mediaEntry struct {
	body []byte
	at   time.Time
}

type mediaCache struct {
	mu    sync.Mutex
	items map[string]mediaEntry
	size  int
}

func newMediaCache() *mediaCache { return &mediaCache{items: map[string]mediaEntry{}} }

// put stores body, evicting the oldest entries to stay under the cache size.
func (c *mediaCache) put(key string, body []byte, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.items[key]; ok {
		c.size -= len(old.body)
	}
	for c.size+len(body) > maxMediaCache && len(c.items) > 0 {
		var oldest string
		for k, e := range c.items {
			if oldest == "" || e.at.Before(c.items[oldest].at) {
				oldest = k
			}
		}
		c.size -= len(c.items[oldest].body)
		delete(c.items, oldest)
	}
	c.items[key] = mediaEntry{body: body, at: now}
	c.size += len(body)
}

func (c *mediaCache) get(key string, now time.Time) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok || now.Sub(e.at) > mediaTTL {
		return nil, false
	}
	return e.body, true
}

// Media returns an icon or screenshot from the catalog's media host.
func (s *Store) Media(ctx context.Context, raw string) ([]byte, string, error) {
	u := mediaURL(raw)
	if u == "" {
		return nil, "", errors.New("not a catalog image")
	}
	if body, ok := s.media.get(u, s.now()); ok {
		return body, MediaType(u), nil
	}
	body, err := s.get(ctx, u, maxMedia)
	if err != nil {
		return nil, "", err
	}
	s.media.put(u, body, s.now())
	return body, MediaType(u), nil
}
