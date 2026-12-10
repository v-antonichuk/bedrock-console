package web

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/v-antonichuk/bedrock-console/internal/source"
)

const argoNamespace = "bedrock-system"

type clusterSummary struct {
	Nodes                  []source.Node
	PodsTotal, PodsRunning int
	Problem                []source.Pod // not Running/Succeeded, or not all containers ready
	Apps, AppsUnhealthy    []source.App
}

func (s *Server) clusterSummary(ctx context.Context) (*clusterSummary, error) {
	nodes, err := s.Kube.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	pods, err := s.Kube.Pods(ctx)
	if err != nil {
		return nil, err
	}
	apps, err := s.Kube.Apps(ctx, argoNamespace)
	if err != nil {
		return nil, err
	}
	sum := &clusterSummary{Nodes: nodes, PodsTotal: len(pods), Apps: apps}
	for _, p := range pods {
		switch {
		case p.Phase == "Succeeded":
		case p.Phase == "Running" && p.Ready == p.Containers:
			sum.PodsRunning++
		default:
			sum.Problem = append(sum.Problem, p)
		}
	}
	for _, a := range apps {
		if a.Sync != "Synced" || a.Health != "Healthy" {
			sum.AppsUnhealthy = append(sum.AppsUnhealthy, a)
		}
	}
	return sum, nil
}

func (s *Server) storage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data := map[string]any{"Hidden": s.Cfg.HiddenPrefix}
	var errs []string
	pools, err := s.ZFS.Pools(ctx)
	if err != nil {
		errs = append(errs, "pools: "+err.Error())
	}
	ds, err := s.ZFS.Datasets(ctx, s.Cfg.HiddenPrefix)
	if err != nil {
		errs = append(errs, "datasets: "+err.Error())
	}
	if s.Helper != nil {
		if pol, off := s.policy(ctx); pol != nil {
			data["Policy"] = pol
		} else {
			errs = append(errs, off)
		}
	}
	for _, action := range []string{"created", "updated", "deleted", "unchanged"} {
		if name := r.URL.Query().Get(action); name != "" {
			data["Done"], data["DoneName"] = action, name
		}
	}
	data["Pools"], data["Datasets"], data["Errors"] = pools, ds, errs
	s.render(w, r, "storage", http.StatusOK, data)
}

func (s *Server) shares(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data := map[string]any{}
	var errs []string
	smb, err := s.Shares.SMB(ctx)
	if err != nil {
		errs = append(errs, "samba: "+err.Error())
	}
	nfs, err := s.Shares.NFS()
	if err != nil {
		errs = append(errs, "nfs: "+err.Error())
	}
	data["SMB"], data["NFS"], data["Errors"] = smb, nfs, errs
	s.render(w, r, "shares", http.StatusOK, data)
}

func (s *Server) cluster(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data := map[string]any{"Links": s.Cfg.Links}
	if s.Kube == nil {
		data["Errors"] = []string{"cluster access is not configured (kube_api is empty)"}
		s.render(w, r, "cluster", http.StatusOK, data)
		return
	}
	sum, err := s.clusterSummary(ctx)
	if err != nil {
		data["Errors"] = []string{"cluster: " + err.Error()}
		s.render(w, r, "cluster", http.StatusOK, data)
		return
	}
	pods, err := s.Kube.Pods(ctx)
	if err != nil {
		data["Errors"] = []string{"pods: " + err.Error()}
	}
	sort.Slice(pods, func(i, j int) bool {
		if pods[i].Namespace != pods[j].Namespace {
			return pods[i].Namespace < pods[j].Namespace
		}
		return pods[i].Name < pods[j].Name
	})
	data["Cluster"], data["Pods"] = sum, pods
	s.render(w, r, "cluster", http.StatusOK, data)
}
