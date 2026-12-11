package catalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestApplicationShape(t *testing.T) {
	oci := Application("bedrock-catalog", Install{Name: "jellyfin", Chart: "jellyfin", Version: "26.1.0",
		Values: "persistence:\n  config:\n    storageClass: bedrock-zfs-retain\n",
		Repo:   Repo{"truecharts", "oci://oci.trueforge.org/truecharts"}})
	raw, _ := json.Marshal(oci)
	var app struct {
		Metadata struct {
			Name, Namespace string
			Labels          map[string]string
			Annotations     map[string]string
			Finalizers      []string
		}
		Spec struct {
			Project string
			Source  struct {
				RepoURL, Path, Chart, TargetRevision string
				Helm                                 struct{ ReleaseName, Values string }
			}
			Destination struct{ Server, Namespace string }
			SyncPolicy  struct {
				Automated                struct{ Prune, SelfHeal bool }
				SyncOptions              []string
				ManagedNamespaceMetadata struct{ Labels map[string]string }
			}
		}
	}
	if err := json.Unmarshal(raw, &app); err != nil {
		t.Fatal(err)
	}
	s := app.Spec
	switch {
	case app.Metadata.Namespace != "bedrock-catalog" || app.Metadata.Labels["app.kubernetes.io/managed-by"] != ManagedBy:
		t.Errorf("metadata: %+v", app.Metadata)
	case app.Metadata.Annotations[RepoAnnotation] != "truecharts" || len(app.Metadata.Finalizers) != 1:
		t.Errorf("annotations/finalizers: %+v", app.Metadata)
	case s.Project != "catalog" || s.Destination.Namespace != "app-jellyfin" || s.Destination.Server != "https://kubernetes.default.svc":
		t.Errorf("project/destination: %+v", s)
	case s.Source.RepoURL != "oci://oci.trueforge.org/truecharts/jellyfin" || s.Source.Path != "." || s.Source.Chart != "":
		t.Errorf("OCI source: %+v", s.Source)
	case s.Source.TargetRevision != "26.1.0" || s.Source.Helm.ReleaseName != "jellyfin" || !strings.Contains(s.Source.Helm.Values, "bedrock-zfs-retain"):
		t.Errorf("helm: %+v", s.Source)
	case !s.SyncPolicy.Automated.Prune || !s.SyncPolicy.Automated.SelfHeal || strings.Join(s.SyncPolicy.SyncOptions, ",") != "CreateNamespace=true,ServerSideApply=true":
		t.Errorf("sync policy: %+v", s.SyncPolicy)
	case s.SyncPolicy.ManagedNamespaceMetadata.Labels["pod-security.kubernetes.io/enforce"] != "baseline":
		t.Errorf("namespace labels: %+v", s.SyncPolicy.ManagedNamespaceMetadata)
	}
	https := Source(Repo{"bjw-s", "https://bjw-s-labs.github.io/helm-charts"}, "app-template", "5.4.0", "", "media")
	if https["repoURL"] != "https://bjw-s-labs.github.io/helm-charts" || https["chart"] != "app-template" || https["path"] != nil {
		t.Errorf("HTTPS source: %+v", https)
	}
	if ChartOf("oci://oci.trueforge.org/truecharts/jellyfin", "") != "jellyfin" || ChartOf("https://x", "app-template") != "app-template" {
		t.Error("ChartOf")
	}
}

func TestValidateNameAndValues(t *testing.T) {
	for name, ok := range map[string]bool{"jellyfin": true, "home-assistant": true, "a": true, "Jellyfin": false,
		"-x": false, "x-": false, "1password": false, strings.Repeat("a", 41): false, "bad_name": false} {
		if err := ValidateName(name); (err == nil) != ok {
			t.Errorf("name %q: %v", name, err)
		}
	}
	for v, ok := range map[string]bool{"": true, "  \n": true, "image:\n  tag: 12.4.0\n": true,
		"- a\n- b\n": false, "key: [unclosed": false, strings.Repeat("a", 300<<10): false} {
		if err := ValidateValues(v); (err == nil) != ok {
			t.Errorf("values %.20q: %v", v, err)
		}
	}
}
