package store

import (
	"regexp"
	"strconv"
	"strings"
)

// Docker options from a template's ExtraParams. Those with a cluster equivalent are kept, those the
// cluster forbids block the app, and harmless ones (restart policy, logging, health checks) are dropped.
var (
	takesValue = map[string]bool{"--cap-add": true, "--cap-drop": true, "--device": true, "--gpus": true,
		"--runtime": true, "--net": true, "--network": true, "--pid": true, "--ipc": true, "--uts": true,
		"--sysctl": true, "--device-cgroup-rule": true, "--security-opt": true, "--user": true, "-u": true,
		"--entrypoint": true, "--memory": true, "-m": true, "--shm-size": true, "--tmpfs": true, "-e": true,
		"--env": true, "-v": true, "--volume": true, "--restart": true, "--log-opt": true, "--log-driver": true,
		"--stop-timeout": true, "--pids-limit": true, "--cpus": true, "--ulimit": true, "--hostname": true,
		"-h": true, "--dns": true, "--add-host": true, "--label": true, "-l": true, "--mac-address": true,
		"--ip": true, "--cpuset-cpus": true, "--memory-swap": true, "--stop-signal": true, "-p": true,
		"--publish": true, "--mount": true, "--name": true, "--health-cmd": true, "--health-interval": true,
		"--health-timeout": true, "--health-retries": true, "--health-start-period": true, "--workdir": true,
		"-w": true, "--oom-score-adj": true, "--cpu-shares": true, "--memory-reservation": true}
	quiet = map[string]bool{"--restart": true, "--log-opt": true, "--log-driver": true, "--init": true,
		"--stop-timeout": true, "--pids-limit": true, "--cpus": true, "--ulimit": true, "--cap-drop": true,
		"--label": true, "-l": true, "--name": true, "--health-cmd": true, "--health-interval": true,
		"--health-timeout": true, "--health-retries": true, "--health-start-period": true, "--no-healthcheck": true,
		"--stop-signal": true, "--oom-score-adj": true, "--cpu-shares": true, "--memory-reservation": true,
		"--memory-swap": true, "--cpuset-cpus": true, "-p": true, "--publish": true, "--mac-address": true,
		"--ip": true, "-d": true, "--rm": true, "-it": true, "-t": true, "-i": true, "--interactive": true, "--tty": true}
	dockerSize = regexp.MustCompile(`^(?i)(\d+)([kmg])b?$`)
)

func (d *Details) extraParams(raw string, env *envList, m *mounts) {
	words, ok := shellFields(raw)
	if !ok {
		d.Warnings = append(d.Warnings, "Extra Docker options could not be read and are ignored: "+raw)
		return
	}
	for i := 0; i < len(words); i++ {
		flag, value, hasValue := strings.Cut(words[i], "=")
		if !strings.HasPrefix(flag, "-") {
			continue
		}
		if !hasValue && takesValue[flag] && i+1 < len(words) {
			i++
			value = words[i]
		}
		d.dockerOption(flag, value, env, m)
	}
}

func (d *Details) dockerOption(flag, value string, env *envList, m *mounts) {
	block := func(reason string) { d.Blockers = append(d.Blockers, reason) }
	switch flag {
	case "--privileged":
		block("runs privileged")
	case "--cap-add":
		d.caps = append(d.caps, strings.TrimPrefix(strings.ToUpper(value), "CAP_"))
	case "--device", "--device-cgroup-rule":
		block("needs host devices")
	case "--gpus", "--runtime":
		block("needs a GPU runtime")
	case "--net", "--network":
		if value == "host" {
			block("needs host networking")
		} else if !bridged[value] {
			d.Warnings = append(d.Warnings, "Unraid joins it to the Docker network "+value+"; install the containers it talks to separately.")
		}
	case "--pid", "--ipc", "--uts":
		if value == "host" {
			block("shares a host namespace")
		}
	case "--sysctl":
		block("sets kernel parameters")
	case "--security-opt":
		if strings.Contains(value, "unconfined") || strings.Contains(value, "privileged") {
			block("turns off seccomp or AppArmor")
		}
	case "--user", "-u":
		uid, gid, _ := strings.Cut(value, ":")
		u, err1 := strconv.Atoi(uid)
		g, err2 := strconv.Atoi(cmp(gid, uid))
		if err1 != nil || err2 != nil {
			d.Warnings = append(d.Warnings, "Runs as user "+value+", which is not numeric; set the user id by hand.")
			return
		}
		d.Spec.RunAsUser, d.Spec.UID, d.Spec.GID = true, u, g
	case "--entrypoint":
		d.Spec.Command = []string{value}
	case "--memory", "-m":
		if s := dockerSize.FindStringSubmatch(value); s != nil && strings.ToLower(s[2]) != "k" {
			d.Spec.Memory = s[1] + map[string]string{"m": "Mi", "g": "Gi"}[strings.ToLower(s[2])]
		}
	case "--shm-size":
		m.volume("/dev/shm", "", true)
	case "--tmpfs":
		if p, _, _ := strings.Cut(value, ":"); cleanPath(p) {
			m.volume(p, "", true)
		}
	case "-e", "--env":
		if k, v, ok := strings.Cut(value, "="); ok && envName.MatchString(k) {
			env.set(k, v)
		}
	case "-v", "--volume":
		parts := strings.Split(value, ":")
		if len(parts) >= 2 {
			m.add(d, parts[1], parts[0], strings.Join(parts[2:], ":"), true)
		}
	case "--read-only":
		d.Warnings = append(d.Warnings, "Unraid runs it with a read-only root filesystem; Bedrock does not.")
	default:
		if !quiet[flag] {
			d.Warnings = append(d.Warnings, "Docker option "+flag+" is ignored.")
		}
	}
}

// shellFields splits like a POSIX shell without expansion: quotes group, backslash escapes. It fails on an
// unclosed quote.
func shellFields(s string) ([]string, bool) {
	var out []string
	var cur strings.Builder
	inWord, quote, escaped := false, rune(0), false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'':
			escaped, inWord = true, true
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, false
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out, true
}
