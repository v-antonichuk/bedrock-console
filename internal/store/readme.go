package store

import (
	"html"
	"regexp"
	"strings"
)

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	blockEnd    = regexp.MustCompile(`(?i)<br\s*/?>|</(p|h[1-6]|li|div|ul|ol|pre|blockquote)\s*>`)
	anyTag      = regexp.MustCompile(`(?s)<[^>]*>`)
	spaces      = regexp.MustCompile(`[ \t\r\f\v]+`)
)

// readmeText turns the catalog's readme HTML into plain paragraphs. Pages print them as escaped text, so
// no markup from the catalog ever reaches the browser.
func readmeText(src string) []string {
	s := htmlComment.ReplaceAllString(src, "")
	s = blockEnd.ReplaceAllString(s, "\n")
	s = html.UnescapeString(anyTag.ReplaceAllString(s, " "))
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(spaces.ReplaceAllString(line, " "))
		if line != "" && len(out) < 40 {
			out = append(out, line)
		}
	}
	return out
}
