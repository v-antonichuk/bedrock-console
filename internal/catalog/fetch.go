package catalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

// Size limits for what a public source may send.
const (
	maxIndex    = 64 << 20
	maxManifest = 1 << 20
	maxChart    = 20 << 20
	maxValues   = 2 << 20
	maxTagPages = 20
	indexTTL    = 30 * time.Minute
)

// Fetcher reads chart sources over HTTPS and caches repository indexes.
type Fetcher struct {
	Client *http.Client

	mu      sync.Mutex
	indexes map[string]cachedIndex
}

type cachedIndex struct {
	at time.Time
	ix *helmIndex
}

// NewFetcher builds a client that speaks HTTPS only and connects to public addresses only, so an index,
// redirect or token realm cannot point the Console at the Node, the cluster networks or the LAN.
func NewFetcher() *Fetcher {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: refuseLocal}
	tr := &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, MaxIdleConns: 10, IdleConnTimeout: time.Minute, ForceAttemptHTTP2: true}
	return &Fetcher{Client: &http.Client{Transport: tr, Timeout: 2 * time.Minute, CheckRedirect: httpsOnly}}
}

// Shared address space (RFC 6598) is not marked private by the standard library.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// refuseLocal runs after DNS resolution, so a name that resolves to a private address is refused too.
func refuseLocal(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("refusing to connect to %s", host)
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip) {
		return fmt.Errorf("refusing to connect to %s: public sources only", host)
	}
	return nil
}

func httpsOnly(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing a redirect to %s", req.URL.Scheme)
	}
	return nil
}

// errStatus is a non-2xx answer; the registry token flow looks at 401.
type errStatus struct {
	code   int
	url    string
	header http.Header
}

func (e *errStatus) Error() string { return fmt.Sprintf("GET %s: HTTP %d", e.url, e.code) }

// get fetches url with optional headers and reads at most limit bytes.
func (f *Fetcher) get(ctx context.Context, url string, limit int64, hdr map[string]string) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	if req.URL.Scheme != "https" {
		return nil, nil, fmt.Errorf("refusing %s: only https is fetched", url)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", "bedrock-console")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, nil, &errStatus{code: resp.StatusCode, url: url, header: resp.Header}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(body)) > limit {
		return nil, nil, fmt.Errorf("%s is larger than %d MiB", url, limit>>20)
	}
	return body, resp.Header, nil
}

// Get fetches a public HTTPS URL, reading at most limit bytes (the app store's source of catalog files).
func (f *Fetcher) Get(ctx context.Context, url string, limit int64) ([]byte, error) {
	body, _, err := f.get(ctx, url, limit, nil)
	return body, err
}

// Versions lists a chart's versions, newest first.
func (f *Fetcher) Versions(ctx context.Context, repo Repo, chart string) ([]string, error) {
	if err := validChart(chart); err != nil {
		return nil, err
	}
	if repo.OCI() {
		tags, err := f.ociTags(ctx, repo, chart)
		if err != nil {
			return nil, err
		}
		return SortVersions(tags), nil
	}
	ix, err := f.index(ctx, repo)
	if err != nil {
		return nil, err
	}
	var tags []string
	for _, e := range ix.Entries[chart] {
		tags = append(tags, e.Version)
	}
	if len(tags) == 0 {
		return nil, fmt.Errorf("%s has no chart named %s", repo.Name, chart)
	}
	return SortVersions(tags), nil
}

// Values returns the chart's default values.yaml for a version.
func (f *Fetcher) Values(ctx context.Context, repo Repo, chart, version string) (string, error) {
	if err := validChart(chart); err != nil {
		return "", err
	}
	if _, ok := parseSemver(version); !ok {
		return "", fmt.Errorf("%q is not a chart version", version)
	}
	var archive []byte
	var err error
	if repo.OCI() {
		archive, err = f.ociChart(ctx, repo, chart, version)
	} else {
		archive, err = f.indexChart(ctx, repo, chart, version)
	}
	if err != nil {
		return "", err
	}
	return valuesFromArchive(archive)
}
