package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// APIError is a non-2xx answer from the Kubernetes API, with its Status message.
type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("kubernetes: HTTP %d: %s", e.Code, e.Message) }

// IsNotFound and IsConflict classify API errors for the handlers.
func IsNotFound(err error) bool { return apiCode(err) == http.StatusNotFound }

// IsConflict is a stale resourceVersion or an object that already exists.
func IsConflict(err error) bool { return apiCode(err) == http.StatusConflict }

func apiCode(err error) int {
	var e *APIError
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

// do sends one request. body is JSON-encoded; contentType defaults to application/json.
func (k *Kube) do(ctx context.Context, method, path, contentType string, body, into any) error {
	token, err := os.ReadFile(k.TokenFile)
	if err != nil {
		return fmt.Errorf("kube: token: %w", err)
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
		if contentType == "" {
			contentType = "application/json"
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, k.API+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := k.Client.Do(req)
	if err != nil {
		return fmt.Errorf("kube: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var st struct{ Message string }
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if json.Unmarshal(raw, &st) != nil || st.Message == "" {
			st.Message = fmt.Sprintf("%s %s", method, path)
		}
		return &APIError{Code: resp.StatusCode, Message: st.Message}
	}
	if into == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(into)
}

func appsPath(namespace string) string {
	return "/apis/argoproj.io/v1alpha1/namespaces/" + url.PathEscape(namespace) + "/applications"
}

// CreateApplication creates an Argo CD Application in namespace.
func (k *Kube) CreateApplication(ctx context.Context, namespace string, app any) error {
	return k.do(ctx, http.MethodPost, appsPath(namespace), "", app, nil)
}

// PatchApplication applies a JSON merge patch. Put metadata.resourceVersion in the patch to fail on
// a concurrent change instead of overwriting it.
func (k *Kube) PatchApplication(ctx context.Context, namespace, name string, patch any) error {
	return k.do(ctx, http.MethodPatch, appsPath(namespace)+"/"+url.PathEscape(name), "application/merge-patch+json", patch, nil)
}

// DeleteApplication deletes an Application; its finalizer makes Argo CD delete what it deployed first.
func (k *Kube) DeleteApplication(ctx context.Context, namespace, name string) error {
	return k.do(ctx, http.MethodDelete, appsPath(namespace)+"/"+url.PathEscape(name), "", nil, nil)
}

func configMapPath(namespace, name string) string {
	return "/api/v1/namespaces/" + url.PathEscape(namespace) + "/configmaps/" + url.PathEscape(name)
}

// ConfigMapKey reads one key of a ConfigMap and the resourceVersion to write it back with.
func (k *Kube) ConfigMapKey(ctx context.Context, namespace, name, key string) (value, resourceVersion string, err error) {
	var cm struct {
		Metadata struct {
			ResourceVersion string `json:"resourceVersion"`
		} `json:"metadata"`
		Data map[string]string `json:"data"`
	}
	if err := k.do(ctx, http.MethodGet, configMapPath(namespace, name), "", nil, &cm); err != nil {
		return "", "", err
	}
	return cm.Data[key], cm.Metadata.ResourceVersion, nil
}

// SetConfigMapKey writes one key, failing with a conflict if the ConfigMap changed since resourceVersion.
func (k *Kube) SetConfigMapKey(ctx context.Context, namespace, name, key, value, resourceVersion string) error {
	patch := map[string]any{"metadata": map[string]any{"resourceVersion": resourceVersion},
		"data": map[string]any{key: value}}
	return k.do(ctx, http.MethodPatch, configMapPath(namespace, name), "application/merge-patch+json", patch, nil)
}
