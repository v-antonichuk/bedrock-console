package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Fixed parts of every catalog Application (ADR 0003). The AppProject and admission policies in the
// bedrock repo enforce them again on the cluster side.
const (
	Project         = "catalog"
	NamespacePrefix = "app-"
	ManagedBy       = "bedrock-console"
	RepoAnnotation  = "bedrock.io/catalog-repo"
	maxValuesInput  = 256 << 10
)

// PodSecurity is the Pod Security level of every app namespace (also forced by admission policy).
var PodSecurity = map[string]string{
	"pod-security.kubernetes.io/enforce": "baseline",
	"pod-security.kubernetes.io/warn":    "restricted",
}

var appName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$`)

// ValidateName accepts DNS labels short enough for the app-<name> namespace and Helm release names.
func ValidateName(name string) error {
	if !appName.MatchString(name) {
		return errors.New("the name must be 1 to 40 lowercase letters, digits or '-', starting with a letter")
	}
	return nil
}

// ValidateValues accepts empty input or a YAML mapping (Helm values override the chart's defaults).
func ValidateValues(v string) error {
	if len(v) > maxValuesInput {
		return errors.New("the values are larger than 256 KiB")
	}
	if strings.TrimSpace(v) == "" {
		return nil
	}
	var m map[string]any
	if err := yaml.Unmarshal([]byte(v), &m); err != nil {
		return fmt.Errorf("the values are not a YAML mapping: %w", err)
	}
	return nil
}

// Install is what the deploy form asks for. Annotations are added to the Application (app store spec).
type Install struct {
	Name, Chart, Version, Values string
	Repo                         Repo
	Annotations                  map[string]string
}

// Source is the Argo CD source of a chart: native OCI (repoURL oci://…/chart, path ".") or an HTTPS
// Helm repository (repoURL + chart).
func Source(repo Repo, chart, version, values, release string) map[string]any {
	src := map[string]any{"targetRevision": version,
		"helm": map[string]any{"releaseName": release, "values": values}}
	if repo.OCI() {
		src["repoURL"], src["path"] = ChartURL(repo, chart), "."
	} else {
		src["repoURL"], src["chart"] = repo.URL, chart
	}
	return src
}

// Application is the Argo CD Application for in, created in the catalog namespace.
func Application(namespace string, in Install) map[string]any {
	annotations := map[string]any{RepoAnnotation: in.Repo.Name}
	for k, v := range in.Annotations {
		annotations[k] = v
	}
	labels := map[string]any{"bedrock.io/catalog": "true"}
	for k, v := range PodSecurity {
		labels[k] = v
	}
	return map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Application",
		"metadata": map[string]any{
			"name": in.Name, "namespace": namespace,
			"labels":      map[string]any{"app.kubernetes.io/managed-by": ManagedBy},
			"annotations": annotations,
			// Deleting the Application deletes what it deployed.
			"finalizers": []any{"resources-finalizer.argocd.argoproj.io"},
		},
		"spec": map[string]any{
			"project":     Project,
			"source":      Source(in.Repo, in.Chart, in.Version, in.Values, in.Name),
			"destination": map[string]any{"server": "https://kubernetes.default.svc", "namespace": NamespacePrefix + in.Name},
			"syncPolicy": map[string]any{
				"automated":   map[string]any{"prune": true, "selfHeal": true},
				"syncOptions": []any{"CreateNamespace=true", "ServerSideApply=true"},
				"retry": map[string]any{"limit": 5,
					"backoff": map[string]any{"duration": "10s", "factor": 2, "maxDuration": "5m"}},
				"managedNamespaceMetadata": map[string]any{"labels": labels},
			},
		},
	}
}

// ChartOf recovers the chart name from a source: the chart field, or the last path part of an OCI URL.
func ChartOf(repoURL, chart string) string {
	if chart != "" {
		return chart
	}
	return repoURL[strings.LastIndex(repoURL, "/")+1:]
}
