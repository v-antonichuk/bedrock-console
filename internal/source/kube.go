package source

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// Node is a cluster node's readiness and versions.
type Node struct {
	Name, Kubelet, OS string
	Ready             bool
	Roles             []string
}

// Pod is a pod's phase, readiness and restarts.
type Pod struct {
	Namespace, Name, Phase, Owner string
	Ready, Containers, Restarts   int
	Started                       time.Time
}

// App is an Argo CD Application's sync and health.
type App struct {
	Name, Sync, Health, Revision string
}

// Kube reads the Kubernetes API with a read-only ServiceAccount token. Plain REST: v0.1 needs no client-go.
type Kube struct {
	API       string
	TokenFile string
	Client    *http.Client
}

// NewKube builds a client that trusts only the cluster CA.
func NewKube(api, tokenFile, caFile string) (*Kube, error) {
	pool := x509.NewCertPool()
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("kube: no certificates in %s", caFile)
		}
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	return &Kube{API: strings.TrimRight(api, "/"), TokenFile: tokenFile, Client: &http.Client{Transport: tr, Timeout: 10 * time.Second}}, nil
}

// Nodes lists nodes.
func (k *Kube) Nodes(ctx context.Context) ([]Node, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct{ Type, Status string } `json:"conditions"`
				NodeInfo   struct {
					KubeletVersion string `json:"kubeletVersion"`
					OSImage        string `json:"osImage"`
				} `json:"nodeInfo"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := k.get(ctx, "/api/v1/nodes", &list); err != nil {
		return nil, err
	}
	nodes := make([]Node, 0, len(list.Items))
	for _, it := range list.Items {
		n := Node{Name: it.Metadata.Name, Kubelet: it.Status.NodeInfo.KubeletVersion, OS: it.Status.NodeInfo.OSImage}
		for _, c := range it.Status.Conditions {
			if c.Type == "Ready" {
				n.Ready = c.Status == "True"
			}
		}
		for l := range it.Metadata.Labels {
			if role, ok := strings.CutPrefix(l, "node-role.kubernetes.io/"); ok {
				n.Roles = append(n.Roles, role)
			}
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

// Pods lists pods in all namespaces.
func (k *Kube) Pods(ctx context.Context) ([]Pod, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Namespace       string                  `json:"namespace"`
				Name            string                  `json:"name"`
				OwnerReferences []struct{ Kind string } `json:"ownerReferences"`
			} `json:"metadata"`
			Status struct {
				Phase             string    `json:"phase"`
				StartTime         time.Time `json:"startTime"`
				ContainerStatuses []struct {
					Ready        bool `json:"ready"`
					RestartCount int  `json:"restartCount"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := k.get(ctx, "/api/v1/pods", &list); err != nil {
		return nil, err
	}
	pods := make([]Pod, 0, len(list.Items))
	for _, it := range list.Items {
		p := Pod{Namespace: it.Metadata.Namespace, Name: it.Metadata.Name, Phase: it.Status.Phase,
			Started: it.Status.StartTime, Containers: len(it.Status.ContainerStatuses)}
		if len(it.Metadata.OwnerReferences) > 0 {
			p.Owner = it.Metadata.OwnerReferences[0].Kind
		}
		for _, cs := range it.Status.ContainerStatuses {
			if cs.Ready {
				p.Ready++
			}
			p.Restarts += cs.RestartCount
		}
		pods = append(pods, p)
	}
	return pods, nil
}

// Apps lists Argo CD Applications in a namespace.
func (k *Kube) Apps(ctx context.Context, namespace string) ([]App, error) {
	var list struct {
		Items []struct {
			Metadata struct{ Name string } `json:"metadata"`
			Status   struct {
				Sync   struct{ Status, Revision string } `json:"sync"`
				Health struct{ Status string }           `json:"health"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := k.get(ctx, "/apis/argoproj.io/v1alpha1/namespaces/"+namespace+"/applications", &list); err != nil {
		return nil, err
	}
	apps := make([]App, 0, len(list.Items))
	for _, it := range list.Items {
		apps = append(apps, App{Name: it.Metadata.Name, Sync: it.Status.Sync.Status,
			Health: it.Status.Health.Status, Revision: it.Status.Sync.Revision})
	}
	return apps, nil
}

func (k *Kube) get(ctx context.Context, path string, into any) error {
	token, err := os.ReadFile(k.TokenFile)
	if err != nil {
		return fmt.Errorf("kube: token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.API+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Accept", "application/json")
	resp, err := k.Client.Do(req)
	if err != nil {
		return fmt.Errorf("kube: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("kube: GET %s: HTTP %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(into)
}
