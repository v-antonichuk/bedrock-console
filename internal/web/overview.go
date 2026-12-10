package web

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/v-antonichuk/bedrock-console/internal/source"
)

const physNIC = `device!~"lo|veth.*|cni.*|flannel.*|docker.*|br-.*|vxlan.*|kube.*"`

// scrubOverdue matches the monthly scrub cadence plus slack.
const scrubOverdue = 35 * 24 * time.Hour

type disk struct {
	Device, Model string
	Healthy       bool
	Temp, Wear    float64 // Wear < 0 when the drive does not report it (HDD)
}

type poolView struct {
	source.Pool
	ScrubWarn string
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data := map[string]any{}
	var errs []string
	fail := func(section string, err error) { errs = append(errs, section+": "+err.Error()) }

	host := map[string]float64{}
	for key, q := range map[string]string{
		"uptime": "node_time_seconds - node_boot_time_seconds", "load1": "node_load1", "load5": "node_load5",
		"load15": "node_load15", "cores": `count(node_cpu_seconds_total{mode="idle"})`,
		"cpu":      `1 - avg(rate(node_cpu_seconds_total{mode="idle"}[5m]))`,
		"memTotal": "node_memory_MemTotal_bytes", "memAvail": "node_memory_MemAvailable_bytes",
		"arc": "node_zfs_arc_size",
	} {
		v, err := s.scalar(ctx, q)
		if err != nil {
			fail("host "+key, err)
			continue
		}
		host[key] = v
	}
	data["Host"] = host

	end := time.Now()
	start := end.Add(-24 * time.Hour)
	charts := []struct {
		Title, Query, Format string
		Max                  float64
	}{
		{"CPU", `1 - avg(rate(node_cpu_seconds_total{mode="idle"}[5m]))`, "pct", 1},
		{"Memory used", "1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes", "pct", 1},
		{"Network in", "sum(rate(node_network_receive_bytes_total{" + physNIC + "}[5m]))", "bytes/s", 0},
		{"Network out", "sum(rate(node_network_transmit_bytes_total{" + physNIC + "}[5m]))", "bytes/s", 0},
	}
	var rendered []any
	for _, c := range charts {
		series, err := s.Prom.Range(ctx, c.Query, start, end, 10*time.Minute)
		var pts []source.Point
		if err != nil {
			fail("chart "+c.Title, err)
		} else if len(series) > 0 {
			pts = series[0].Points
		}
		rendered = append(rendered, chart(c.Title+" (24 h)", pts, c.Max, c.Format))
	}
	data["Charts"] = rendered

	disks, err := s.disks(ctx)
	if err != nil {
		fail("disks", err)
	}
	data["Disks"] = disks

	pools, err := s.ZFS.Pools(ctx)
	if err != nil {
		fail("pools", err)
	}
	var pv []poolView
	for _, p := range pools {
		v := poolView{Pool: p}
		switch {
		case p.Scan == "":
			v.ScrubWarn = "never scrubbed"
		case !p.LastScrub.IsZero() && time.Since(p.LastScrub) > scrubOverdue:
			v.ScrubWarn = "scrub overdue"
		}
		pv = append(pv, v)
	}
	data["Pools"] = pv

	if down, err := s.Prom.Query(ctx, "up == 0"); err != nil {
		fail("targets", err)
	} else {
		var jobs []string
		for _, d := range down {
			jobs = append(jobs, d.Labels["job"])
		}
		data["TargetsDown"] = jobs
	}
	if states, err := s.Prom.Query(ctx, "engine_daemon_container_states_containers"); err != nil {
		fail("docker", err)
	} else {
		docker := map[string]float64{}
		for _, st := range states {
			docker[st.Labels["state"]] = st.Value
		}
		data["Docker"] = docker
	}
	if s.Kube != nil {
		sum, err := s.clusterSummary(ctx)
		if err != nil {
			fail("cluster", err)
		}
		data["Cluster"] = sum
	}
	for _, e := range errs {
		s.Log.Warn("overview", "err", e)
	}
	data["Errors"] = errs
	s.render(w, r, "overview", http.StatusOK, data)
}

// scalar returns the single value of an instant query; an empty result is an error, never a silent zero.
func (s *Server) scalar(ctx context.Context, q string) (float64, error) {
	res, err := s.Prom.Query(ctx, q)
	if err != nil {
		return 0, err
	}
	if len(res) == 0 {
		return 0, fmt.Errorf("no data for %s", q)
	}
	return res[0].Value, nil
}

func (s *Server) disks(ctx context.Context) ([]disk, error) {
	byDev := map[string]*disk{}
	get := func(dev string) *disk {
		if byDev[dev] == nil {
			byDev[dev] = &disk{Device: dev, Wear: -1}
		}
		return byDev[dev]
	}
	info, err := s.Prom.Query(ctx, "smartctl_device")
	if err != nil {
		return nil, err
	}
	if len(info) == 0 {
		return nil, fmt.Errorf("smartctl_exporter reports no devices")
	}
	for _, i := range info {
		get(i.Labels["device"]).Model = i.Labels["model_name"]
	}
	for q, set := range map[string]func(*disk, float64){
		"smartctl_device_smart_status":                            func(d *disk, v float64) { d.Healthy = v == 1 },
		`smartctl_device_temperature{temperature_type="current"}`: func(d *disk, v float64) { d.Temp = v },
		"smartctl_device_percentage_used":                         func(d *disk, v float64) { d.Wear = v },
	} {
		res, err := s.Prom.Query(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, x := range res {
			set(get(x.Labels["device"]), x.Value)
		}
	}
	out := make([]disk, 0, len(byDev))
	for _, d := range byDev {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Device < out[j].Device })
	return out, nil
}
