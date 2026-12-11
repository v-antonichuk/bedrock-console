package store

import (
	"go.yaml.in/yaml/v3"
)

// Cluster holds the Node-specific parts of rendered values.
type Cluster struct {
	Domain       string // apps get <name>.<Domain>; empty: no ingress
	NFSServer    string // the Node's LAN address, where the media share is exported
	MediaExport  string // NFS path of the media share; empty: no media option
	MediaGID     int    // group that may write the media share
	StorageClass string
	Timezone     string
}

// Host is the ingress host of an app; the bedrock-app-hostnames admission policy allows only this one.
func (c Cluster) Host(name string) string { return name + "." + c.Domain }

// Values renders bjw-s app-template values. The pod drops every capability except those the app lists,
// never escalates privileges and uses the runtime's seccomp profile: what TrueNAS does with Docker.
func (s Spec) Values(name string, c Cluster) (string, error) {
	pod := map[string]any{"fsGroup": s.GID, "fsGroupChangePolicy": "OnRootMismatch",
		"seccompProfile": map[string]any{"type": "RuntimeDefault"}}
	if s.RunAsUser {
		pod["runAsUser"], pod["runAsGroup"] = s.UID, s.GID
	}
	if s.Media != "" {
		pod["supplementalGroups"] = []any{c.MediaGID}
	}
	caps := map[string]any{"drop": []any{"ALL"}}
	if len(s.Caps) > 0 {
		caps["add"] = toAny(s.Caps)
	}
	container := map[string]any{
		"image":           map[string]any{"repository": s.Image, "tag": s.Tag},
		"securityContext": map[string]any{"allowPrivilegeEscalation": false, "capabilities": caps},
	}
	if env := s.envMap(c); len(env) > 0 {
		container["env"] = env
	}
	if len(s.Command) > 0 {
		container["command"] = toAny(s.Command)
	}
	if len(s.Args) > 0 {
		container["args"] = toAny(s.Args)
	}
	if s.Memory != "" {
		container["resources"] = map[string]any{"limits": map[string]any{"memory": s.Memory}}
	}
	v := map[string]any{
		"defaultPodOptions": map[string]any{"securityContext": pod},
		"controllers": map[string]any{"main": map[string]any{"strategy": "Recreate",
			"containers": map[string]any{"main": container}}},
		"service": map[string]any{"main": map[string]any{"controller": "main",
			"ports": map[string]any{"http": map[string]any{"port": s.Port}}}},
	}
	if s.Expose && c.Domain != "" {
		host := c.Host(name)
		v["ingress"] = map[string]any{"main": map[string]any{
			"className":   "traefik",
			"annotations": map[string]any{"cert-manager.io/cluster-issuer": "bedrock-ca"},
			"hosts": []any{map[string]any{"host": host, "paths": []any{map[string]any{"path": "/",
				"service": map[string]any{"identifier": "main", "port": "http"}}}}},
			"tls": []any{map[string]any{"hosts": []any{host}, "secretName": name + "-tls"}},
		}}
	}
	if p := s.persistence(c); len(p) > 0 {
		v["persistence"] = p
	}
	out, err := yaml.Marshal(v)
	return string(out), err
}

// envMap fills an empty TZ with the Node's timezone, as TrueNAS fills it with the system's.
func (s Spec) envMap(c Cluster) map[string]any {
	env := map[string]any{}
	for _, e := range s.Env {
		if e.Name == "TZ" && e.Value == "" {
			env[e.Name] = c.Timezone
			continue
		}
		env[e.Name] = e.Value
	}
	return env
}

func (s Spec) persistence(c Cluster) map[string]any {
	p := map[string]any{}
	for _, vol := range s.Volumes {
		mount := []any{map[string]any{"path": vol.Path}}
		if vol.Temp {
			p[vol.Name] = map[string]any{"type": "emptyDir", "globalMounts": mount}
			continue
		}
		p[vol.Name] = map[string]any{"type": "persistentVolumeClaim", "storageClass": c.StorageClass,
			"accessMode": "ReadWriteOnce", "size": vol.Size, "globalMounts": mount}
	}
	if s.Media != "" && c.MediaExport != "" {
		p["media"] = map[string]any{"type": "nfs", "server": c.NFSServer, "path": c.MediaExport,
			"globalMounts": []any{map[string]any{"path": s.MediaPath, "readOnly": s.Media == "ro"}}}
	}
	return p
}

func toAny(list []string) []any {
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = v
	}
	return out
}
