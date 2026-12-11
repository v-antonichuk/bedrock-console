package store

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Details is what a TrueNAS app translates to: a Spec to prefill the install form, Blockers that make it
// impossible to run safely in an app-* namespace, and Warnings about settings that could not be read.
type Details struct {
	Spec     Spec
	Blockers []string
	Warnings []string

	extra     []string // images besides the main one
	caps      []string // capabilities the app asks for, allowed or not
	cmdUnread bool
	webPort   bool
}

var (
	statement    = regexp.MustCompile(`(?s)\{%-?\s*(.*?)\s*-?%\}`)
	setContainer = regexp.MustCompile(`(?s)^set\s+(\w+)\s*=\s*tpl\.add_container\((.*)\)$`)
	doCall       = regexp.MustCompile(`(?s)^do\s+(\w+)\.([\w.]+)\((.*)\)$`)
	storageRef   = regexp.MustCompile(`^values\.storage\.(\w+)$`)
	containerArg = regexp.MustCompile(`"container_port":\s*([^,}]+)`)
	networkRef   = regexp.MustCompile(`^values\.network\.(\w+)$`)
	opens        = map[string]bool{"if": true, "for": true, "macro": true, "call": true, "filter": true, "with": true}
	closes       = map[string]bool{"endif": true, "endfor": true, "endmacro": true, "endcall": true, "endfilter": true, "endwith": true}
)

// blocking are container features an app-* namespace (Pod Security baseline, no host access) cannot give.
var blocking = map[string]string{
	"add_docker_socket": "needs the Docker socket", "devices.add_device": "needs host devices",
	"set_privileged": "runs privileged", "set_network_mode": "needs host networking",
	"set_pid_mode": "shares the host process namespace", "set_ipc_mode": "shares the host IPC namespace",
	"add_udev": "needs udev", "add_tun_device": "needs /dev/net/tun", "add_snd_device": "needs sound devices",
	"sysctls.add": "sets kernel parameters", "configs.add": "needs generated config files",
	"add_device_cgroup_rule": "needs device access",
}

// BaselineCaps are the capabilities Pod Security baseline lets a container add.
var BaselineCaps = map[string]bool{"AUDIT_WRITE": true, "CHOWN": true, "DAC_OVERRIDE": true, "FOWNER": true,
	"FSETID": true, "KILL": true, "MKNOD": true, "NET_BIND_SERVICE": true, "SETFCAP": true, "SETGID": true,
	"SETPCAP": true, "SETUID": true, "SYS_CHROOT": true}

type ixValues struct {
	Images map[string]struct {
		Repository string `yaml:"repository"`
		Tag        string `yaml:"tag"`
	} `yaml:"images"`
	Consts      map[string]any `yaml:"consts"`
	SkipGeneric bool           `yaml:"skip_generic_variables"`
}

// translate reads an app's ix_values.yaml, questions.yaml and compose template. Only top-level calls on
// the main container count: anything inside {% if %} or {% for %} is optional in TrueNAS too.
func translate(app App, rawValues, rawQuestions, tpl []byte) (Details, error) {
	var iv ixValues
	if err := yaml.Unmarshal(rawValues, &iv); err != nil {
		return Details{}, fmt.Errorf("ix_values.yaml: %w", err)
	}
	qs, err := parseQuestions(rawQuestions)
	if err != nil {
		return Details{}, err
	}
	d := Details{Spec: Spec{App: app.Name, Train: app.Train, Port: 0, UID: app.UID, GID: app.GID, Expose: true}}
	src := sources{Questions: qs, Consts: iv.Consts, UID: app.UID, GID: app.GID}
	_, hasRunAs := lookup(qs, []string{"run_as", "user"})
	if v, ok := lookup(qs, []string{"run_as", "user"}); ok {
		if n, isInt := v.(int); isInt {
			d.Spec.UID, src.UID = n, n
		}
	}
	if v, ok := lookup(qs, []string{"run_as", "group"}); ok {
		if n, isInt := v.(int); isInt {
			d.Spec.GID, src.GID = n, n
		}
	}
	main, ok := iv.Images["image"]
	if !ok || main.Repository == "" {
		return d, fmt.Errorf("%s has no main image", app.Name)
	}
	d.Spec.Image, d.Spec.Tag = main.Repository, main.Tag
	for k := range iv.Images {
		if k != "image" && k != "container_utils_image" {
			d.extra = append(d.extra, strings.TrimSuffix(k, "_image"))
		}
	}
	sort.Strings(d.extra)
	env := newEnv()
	if !iv.SkipGeneric {
		env.set("TZ", "")
		env.set("UMASK", "002")
		env.set("UMASK_SET", "002")
		if hasRunAs {
			for _, k := range []string{"PUID", "UID", "USER_ID"} {
				env.set(k, strconv.Itoa(d.Spec.UID))
			}
			for _, k := range []string{"PGID", "GID", "GROUP_ID"} {
				env.set(k, strconv.Itoa(d.Spec.GID))
			}
		}
	}
	d.walk(string(tpl), src, env)
	d.Spec.Env = env.list()
	return d, nil
}

func (d *Details) walk(tpl string, src sources, env *envList) {
	depth, containers, mainVar := 0, 0, ""
	for _, m := range statement.FindAllStringSubmatch(tpl, -1) {
		stmt := strings.TrimSpace(m[1])
		word := strings.Fields(stmt + " ")[0]
		switch {
		case opens[word]:
			depth++
			continue
		case closes[word]:
			depth--
			continue
		}
		if c := setContainer.FindStringSubmatch(stmt); c != nil {
			containers++
			if mainVar == "" {
				mainVar = c[1]
			}
			continue
		}
		c := doCall.FindStringSubmatch(stmt)
		// Ports are read at any depth (TrueNAS often declares them under "if not host network").
		if c == nil || c[1] != mainVar || mainVar == "" || (depth != 0 && c[2] != "add_port") {
			continue
		}
		d.call(c[2], splitArgs(c[3]), src, env)
	}
	if containers > 1 {
		d.Blockers = append(d.Blockers, "runs several containers")
	}
}

func (d *Details) call(method string, args []string, src sources, env *envList) {
	if reason, ok := blocking[method]; ok {
		d.Blockers = append(d.Blockers, reason)
		return
	}
	switch method {
	case "set_user":
		d.Spec.RunAsUser = true
	case "environment.add_env":
		if len(args) != 2 {
			return
		}
		name, ok1 := src.resolve(args[0])
		value, ok2 := src.resolve(args[1])
		if !ok1 {
			return
		}
		if !ok2 {
			d.Warnings = append(d.Warnings, "TrueNAS sets "+name+" from a setting Bedrock cannot read; add it if the app needs it.")
			return
		}
		env.set(name, value)
	case "add_storage":
		d.storage(args, src)
	case "add_port":
		d.port(args, src)
	case "add_caps":
		caps, ok := src.list(strings.Join(args, ","))
		if !ok {
			d.Blockers = append(d.Blockers, "asks for capabilities Bedrock cannot read")
		}
		d.caps = append(d.caps, caps...)
	case "set_command", "set_entrypoint":
		list, ok := src.list(strings.Join(args, ","))
		if !ok {
			d.cmdUnread = true
			return
		}
		if method == "set_command" {
			d.Spec.Args = list
		} else {
			d.Spec.Command = list
		}
	}
}

// port takes the web port, else the first one; the container port wins over the published one.
func (d *Details) port(args []string, src sources) {
	if len(args) == 0 {
		return
	}
	n := networkRef.FindStringSubmatch(args[0])
	if n == nil || (d.Spec.Port != 0 && n[1] != "web_port") || d.webPort {
		return
	}
	expr := "values.network." + n[1] + ".port_number"
	if len(args) > 1 {
		if m := containerArg.FindStringSubmatch(args[1]); m != nil {
			expr = m[1]
		}
	}
	if v, ok := src.resolve(expr); ok {
		d.Spec.Port, _ = strconv.Atoi(v)
		d.webPort = n[1] == "web_port"
	}
}

func (d *Details) storage(args []string, src sources) {
	if len(args) != 2 {
		return
	}
	ref := storageRef.FindStringSubmatch(args[1])
	path, ok := src.resolve(args[0])
	if ref == nil || !ok || !strings.HasPrefix(path, "/") {
		d.Warnings = append(d.Warnings, "A storage mount ("+args[0]+") could not be read; add it if the app needs it.")
		return
	}
	v := Volume{Name: volumeName(ref[1]), Path: path, Size: "5Gi"}
	if t, _ := lookup(src.Questions, []string{"storage", ref[1], "type"}); t == "tmpfs" {
		v.Temp, v.Size = true, ""
	}
	d.Spec.Volumes = append(d.Spec.Volumes, v)
}

func volumeName(key string) string {
	n := strings.Trim(strings.ReplaceAll(strings.ToLower(key), "_", "-"), "-")
	if len(n) > 32 {
		n = strings.TrimRight(n[:32], "-")
	}
	if n == "media" {
		n = "media-data"
	}
	return n
}
