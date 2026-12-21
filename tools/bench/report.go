package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type coldStart struct {
	Runs     []float64 `json:"runs_ms"`
	MinMs    float64   `json:"min_ms"`
	MedianMs float64   `json:"median_ms"`
	MaxMs    float64   `json:"max_ms"`
}

type memSample struct {
	VmRSSMiB        float64 `json:"vmrss_mib,omitempty"`
	RssMiB          float64 `json:"rss_mib,omitempty"`
	PssMiB          float64 `json:"pss_mib,omitempty"`
	PrivateDirtyMiB float64 `json:"private_dirty_mib,omitempty"`
	AnonymousMiB    float64 `json:"anonymous_mib,omitempty"`
}

type routeResult struct {
	Route        string  `json:"route"`
	Mode         string  `json:"mode"`
	Requests     int     `json:"requests"`
	Errors       int     `json:"errors"`
	P50Ms        float64 `json:"p50_ms"`
	P95Ms        float64 `json:"p95_ms"`
	P99Ms        float64 `json:"p99_ms"`
	MaxMs        float64 `json:"max_ms"`
	MeanMs       float64 `json:"mean_ms"`
	CPUMsPerReq  float64 `json:"cpu_ms_per_req"`
	UserMsPerReq float64 `json:"user_cpu_ms_per_req"`
	SysMsPerReq  float64 `json:"sys_cpu_ms_per_req"`
}

type report struct {
	GeneratedAt      string        `json:"generated_at"`
	ServerVersion    string        `json:"server_version,omitempty"`
	Fixture          string        `json:"fixture"`
	FixtureBytes     int64         `json:"fixture_db_bytes"`
	GoVersion        string        `json:"go_version"`
	Platform         string        `json:"platform"`
	BinaryBytes      int64         `json:"binary_size_bytes"`
	BinaryMiB        float64       `json:"binary_size_mib"`
	ColdStart        coldStart     `json:"cold_start"`
	Idle             memSample     `json:"idle"`
	IdleCPUPercent   *float64      `json:"idle_cpu_percent"`
	IdleCPUWindowSec float64       `json:"idle_cpu_window_sec,omitempty"`
	PeakRSSMiB       float64       `json:"peak_rss_mib"`
	PostLoad         memSample     `json:"post_load"`
	Routes           []routeResult `json:"routes"`
	Notes            string        `json:"notes,omitempty"`
}

func loadReport(path string) (report, error) {
	var rep report
	data, err := os.ReadFile(path)
	if err != nil {
		return rep, err
	}
	if err := json.Unmarshal(data, &rep); err != nil {
		return rep, err
	}
	return rep, nil
}

func renderMarkdown(rep report) string {
	var b strings.Builder
	b.WriteString("# PingFin benchmark\n\n")
	fmt.Fprintf(&b, "- Generated: %s\n- Server version: %s\n- Fixture: `%s` (%d bytes)\n- Go: %s (%s)\n\n",
		rep.GeneratedAt, rep.ServerVersion, rep.Fixture, rep.FixtureBytes, rep.GoVersion, rep.Platform)
	idleCPU := "n/a (not measured)"
	if rep.IdleCPUPercent != nil {
		idleCPU = fmt.Sprintf("%.3f%% (%.1fs window)", *rep.IdleCPUPercent, rep.IdleCPUWindowSec)
	}
	fmt.Fprintf(&b, "| Metric | Value |\n|---|---:|\n")
	fmt.Fprintf(&b, "| Cold start median (min–max) | %.3f ms (%.3f–%.3f ms) |\n", rep.ColdStart.MedianMs, rep.ColdStart.MinMs, rep.ColdStart.MaxMs)
	fmt.Fprintf(&b, "| Idle RSS (VmRSS / Pss / Anonymous) | %.2f / %.2f / %.2f MiB |\n", rep.Idle.VmRSSMiB, rep.Idle.PssMiB, rep.Idle.AnonymousMiB)
	fmt.Fprintf(&b, "| Idle CPU | %s |\n", idleCPU)
	fmt.Fprintf(&b, "| Peak RSS under load | %.2f MiB |\n", rep.PeakRSSMiB)
	fmt.Fprintf(&b, "| Post-load RSS (VmRSS / Anonymous) | %.2f / %.2f MiB |\n", rep.PostLoad.VmRSSMiB, rep.PostLoad.AnonymousMiB)
	fmt.Fprintf(&b, "| Stripped binary size | %.2f MiB (%d bytes) |\n\n", rep.BinaryMiB, rep.BinaryBytes)
	b.WriteString("| Route | Mode | Req | Errors | p50 ms | p95 ms | p99 ms | Max ms | Mean ms | CPU ms/req |\n")
	b.WriteString("|---|---|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, r := range rep.Routes {
		fmt.Fprintf(&b, "| `%s` | %s | %d | %d | %.3f | %.3f | %.3f | %.3f | %.3f | %.3f |\n",
			r.Route, r.Mode, r.Requests, r.Errors, r.P50Ms, r.P95Ms, r.P99Ms, r.MaxMs, r.MeanMs, r.CPUMsPerReq)
	}
	if rep.Notes != "" {
		fmt.Fprintf(&b, "\nNotes: %s\n", rep.Notes)
	}
	return b.String()
}

func pctDelta(base, cur float64) string {
	if base == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%+.1f%%", (cur-base)/base*100)
}

func renderComparison(base, cur report) string {
	var b strings.Builder
	b.WriteString("\n## Comparison vs baseline\n\n")
	b.WriteString("| Metric | Baseline | Current | Delta |\n|---|---:|---:|---:|\n")
	row := func(name string, bv, cv float64) {
		fmt.Fprintf(&b, "| %s | %.3f | %.3f | %s |\n", name, bv, cv, pctDelta(bv, cv))
	}
	row("Cold start median ms", base.ColdStart.MedianMs, cur.ColdStart.MedianMs)
	row("Idle RSS MiB", base.Idle.VmRSSMiB, cur.Idle.VmRSSMiB)
	row("Peak RSS MiB", base.PeakRSSMiB, cur.PeakRSSMiB)
	row("Binary MiB", base.BinaryMiB, cur.BinaryMiB)
	if base.IdleCPUPercent != nil && cur.IdleCPUPercent != nil {
		row("Idle CPU %", *base.IdleCPUPercent, *cur.IdleCPUPercent)
	} else if cur.IdleCPUPercent != nil {
		fmt.Fprintf(&b, "| Idle CPU %% | n/a (baseline) | %.3f | n/a |\n", *cur.IdleCPUPercent)
	} else {
		b.WriteString("| Idle CPU % | n/a | n/a | n/a |\n")
	}
	baseByKey := map[string]routeResult{}
	for _, r := range base.Routes {
		baseByKey[r.Route+"|"+r.Mode] = r
	}
	for _, r := range cur.Routes {
		if bv, ok := baseByKey[r.Route+"|"+r.Mode]; ok {
			fmt.Fprintf(&b, "| p95 %s (%s) | %.3f ms | %.3f ms | %s |\n", r.Route, r.Mode, bv.P95Ms, r.P95Ms, pctDelta(bv.P95Ms, r.P95Ms))
			fmt.Fprintf(&b, "| p99 %s (%s) | %.3f ms | %.3f ms | %s |\n", r.Route, r.Mode, bv.P99Ms, r.P99Ms, pctDelta(bv.P99Ms, r.P99Ms))
			if bv.CPUMsPerReq != 0 {
				fmt.Fprintf(&b, "| CPU/req %s (%s) | %.3f ms | %.3f ms | %s |\n", r.Route, r.Mode, bv.CPUMsPerReq, r.CPUMsPerReq, pctDelta(bv.CPUMsPerReq, r.CPUMsPerReq))
			}
		}
	}
	return b.String()
}
