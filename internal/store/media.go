package store

import (
	"bytes"
	"context"
	"errors"
	"net/http"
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

// SVG can carry script, so it is accepted only from TrueNAS's own media host; hosts anyone can publish to
// serve raster images only.
const (
	imageExt  = `\.(?i:png|jpe?g|webp|gif|svg)$`
	rasterExt = `\.(?i:png|jpe?g|webp|gif)$`
)

// mediaHosts are the hosts catalog images may come from, each with the paths it may serve. Unraid icons
// mostly live in their authors' GitHub repositories.
var mediaHosts = map[string]*regexp.Regexp{
	MediaHost:                           regexp.MustCompile(`^/apps/[A-Za-z0-9._/-]+` + imageExt),
	"raw.githubusercontent.com":         regexp.MustCompile(`^/[A-Za-z0-9._-]+/[A-Za-z0-9._-]+/[A-Za-z0-9._/%+~-]+` + rasterExt),
	"user-images.githubusercontent.com": regexp.MustCompile(`^/[0-9]+/[A-Za-z0-9._%-]+` + rasterExt),
	"i.imgur.com":                       regexp.MustCompile(`^/[A-Za-z0-9]+\.(?i:png|jpe?g|gif|webp)$`),
	"cdn.jsdelivr.net":                  regexp.MustCompile(`^/gh/[A-Za-z0-9._@/%+~-]+` + rasterExt),
}

var githubFile = regexp.MustCompile(`^/([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)/(?:raw|blob)/(.+)$`)

var mediaTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".webp": "image/webp", ".gif": "image/gif", ".svg": "image/svg+xml"}

// mediaURL returns raw when it is an image on an allowed host and path, else "". A github.com file page
// becomes its raw.githubusercontent.com address.
func mediaURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Port() != "" {
		return ""
	}
	if u.Host == "github.com" {
		m := githubFile.FindStringSubmatch(u.EscapedPath())
		if m == nil || (u.RawQuery != "" && u.RawQuery != "raw=true") {
			return ""
		}
		u = &url.URL{Scheme: "https", Host: "raw.githubusercontent.com"}
		if u, err = url.Parse(u.String() + "/" + m[1] + "/" + m[2] + "/" + m[3]); err != nil {
			return ""
		}
	}
	allowed, ok := mediaHosts[u.Host]
	p := u.EscapedPath()
	if !ok || u.RawQuery != "" || strings.Contains(p, "..") || strings.Contains(p, "//") || !allowed.MatchString(p) {
		return ""
	}
	return u.String()
}

// looksLike checks that a fetched file is the image its extension claims (an SVG must be an SVG document).
func looksLike(body []byte, contentType string) bool {
	if contentType == "image/svg+xml" {
		head := bytes.ToLower(body[:min(len(body), 4096)])
		return bytes.Contains(head, []byte("<svg"))
	}
	return http.DetectContentType(body) == contentType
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

// Media returns an icon or screenshot from an allowed catalog media host.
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
	if !looksLike(body, MediaType(u)) {
		return nil, "", errors.New("the file is not the image it claims to be")
	}
	s.media.put(u, body, s.now())
	return body, MediaType(u), nil
}
