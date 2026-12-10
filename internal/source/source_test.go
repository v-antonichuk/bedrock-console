package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixtureRunner replays output captured on bedrock-01 (process boundary only; parsing is real).
type fixtureRunner map[string]string

func (f fixtureRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	key := name + " " + strings.Join(args, " ")
	file, ok := f[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join("testdata", file))
}

var nodeRunner = fixtureRunner{
	"zpool list -Hp -o name,size,alloc,free,frag,cap,health": "zpool-list.txt",
	"zpool status -p": "zpool-status.txt",
	"zfs list -Hp -t filesystem,volume -o name,used,avail,refer,mountpoint,compression,compressratio,quota": "zfs-list.txt",
	"zfs list -H -t snapshot -o name": "zfs-snapshots.txt",
	"testparm -s --suppress-prompt":   "testparm.txt",
}

func TestPools(t *testing.T) {
	pools, err := ZFS{Run: nodeRunner}.Pools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 2 || pools[0].Name != "apps" || pools[1].Name != "data" {
		t.Fatalf("pools = %+v", pools)
	}
	apps, data := pools[0], pools[1]
	if apps.Health != "ONLINE" || apps.Size != 511101108224 || apps.Alloc != 2279313408 {
		t.Fatalf("apps = %+v", apps)
	}
	if apps.Scan != "" || !apps.LastScrub.IsZero() {
		t.Fatalf("apps was never scrubbed, got %q", apps.Scan)
	}
	want := time.Date(2026, 9, 28, 22, 6, 1, 0, time.Local)
	if !data.LastScrub.Equal(want) || data.ScrubErrors != "0" || data.ScrubRepair != "0B" {
		t.Fatalf("data scrub = %v %q %q", data.LastScrub, data.ScrubRepair, data.ScrubErrors)
	}
}

func TestDatasetsHidesDockerLayersAndCountsSnapshots(t *testing.T) {
	ds, err := ZFS{Run: nodeRunner}.Datasets(context.Background(), []string{"apps/engine/docker/"})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Dataset{}
	for _, d := range ds {
		byName[d.Name] = d
		if strings.HasPrefix(d.Name, "apps/engine/docker/") {
			t.Fatalf("docker layer %s not hidden", d.Name)
		}
	}
	if _, ok := byName["apps/engine/docker"]; !ok {
		t.Fatal("the docker parent dataset itself must stay visible")
	}
	p := byName["apps/engine/prometheus"]
	if p.Mountpoint != "/var/lib/prometheus" || p.Compression != "zstd" || p.Ratio != 1.82 || p.Depth != 2 {
		t.Fatalf("prometheus = %+v", p)
	}
	if byName["data/.system/cores"].Quota != 1073741824 {
		t.Fatal("quota not parsed")
	}
	if byName["apps/appdata"].Snapshots == 0 {
		t.Fatal("snapshots of apps/appdata not counted")
	}
}

func TestSMBShares(t *testing.T) {
	shares, err := Shares{Run: nodeRunner}.SMB(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(shares) != 2 {
		t.Fatalf("want media and backups, got %+v", shares)
	}
	media, backups := shares[0], shares[1]
	if media.Name != "media" || media.Path != "/mnt/data/media" || media.ReadOnly || media.ValidUsers != "@bedrock-nas" {
		t.Fatalf("media = %+v", media)
	}
	if !backups.ReadOnly {
		t.Fatal("backups has no 'read only' line, so it is read-only by Samba default")
	}
	if media.Options["force group"] != "bedrock-nas" {
		t.Fatalf("options = %v", media.Options)
	}
}

func TestNFSExports(t *testing.T) {
	ex, err := Shares{EtabPath: filepath.Join("testdata", "etab.txt")}.NFS()
	if err != nil {
		t.Fatal(err)
	}
	if len(ex) != 2 || ex[0].Path != "/mnt/data/backups" || !ex[0].ReadOnly || ex[1].ReadOnly {
		t.Fatalf("exports = %+v", ex)
	}
	if ex[0].Client != "192.0.2.0/24" {
		t.Fatalf("client = %q", ex[0].Client)
	}
	for _, o := range ex[1].Options {
		if o == "no_root_squash" {
			t.Fatal("unexpected no_root_squash")
		}
	}
}

func serveFile(t *testing.T, routes map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(r.URL.Path, "/api/v1/nodes") && auth != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		http.ServeFile(w, r, filepath.Join("testdata", file))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPrometheus(t *testing.T) {
	srv := serveFile(t, map[string]string{"/api/v1/query": "prom-query.json", "/api/v1/query_range": "prom-range.json"})
	p := Prometheus{BaseURL: srv.URL}
	samples, err := p.Query(context.Background(), "zfs_pool_health")
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) != 2 || samples[0].Labels["pool"] != "apps" || samples[0].Value != 0 {
		t.Fatalf("samples = %+v", samples)
	}
	series, err := p.Range(context.Background(), "cpu", time.Now().Add(-time.Hour), time.Now(), 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 || len(series[0].Points) != 9 || series[0].Points[0].V <= 0 || series[0].Points[0].V >= 1 {
		t.Fatalf("series = %+v", series)
	}
}

func TestKube(t *testing.T) {
	srv := serveFile(t, map[string]string{
		"/api/v1/nodes": "nodes.json", "/api/v1/pods": "pods.json",
		"/apis/argoproj.io/v1alpha1/namespaces/bedrock-system/applications": "apps.json",
	})
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	k := &Kube{API: srv.URL, TokenFile: token, Client: srv.Client()}
	nodes, err := k.Nodes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].Name != "bedrock-01" || !nodes[0].Ready || !strings.HasPrefix(nodes[0].Kubelet, "v1.37") {
		t.Fatalf("nodes = %+v", nodes)
	}
	pods, err := k.Pods(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pods) != 4 || pods[0].Name != "argocd-application-controller-0" || pods[0].Owner != "StatefulSet" || pods[0].Ready != pods[0].Containers {
		t.Fatalf("pods[0] = %+v", pods[0])
	}
	apps, err := k.Apps(context.Background(), "bedrock-system")
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 2 || apps[0].Sync != "Synced" || apps[0].Health != "Healthy" {
		t.Fatalf("apps = %+v", apps)
	}
	k.TokenFile = filepath.Join(t.TempDir(), "missing")
	if _, err := k.Nodes(context.Background()); err == nil {
		t.Fatal("missing token must fail loudly")
	}
}
