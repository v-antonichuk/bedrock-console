package source

import (
	"context"
	"net/http"
	"net/url"
	"sort"
)

// CatalogApp is an Application the Console deployed, with what Argo CD reports about it.
type CatalogApp struct {
	Name, Repo, RepoURL, Chart, Version, Values, Namespace string
	Sync, Health, Phase, Message                           string
	Conditions                                             []string
	Resources                                              []AppResource
	ResourceVersion                                        string
	Deleting                                               bool
	Annotations                                            map[string]string
}

// AppResource is one object the Application manages.
type AppResource struct {
	Kind, Namespace, Name, Status, Health, Message string
}

type rawApp struct {
	Metadata struct {
		Name              string            `json:"name"`
		ResourceVersion   string            `json:"resourceVersion"`
		DeletionTimestamp string            `json:"deletionTimestamp"`
		Annotations       map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		Source struct {
			RepoURL        string `json:"repoURL"`
			Chart          string `json:"chart"`
			TargetRevision string `json:"targetRevision"`
			Helm           struct {
				Values string `json:"values"`
			} `json:"helm"`
		} `json:"source"`
		Destination struct {
			Namespace string `json:"namespace"`
		} `json:"destination"`
	} `json:"spec"`
	Status struct {
		Sync       struct{ Status string }          `json:"sync"`
		Health     struct{ Status, Message string } `json:"health"`
		Conditions []struct{ Type, Message string } `json:"conditions"`
		Operation  struct {
			Phase, Message string
		} `json:"operationState"`
		Resources []struct {
			Kind, Namespace, Name, Status string
			Health                        struct{ Status, Message string }
		} `json:"resources"`
	} `json:"status"`
}

func (r rawApp) catalogApp(repoAnnotation string) CatalogApp {
	a := CatalogApp{Name: r.Metadata.Name, Repo: r.Metadata.Annotations[repoAnnotation],
		RepoURL: r.Spec.Source.RepoURL, Chart: r.Spec.Source.Chart, Version: r.Spec.Source.TargetRevision,
		Values: r.Spec.Source.Helm.Values, Namespace: r.Spec.Destination.Namespace,
		Sync: r.Status.Sync.Status, Health: r.Status.Health.Status, Phase: r.Status.Operation.Phase,
		Message: r.Status.Operation.Message, ResourceVersion: r.Metadata.ResourceVersion,
		Deleting: r.Metadata.DeletionTimestamp != "", Annotations: r.Metadata.Annotations}
	if a.Message == "" {
		a.Message = r.Status.Health.Message
	}
	for _, c := range r.Status.Conditions {
		a.Conditions = append(a.Conditions, c.Type+": "+c.Message)
	}
	for _, res := range r.Status.Resources {
		a.Resources = append(a.Resources, AppResource{Kind: res.Kind, Namespace: res.Namespace, Name: res.Name,
			Status: res.Status, Health: res.Health.Status, Message: res.Health.Message})
	}
	return a
}

// CatalogApps lists the Applications in namespace that carry the managed-by label.
func (k *Kube) CatalogApps(ctx context.Context, namespace, managedBy, repoAnnotation string) ([]CatalogApp, error) {
	var list struct {
		Items []rawApp `json:"items"`
	}
	q := url.Values{"labelSelector": {"app.kubernetes.io/managed-by=" + managedBy}}
	if err := k.do(ctx, http.MethodGet, appsPath(namespace)+"?"+q.Encode(), "", nil, &list); err != nil {
		return nil, err
	}
	apps := make([]CatalogApp, 0, len(list.Items))
	for _, it := range list.Items {
		apps = append(apps, it.catalogApp(repoAnnotation))
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
	return apps, nil
}

// CatalogApp reads one Application.
func (k *Kube) CatalogApp(ctx context.Context, namespace, name, repoAnnotation string) (CatalogApp, error) {
	var r rawApp
	if err := k.do(ctx, http.MethodGet, appsPath(namespace)+"/"+url.PathEscape(name), "", nil, &r); err != nil {
		return CatalogApp{}, err
	}
	return r.catalogApp(repoAnnotation), nil
}
