package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// kubeStore is the Kubernetes API at the process boundary: the catalog ConfigMap and Applications in
// bedrock-catalog, with resourceVersion checks on merge patches like the real API server.
type kubeStore struct {
	mu      sync.Mutex
	objects map[string]map[string]any // by path
	rv      int
	calls   []string
}

const (
	catalogNS   = "bedrock-catalog"
	appsAPI     = "/apis/argoproj.io/v1alpha1/namespaces/" + catalogNS + "/applications"
	reposCMPath = "/api/v1/namespaces/" + catalogNS + "/configmaps/catalog-repos"
)

func (k *kubeStore) nextRV() string { k.rv++; return strconv.Itoa(k.rv) }

func merge(dst, patch map[string]any) {
	for key, v := range patch {
		if pm, ok := v.(map[string]any); ok {
			dm, _ := dst[key].(map[string]any)
			if dm == nil {
				dm = map[string]any{}
			}
			merge(dm, pm)
			dst[key] = dm
			continue
		}
		dst[key] = v
	}
}

func (k *kubeStore) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		defer k.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer kube-token" {
			http.Error(w, `{"message":"Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		k.calls = append(k.calls, r.Method+" "+r.URL.Path)
		status := func(code int, msg string) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "message": msg, "code": code})
		}
		var body map[string]any
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
		}
		obj, exists := k.objects[r.URL.Path]
		switch {
		case r.Method == http.MethodGet && r.URL.Path == appsAPI:
			if r.URL.Query().Get("labelSelector") != "app.kubernetes.io/managed-by=bedrock-console" {
				t.Errorf("label selector %q", r.URL.Query().Get("labelSelector"))
			}
			var items []any
			for p, o := range k.objects {
				if strings.HasPrefix(p, appsAPI+"/") {
					items = append(items, o)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		case r.Method == http.MethodPost && r.URL.Path == appsAPI:
			md := body["metadata"].(map[string]any)
			p := appsAPI + "/" + md["name"].(string)
			if _, dup := k.objects[p]; dup {
				status(http.StatusConflict, `applications.argoproj.io "`+md["name"].(string)+`" already exists`)
				return
			}
			md["resourceVersion"] = k.nextRV()
			k.objects[p] = body
			w.WriteHeader(http.StatusCreated)
		case !exists:
			status(http.StatusNotFound, "not found")
		case r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(obj)
		case r.Method == http.MethodPatch:
			if r.Header.Get("Content-Type") != "application/merge-patch+json" {
				status(http.StatusUnsupportedMediaType, "merge patches only")
				return
			}
			md := obj["metadata"].(map[string]any)
			if want, ok := body["metadata"].(map[string]any)["resourceVersion"]; ok && want != md["resourceVersion"] {
				status(http.StatusConflict, "the object has been modified")
				return
			}
			merge(obj, body)
			md["resourceVersion"] = k.nextRV()
		case r.Method == http.MethodDelete:
			delete(k.objects, r.URL.Path)
		default:
			status(http.StatusMethodNotAllowed, r.Method)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}
