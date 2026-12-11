// Package config loads the Console's JSON config, written by the bedrock Ansible role.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Config is the whole runtime configuration. Secrets are referenced by file, never inlined.
type Config struct {
	Listen        string   `json:"listen"`
	TLSCert       string   `json:"tls_cert"`
	TLSKey        string   `json:"tls_key"`
	NodeName      string   `json:"node_name"`
	AdminUser     string   `json:"admin_user"`
	AdminHashFile string   `json:"admin_hash_file"`
	PrometheusURL string   `json:"prometheus_url"`
	KubeAPI       string   `json:"kube_api"`
	KubeTokenFile string   `json:"kube_token_file"`
	KubeCAFile    string   `json:"kube_ca_file"`
	HiddenPrefix  []string `json:"hidden_dataset_prefixes"`
	// HelperSocket enables changes through the privileged helper; empty keeps the Console read-only.
	HelperSocket string `json:"helper_socket"`
	// CatalogNamespace holds the Argo CD Applications deployed from the Apps page; empty turns the page off.
	CatalogNamespace string `json:"catalog_namespace"`
	// App store (Apps → Discover). Installed apps are published at <name>.<apps_domain> (empty: not
	// published) and may mount the NAS media export from nfs_server (empty media_export: no media option).
	AppsDomain         string `json:"apps_domain"`
	NFSServer          string `json:"nfs_server"`
	MediaExport        string `json:"media_export"`
	MediaGID           int    `json:"media_gid"`
	Timezone           string `json:"timezone"`
	AppTemplateVersion string `json:"app_template_version"`
	// Links to the deeper tools, e.g. {"Argo CD": "https://argocd...", "Headlamp": "https://headlamp..."}.
	Links map[string]string `json:"links"`
}

// Load reads and validates the config file.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &c, c.validate()
}

func (c *Config) validate() error {
	var missing []string
	for name, v := range map[string]string{
		"listen": c.Listen, "tls_cert": c.TLSCert, "tls_key": c.TLSKey, "node_name": c.NodeName,
		"admin_user": c.AdminUser, "admin_hash_file": c.AdminHashFile, "prometheus_url": c.PrometheusURL,
	} {
		if strings.TrimSpace(v) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("config: missing %s", strings.Join(missing, ", "))
	}
	if c.CatalogNamespace != "" && c.KubeAPI == "" {
		return errors.New("config: catalog_namespace needs kube_api")
	}
	if c.MediaExport != "" && (c.NFSServer == "" || c.MediaGID <= 0) {
		return errors.New("config: media_export needs nfs_server and media_gid")
	}
	if (c.KubeAPI == "") != (c.KubeTokenFile == "") {
		return errors.New("config: kube_api and kube_token_file must be set together")
	}
	return nil
}

// KubeEnabled reports whether cluster pages have an API to talk to.
func (c *Config) KubeEnabled() bool { return c.KubeAPI != "" }
