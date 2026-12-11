package store

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

var (
	// what s6 needs to chown /run and the app folders and drop to PUID:PGID; all in Pod Security baseline
	s6Caps     = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"}
	webUIPort  = regexp.MustCompile(`\[PORT:(\d{1,5})\]`)
	systemPath = regexp.MustCompile(`^/(dev|proc|sys|boot|etc|run|var/run|var/lib/docker|lib/modules|usr)(/|$)`)
	shareHost  = regexp.MustCompile(`^/mnt/(user|user0|disk\d+|disks|remotes|addons)/`)
	configFile = regexp.MustCompile(`(?i)(\.(ya?ml|json|conf|cfg|ini|toml|js|pem|crt|key|env|xml|txt|sh|db|sqlite)|/Caddyfile|/Corefile)$`)
	topLevel   = regexp.MustCompile(`^/(etc|usr|bin|sbin|lib|lib64|dev|proc|sys|run|boot)/?$`)
	mediaDirs  = regexp.MustCompile(`^/(data|media|tv|tvshows|movies|music|downloads|books|comics|audiobooks|podcasts|photos|pictures|videos)(/|$)`)
	bridged    = map[string]bool{"": true, "bridge": true, "br0": true, "none": true}
)

// translateUnraid reads a template's settings. Appdata paths become ZFS volumes, share paths
// (/mnt/user/…) the NAS media mount, and Docker options are kept only where the cluster has an equivalent.
func translateUnraid(a App, opt Options) Details {
	t := a.tpl
	image, tag, _ := splitImage(t.Repository)
	d := Details{Spec: Spec{App: a.ID, Train: Unraid, Image: image, Tag: tag, UID: a.UID, GID: a.GID, Expose: true}}
	if truthy(t.Privileged) {
		d.Blockers = append(d.Blockers, "runs privileged")
	}
	switch net := strings.ToLower(str(t.Network)); {
	case net == "host":
		d.Blockers = append(d.Blockers, "needs host networking")
	case !bridged[net]:
		d.Warnings = append(d.Warnings, "Unraid joins it to the Docker network "+str(t.Network)+
			", usually shared with other containers it needs; install those separately.")
	}
	env, m := newEnv(), &mounts{}
	var other []string
	if p := webUIPort.FindStringSubmatch(t.WebUI); p != nil {
		d.Spec.Port, _ = strconv.Atoi(p[1])
	}
	for _, c := range t.configs() {
		target, value := str(c.Attr["Target"]), str(c.Value)
		if value == "" {
			// A default of "a|b|c" lists a dropdown's options; the first is the default.
			value, _, _ = strings.Cut(str(c.Attr["Default"]), "|")
		}
		required := truthy(c.Attr["Required"])
		switch str(c.Attr["Type"]) {
		case "Port":
			n, _ := strconv.Atoi(target)
			mode := strings.ToLower(str(c.Attr["Mode"]))
			if d.Spec.Port == 0 && n > 0 && mode != "udp" {
				d.Spec.Port = n
			} else if n > 0 && n != d.Spec.Port {
				other = append(other, target+"/"+cmp(mode, "tcp"))
			}
		case "Path":
			m.add(&d, target, value, str(c.Attr["Mode"]), required)
		case "Variable":
			if envName.MatchString(target) {
				env.set(target, value)
			}
		case "Device":
			if required {
				d.Blockers = append(d.Blockers, "needs host devices")
			} else {
				d.Warnings = append(d.Warnings, "Optional device "+value+" left out.")
			}
		}
	}
	d.extraParams(t.ExtraParams, env, m)
	if t.PostArgs != "" {
		if args, ok := shellFields(t.PostArgs); ok {
			d.Spec.Args = args
		} else {
			d.cmdUnread = true
		}
	}
	m.finish(&d, opt)
	// PUID/PGID images (s6, as linuxserver and hotio build them) start as root, chown their folders and
	// switch to that user: the pod drops every capability, so they get back the baseline ones this takes.
	// Running them as the user from the start is no answer: many (linuxserver jellyfin) always switch.
	for _, k := range []string{"PUID", "USER_ID", "PGID", "GROUP_ID"} {
		if _, ok := env.vals[k]; ok {
			id := d.Spec.UID
			if strings.HasPrefix(k, "PG") || strings.HasPrefix(k, "GR") {
				id = d.Spec.GID
			}
			env.set(k, strconv.Itoa(id))
			if !d.Spec.RunAsUser {
				d.caps = append(d.caps, s6Caps...)
			}
		}
	}
	if _, ok := env.vals["UMASK"]; ok {
		env.set("UMASK", "002")
	}
	if _, ok := env.vals["TZ"]; ok {
		env.set("TZ", "")
	}
	d.Spec.Env = env.list()
	if len(other) > 0 {
		d.Warnings = append(d.Warnings, "Other ports ("+strings.Join(other, ", ")+
			") are not published: the cluster gives each app one web address.")
	}
	if strings.HasPrefix(strings.ToLower(t.WebUI), "https") {
		d.Warnings = append(d.Warnings, "The app serves HTTPS itself; the cluster address expects plain HTTP, so it may not load.")
	}
	if req := strings.TrimSpace(markup(t.Requires)); req != "" {
		d.Warnings = append(d.Warnings, "The template says it requires: "+strings.Join(readmeText(req), " "))
	}
	return d
}

func cmp(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// mounts sorts a template's paths into volumes and the media mount.
type mounts struct {
	media    []string
	mediaRW  bool
	names    map[string]bool
	volumes  []Volume
	occupied map[string]bool
}

func (m *mounts) add(d *Details, target, host, mode string, required bool) {
	if !cleanPath(target) || m.occupied[target] {
		return
	}
	if m.occupied == nil {
		m.occupied, m.names = map[string]bool{}, map[string]bool{}
	}
	switch {
	case strings.Contains(host+target, "docker.sock"):
		d.hostPath("needs the Docker socket", cmp(host, target), required)
	case host == "/etc/localtime" || target == "/etc/localtime":
		// TZ covers it
	case host == "/dev/shm":
		m.volume(target, "", true)
	case systemPath.MatchString(host):
		d.hostPath("needs host path "+host, host, required)
	case configFile.MatchString(target) || configFile.MatchString(host):
		d.hostPath("needs config file "+target, cmp(host, target), required)
	case topLevel.MatchString(target):
		d.Warnings = append(d.Warnings, "A volume at "+target+" would hide the image's own files; left out.")
	case shareHost.MatchString(host) && !strings.Contains(host, "/appdata"),
		host == "" && mediaDirs.MatchString(target):
		m.occupied[target] = true
		m.media = append(m.media, target)
		m.mediaRW = m.mediaRW || !strings.HasPrefix(strings.ToLower(mode), "ro")
	default:
		m.volume(target, "5Gi", false)
	}
}

func (m *mounts) volume(target, size string, temp bool) {
	if m.occupied == nil {
		m.occupied, m.names = map[string]bool{}, map[string]bool{}
	}
	name := volumeName(slug(path.Base(target), 28))
	if name == "" {
		name = "data"
	}
	for base, i := name, 2; m.names[name]; i++ {
		name = base + "-" + strconv.Itoa(i)
	}
	m.names[name], m.occupied[target] = true, true
	v := Volume{Name: name, Path: target, Size: size, Temp: temp}
	if temp {
		v.Size = ""
	}
	m.volumes = append(m.volumes, v)
}

// finish places the media share at the paths' common parent (several media folders become subfolders of
// one share) and gives the app the media group so LinuxServer-style images can write it.
func (m *mounts) finish(d *Details, opt Options) {
	d.Spec.Volumes = append(d.Spec.Volumes, m.volumes...)
	if len(m.media) == 0 {
		return
	}
	dir := m.media[0]
	for _, p := range m.media[1:] {
		for dir != "/" && !strings.HasPrefix(p+"/", dir+"/") {
			dir = path.Dir(dir)
		}
	}
	if dir == "/" {
		dir = "/data"
		for i := 2; m.occupied[dir]; i++ {
			dir = "/data" + strconv.Itoa(i)
		}
		d.Warnings = append(d.Warnings, "The template maps "+strings.Join(m.media, ", ")+"; the whole NAS media share is mounted at "+
			dir+" instead. Point the app to folders under "+dir+".")
	}
	d.Spec.Media, d.Spec.MediaPath = "ro", dir
	if m.mediaRW {
		d.Spec.Media = "rw"
	}
	if opt.MediaGID > 0 {
		d.Spec.GID = opt.MediaGID
	}
}

func (d *Details) hostPath(reason, host string, required bool) {
	if required {
		d.Blockers = append(d.Blockers, reason)
	} else {
		d.Warnings = append(d.Warnings, "Optional host path "+host+" left out.")
	}
}
