package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	helmChartLayer = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
	manifestAccept = "application/vnd.oci.image.manifest.v1+json"
)

// ociRef splits oci://host/path and a chart name into the registry host and repository path.
func ociRef(repo Repo, chart string) (host, path string, err error) {
	u, err := url.Parse(repo.URL)
	if err != nil || u.Scheme != "oci" {
		return "", "", fmt.Errorf("%s is not an oci:// URL", repo.URL)
	}
	return u.Host, strings.Trim(u.Path, "/") + "/" + chart, nil
}

// ChartURL is the Argo CD repoURL of a chart in an OCI repository (native OCI source).
func ChartURL(repo Repo, chart string) string { return repo.URL + "/" + chart }

var challengeParam = regexp.MustCompile(`(\w+)="([^"]*)"`)

// registryGet does a pull with the anonymous token flow: a 401 names the token service and scope.
func (f *Fetcher) registryGet(ctx context.Context, rawURL string, limit int64, hdr map[string]string, token *string) ([]byte, map[string][]string, error) {
	with := func() map[string]string {
		h := map[string]string{}
		for k, v := range hdr {
			h[k] = v
		}
		if *token != "" {
			h["Authorization"] = "Bearer " + *token
		}
		return h
	}
	body, header, err := f.get(ctx, rawURL, limit, with())
	var st *errStatus
	if !errors.As(err, &st) || st.code != 401 || *token != "" {
		return body, header, err
	}
	challenge := st.header.Get("Www-Authenticate")
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return nil, nil, fmt.Errorf("%s needs credentials; only public registries are supported", rawURL)
	}
	params := map[string]string{}
	for _, m := range challengeParam.FindAllStringSubmatch(challenge, -1) {
		params[strings.ToLower(m[1])] = m[2]
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Scheme != "https" {
		return nil, nil, fmt.Errorf("%s: unusable token realm %q", rawURL, params["realm"])
	}
	q := realm.Query()
	for _, k := range []string{"service", "scope"} {
		if params[k] != "" {
			q.Set(k, params[k])
		}
	}
	realm.RawQuery = q.Encode()
	raw, _, err := f.get(ctx, realm.String(), 64<<10, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("registry token: %w", err)
	}
	var tok struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, nil, fmt.Errorf("registry token: %w", err)
	}
	*token = tok.Token
	if *token == "" {
		*token = tok.AccessToken
	}
	if *token == "" {
		return nil, nil, errors.New("registry token: empty")
	}
	return f.get(ctx, rawURL, limit, with())
}

var nextLink = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="?next"?`)

func (f *Fetcher) ociTags(ctx context.Context, repo Repo, chart string) ([]string, error) {
	host, path, err := ociRef(repo, chart)
	if err != nil {
		return nil, err
	}
	base := &url.URL{Scheme: "https", Host: host}
	next := "/v2/" + path + "/tags/list?n=1000"
	var token string
	var tags []string
	for n := 0; next != "" && n < maxTagPages; n++ {
		ref, err := url.Parse(next)
		if err != nil {
			return nil, err
		}
		page := base.ResolveReference(ref)
		if page.Host != host {
			return nil, fmt.Errorf("tags of %s: the registry linked to another host (%s)", chart, page.Host)
		}
		body, header, err := f.registryGet(ctx, page.String(), maxManifest, nil, &token)
		if err != nil {
			var st *errStatus
			if errors.As(err, &st) && st.code == 404 {
				return nil, fmt.Errorf("%s has no chart named %s", repo.Name, chart)
			}
			return nil, err
		}
		var list struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, fmt.Errorf("tags of %s: %w", chart, err)
		}
		tags = append(tags, list.Tags...)
		next = ""
		for _, l := range header["Link"] {
			if m := nextLink.FindStringSubmatch(l); m != nil {
				next = m[1]
			}
		}
	}
	return tags, nil
}

func (f *Fetcher) ociChart(ctx context.Context, repo Repo, chart, version string) ([]byte, error) {
	host, path, err := ociRef(repo, chart)
	if err != nil {
		return nil, err
	}
	var token string
	base := "https://" + host + "/v2/" + path
	raw, _, err := f.registryGet(ctx, base+"/manifests/"+url.PathEscape(version), maxManifest,
		map[string]string{"Accept": manifestAccept}, &token)
	if err != nil {
		return nil, err
	}
	var m struct {
		Layers []struct {
			MediaType string `json:"mediaType"`
			Digest    string `json:"digest"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest of %s %s: %w", chart, version, err)
	}
	for _, l := range m.Layers {
		if l.MediaType == helmChartLayer && strings.HasPrefix(l.Digest, "sha256:") {
			body, _, err := f.registryGet(ctx, base+"/blobs/"+l.Digest, maxChart, nil, &token)
			return body, err
		}
	}
	return nil, fmt.Errorf("%s %s is not a Helm chart", chart, version)
}
