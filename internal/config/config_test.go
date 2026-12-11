package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const valid = `{
 "listen": "192.0.2.10:8443", "tls_cert": "/etc/bedrock-console/tls.crt", "tls_key": "/etc/bedrock-console/tls.key",
 "node_name": "bedrock-01", "admin_user": "admin", "admin_hash_file": "/etc/bedrock-console/admin.hash",
 "prometheus_url": "http://127.0.0.1:9090", "kube_api": "https://192.0.2.10:6443",
 "kube_token_file": "/etc/bedrock-console/k8s-token", "kube_ca_file": "/etc/bedrock-console/k8s-ca.crt",
 "hidden_dataset_prefixes": ["apps/engine/docker/"], "links": {"Argo CD": "https://argocd.bedrock.example.com"}
}`

func load(t *testing.T, body string) (*Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(p)
}

func TestLoadValid(t *testing.T) {
	c, err := load(t, valid)
	if err != nil {
		t.Fatal(err)
	}
	if !c.KubeEnabled() || c.HiddenPrefix[0] != "apps/engine/docker/" || c.Links["Argo CD"] == "" {
		t.Fatalf("config = %+v", c)
	}
}

func TestLoadRejects(t *testing.T) {
	cases := map[string]string{
		"unknown field":   strings.Replace(valid, `"listen"`, `"listn"`, 1),
		"missing listen":  strings.Replace(valid, `"listen": "192.0.2.10:8443",`, ``, 1),
		"kube token only": strings.Replace(valid, `"kube_api": "https://192.0.2.10:6443",`, ``, 1),
		"catalog without cluster": strings.Replace(strings.Replace(valid, `"kube_api": "https://192.0.2.10:6443",`, `"catalog_namespace": "bedrock-catalog",`, 1),
			`"kube_token_file": "/etc/bedrock-console/k8s-token",`, ``, 1),
	}
	for name, body := range cases {
		if _, err := load(t, body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
