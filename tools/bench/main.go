// Command bench is the repeatable PingFin benchmark harness.
//
// It builds the stripped server binary, starts it against a copy of the
// golden fixture (or a generated scaled fixture), and measures cold
// start, idle/peak RSS, idle/load CPU, per-route p50/p95/p99 latency
// (single keep-alive and 4-way concurrent), and binary size. Output is
// a Markdown table plus JSON on stdout, optionally written to files.
// --compare <baseline.json> prints deltas against a previous Go run or
// the Python v0.1.6 baseline. --pprof rebuilds the server with the
// `pprof` build tag and captures heap/goroutine/CPU profiles.
//
// Usage: mise run bench -- [--fixture golden|scaled] [--requests N]
//
//	[--compare baseline.json]
//	[--json-out path] [--md-out path] [--pprof] [--binary path]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var benchRoutes = []string{
	"/",
	"/investments",
	"/bonds",
	"/dashboard/history.json",
	"/investments/performance.json",
	"/bonds/portfolio-series.json",
	"/health",
}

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
	Mode         string  `json:"mode"` // single | concurrent4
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
	IdleCPUPercent   *float64      `json:"idle_cpu_percent"` // null when unknown (e.g. Python baseline)
	IdleCPUWindowSec float64       `json:"idle_cpu_window_sec,omitempty"`
	PeakRSSMiB       float64       `json:"peak_rss_mib"`
	PostLoad         memSample     `json:"post_load"`
	Routes           []routeResult `json:"routes"`
	Notes            string        `json:"notes,omitempty"`
}

type options struct {
	fixture     string
	requests    int
	concurrency int
	coldRuns    int
	idleSecs    float64
	settleSecs  float64
	warmup      int
	compare     string
	jsonOut     string
	mdOut       string
	binary      string
	pprof       bool
	pprofOut    string
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	var o options
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.StringVar(&o.fixture, "fixture", "golden", "golden|scaled")
	fs.IntVar(&o.requests, "requests", 500, "measured requests per route/mode")
	fs.IntVar(&o.concurrency, "concurrency", 4, "concurrent workers")
	fs.IntVar(&o.coldRuns, "cold-runs", 5, "cold start runs")
	fs.Float64Var(&o.idleSecs, "idle-seconds", 5, "idle CPU sampling window")
	fs.Float64Var(&o.settleSecs, "settle-seconds", 2, "settle time before idle sampling")
	fs.IntVar(&o.warmup, "warmup", 50, "warmup requests per route")
	fs.StringVar(&o.compare, "compare", "", "baseline JSON to compare against")
	fs.StringVar(&o.jsonOut, "json-out", "", "write JSON report to path")
	fs.StringVar(&o.mdOut, "md-out", "", "write Markdown report to path")
	fs.StringVar(&o.binary, "binary", "", "prebuilt pingfin binary (skips go build)")
	fs.BoolVar(&o.pprof, "pprof", false, "rebuild server with -tags pprof and capture profiles")
	fs.StringVar(&o.pprofOut, "pprof-out", "bench-pprof", "directory for pprof captures")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(fs.Output(), "Usage: bench [--fixture golden|scaled] [--requests N] [--compare baseline.json] [--pprof]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if o.fixture != "golden" && o.fixture != "scaled" {
		return fmt.Errorf("--fixture must be golden or scaled (got %q)", o.fixture)
	}
	if o.requests < 1 || o.coldRuns < 1 || o.concurrency < 1 {
		return fmt.Errorf("--requests/--cold-runs/--concurrency must be >= 1")
	}

	tmp, err := os.MkdirTemp("", "pingfin-bench-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	root, err := repoRoot()
	if err != nil {
		return err
	}

	// Build stripped server binary (same flags as mise build).
	binary := o.binary
	var binSize int64
	if binary == "" {
		binary = filepath.Join(tmp, "pingfin-bench")
		if err := buildServer(root, binary, o.pprof); err != nil {
			return err
		}
	}
	if st, err := os.Stat(binary); err == nil {
		binSize = st.Size()
	} else {
		return fmt.Errorf("stat binary: %w", err)
	}
	version := serverVersion(root)

	// Fixture DB (never mutates testdata/golden/fixture.db).
	fixtureDB := filepath.Join(tmp, "fixture.db")
	if o.fixture == "golden" {
		src := filepath.Join(root, "testdata", "golden", "fixture.db")
		if err := copyFile(src, fixtureDB); err != nil {
			return fmt.Errorf("copy golden fixture: %w", err)
		}
	} else if err := generateScaledFixture(fixtureDB, defaultScaledParams()); err != nil {
		return fmt.Errorf("generate scaled fixture: %w", err)
	}
	var fixtureBytes int64
	if st, err := os.Stat(fixtureDB); err == nil {
		fixtureBytes = st.Size()
	}

	rep := report{
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		ServerVersion: version,
		Fixture:       o.fixture,
		FixtureBytes:  fixtureBytes,
		GoVersion:     runtime.Version(),
		Platform:      runtime.GOOS + "/" + runtime.GOARCH,
		BinaryBytes:   binSize,
		BinaryMiB:     float64(binSize) / 1024 / 1024,
	}

	pprofAddr := ""
	var pprofPort int
	if o.pprof {
		if pprofPort, err = freePort(); err != nil {
			return err
		}
		pprofAddr = fmt.Sprintf("127.0.0.1:%d", pprofPort)
	}

	// Cold start: N fresh processes, launch -> first /health 200 (1ms poll).
	coldRuns := make([]float64, 0, o.coldRuns)
	for i := 0; i < o.coldRuns; i++ {
		dbCopy := filepath.Join(tmp, fmt.Sprintf("cold-%d.db", i))
		if err := copyFile(fixtureDB, dbCopy); err != nil {
			return err
		}
		srv, dur, err := startServer(binary, dbCopy, pprofAddr)
		if err != nil {
			return fmt.Errorf("cold start run %d: %w", i, err)
		}
		coldRuns = append(coldRuns, float64(dur.Microseconds())/1000.0)
		srv.stop()
		removeDBSidecars(dbCopy)
	}
	mn, mx := minMax(coldRuns)
	rep.ColdStart = coldStart{Runs: coldRuns, MinMs: mn, MedianMs: median(coldRuns), MaxMs: mx}

	// Main server for idle + load measurement.
	mainDB := filepath.Join(tmp, "server.db")
	if err := copyFile(fixtureDB, mainDB); err != nil {
		return err
	}
	srv, _, err := startServer(binary, mainDB, pprofAddr)
	if err != nil {
		return fmt.Errorf("main server: %w", err)
	}
	defer srv.stop()
	pid := srv.cmd.Process.Pid

	if o.settleSecs > 0 {
		time.Sleep(time.Duration(o.settleSecs * float64(time.Second)))
	}
	rep.Idle = sampleMem(pid)
	// Idle CPU over a window: 100 * (utime+stime delta)/(CLK_TCK*wall).
	if u0, s0, err0 := readProcCPU(pid); err0 == nil {
		wall0 := time.Now()
		time.Sleep(time.Duration(o.idleSecs * float64(time.Second)))
		wall := time.Since(wall0).Seconds()
		if u1, s1, err1 := readProcCPU(pid); err1 == nil && wall > 0 {
			cpu := 100 * ((u1 + s1) - (u0 + s0)) / wall
			rep.IdleCPUPercent = &cpu
			rep.IdleCPUWindowSec = wall
		}
	}

	// Peak RSS poller (2ms) during load.
	var peakKiB atomic.Int64
	stopPoll := make(chan struct{})
	var pollWG sync.WaitGroup
	pollWG.Add(1)
	go func() {
		defer pollWG.Done()
		for {
			select {
			case <-stopPoll:
				return
			default:
			}
			if v, err := readVmRSSKiB(pid); err == nil {
				for {
					cur := peakKiB.Load()
					if v <= cur || peakKiB.CompareAndSwap(cur, v) {
						break
					}
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()

	// CPU profile sampled during load (5s window started before warmup).
	cpuProfDone := make(chan error, 1)
	if o.pprof {
		go func() { cpuProfDone <- captureCPUProfile(pprofAddr, o.pprofOut) }()
	}

	client := newHTTPClient()
	// Warmup (per route, single keep-alive).
	for _, route := range benchRoutes {
		for i := 0; i < o.warmup; i++ {
			_, _ = doGET(client, srv.base+route)
		}
	}
	for _, route := range benchRoutes {
		rep.Routes = append(rep.Routes, measureRoute(client, srv.base+route, route, "single", o.requests, pid))
	}
	if o.concurrency > 1 {
		for _, route := range benchRoutes {
			rep.Routes = append(rep.Routes, measureRouteConcurrent(client, srv.base+route, route, o.requests, o.concurrency, pid))
		}
	}
	close(stopPoll)
	pollWG.Wait()
	if o.pprof {
		if err := <-cpuProfDone; err != nil {
			fmt.Fprintf(os.Stderr, "bench: cpu pprof capture: %v\n", err)
		}
	}
	rep.PeakRSSMiB = kibToMiB(peakKiB.Load())
	if rep.PeakRSSMiB == 0 {
		rep.PeakRSSMiB = rep.Idle.VmRSSMiB
	}

	if o.settleSecs > 0 {
		time.Sleep(time.Duration(o.settleSecs * float64(time.Second)))
	}
	rep.PostLoad = sampleMem(pid)

	if o.pprof {
		if err := capturePprof(pprofAddr, o.pprofOut); err != nil {
			fmt.Fprintf(os.Stderr, "bench: pprof capture: %v\n", err)
		} else {
			rep.Notes = strings.TrimSpace(rep.Notes + " pprof captured to " + o.pprofOut + "; profiles via PINGFIN_PPROF=" + pprofAddr + " on -tags pprof builds.")
		}
	}

	md := renderMarkdown(rep)
	fmt.Print(md)
	jsonBytes, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	fmt.Printf("\n```json\n%s\n```\n", jsonBytes)
	if o.jsonOut != "" {
		if err := os.WriteFile(o.jsonOut, append(jsonBytes, '\n'), 0o644); err != nil {
			return fmt.Errorf("write json-out: %w", err)
		}
	}
	if o.mdOut != "" {
		if err := os.WriteFile(o.mdOut, []byte(md), 0o644); err != nil {
			return fmt.Errorf("write md-out: %w", err)
		}
	}
	if o.compare != "" {
		base, err := loadReport(o.compare)
		if err != nil {
			return fmt.Errorf("load compare baseline: %w", err)
		}
		fmt.Print(renderComparison(base, rep))
	}
	return nil
}

func newHTTPClient() *http.Client {
	tr := &http.Transport{
		MaxIdleConns:        10,
		MaxIdleConnsPerHost: 10,
		DisableKeepAlives:   false,
	}
	return &http.Client{Transport: tr, Timeout: 30 * time.Second}
}

func doGET(client *http.Client, url string) (time.Duration, error) {
	start := time.Now()
	resp, err := client.Get(url) //nolint:gosec // bench targets loopback only
	dur := time.Since(start)
	if err != nil {
		return dur, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return dur, fmt.Errorf("status %d", resp.StatusCode)
	}
	return dur, nil
}

func cpuDeltaMs(pid int, beforeU, beforeS float64) (total, user, sys float64) {
	u, s, err := readProcCPU(pid)
	if err != nil {
		return 0, 0, 0
	}
	user = (u - beforeU) * 1000
	sys = (s - beforeS) * 1000
	return user + sys, user, sys
}

func measureRoute(client *http.Client, url, route, mode string, n, pid int) routeResult {
	u0, s0, _ := readProcCPU(pid)
	durs := make([]float64, 0, n)
	errs := 0
	for i := 0; i < n; i++ {
		d, err := doGET(client, url)
		durs = append(durs, float64(d.Microseconds())/1000.0)
		if err != nil {
			errs++
		}
	}
	totalCPU, uMs, sMs := cpuDeltaMs(pid, u0, s0)
	sort.Float64s(durs)
	return routeResult{
		Route: route, Mode: mode, Requests: n, Errors: errs,
		P50Ms: percentile(durs, 50), P95Ms: percentile(durs, 95), P99Ms: percentile(durs, 99),
		MaxMs: percentile(durs, 100), MeanMs: mean(durs),
		CPUMsPerReq: totalCPU / float64(n), UserMsPerReq: uMs / float64(n), SysMsPerReq: sMs / float64(n),
	}
}

func measureRouteConcurrent(client *http.Client, url, route string, n, workers, pid int) routeResult {
	u0, s0, _ := readProcCPU(pid)
	dursCh := make(chan float64, n)
	var errs atomic.Int64
	var wg sync.WaitGroup
	per := n / workers
	rem := n % workers
	for w := 0; w < workers; w++ {
		count := per
		if w < rem {
			count++
		}
		wg.Add(1)
		go func(count int) {
			defer wg.Done()
			for i := 0; i < count; i++ {
				d, err := doGET(client, url)
				if err != nil {
					errs.Add(1)
				}
				dursCh <- float64(d.Microseconds()) / 1000.0
			}
		}(count)
	}
	wg.Wait()
	close(dursCh)
	durs := make([]float64, 0, n)
	for d := range dursCh {
		durs = append(durs, d)
	}
	totalCPU, uMs, sMs := cpuDeltaMs(pid, u0, s0)
	sort.Float64s(durs)
	got := len(durs)
	if got == 0 {
		got = 1
	}
	return routeResult{
		Route: route, Mode: fmt.Sprintf("concurrent%d", workers), Requests: n, Errors: int(errs.Load()),
		P50Ms: percentile(durs, 50), P95Ms: percentile(durs, 95), P99Ms: percentile(durs, 99),
		MaxMs: percentile(durs, 100), MeanMs: mean(durs),
		CPUMsPerReq: totalCPU / float64(got), UserMsPerReq: uMs / float64(got), SysMsPerReq: sMs / float64(got),
	}
}

func sampleMem(pid int) memSample {
	var out memSample
	if v, err := readVmRSSKiB(pid); err == nil {
		out.VmRSSMiB = kibToMiB(v)
		out.RssMiB = out.VmRSSMiB
	}
	if m, err := readSmapsRollup(pid); err == nil {
		if v, ok := m["Rss"]; ok {
			out.RssMiB = kibToMiB(v)
		}
		if v, ok := m["Pss"]; ok {
			out.PssMiB = kibToMiB(v)
		}
		if v, ok := m["Private_Dirty"]; ok {
			out.PrivateDirtyMiB = kibToMiB(v)
		}
		if v, ok := m["Anonymous"]; ok {
			out.AnonymousMiB = kibToMiB(v)
		}
	}
	return out
}

// --- server lifecycle ---

type server struct {
	cmd  *exec.Cmd
	base string
	done chan error
	logf *os.File
}

func startServer(binary, dbPath, pprofAddr string) (*server, time.Duration, error) {
	port, err := freePort()
	if err != nil {
		return nil, 0, err
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	logf, err := os.CreateTemp("", "pingfin-bench-server-*.log")
	if err != nil {
		return nil, 0, err
	}
	cmd := exec.Command(binary, "web", "--host", "127.0.0.1", "--port", fmt.Sprint(port), "--db", dbPath) //nolint:gosec // bench-built binary, loopback only
	cmd.Stdout = logf
	cmd.Stderr = logf
	env := os.Environ()
	if pprofAddr != "" {
		env = append(env, "PINGFIN_PPROF="+pprofAddr)
	}
	cmd.Env = env
	start := time.Now()
	if err := cmd.Start(); err != nil {
		_ = logf.Close()
		return nil, 0, err
	}
	srv := &server{cmd: cmd, base: base, done: make(chan error, 1), logf: logf}
	go func() { srv.done <- cmd.Wait() }()

	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case werr := <-srv.done:
			return nil, 0, fmt.Errorf("server exited early: %v (log: %s)", werr, srv.logTail())
		default:
		}
		resp, err := client.Get(base + "/health") //nolint:gosec // loopback bench server
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return srv, time.Since(start), nil
			}
		}
		time.Sleep(1 * time.Millisecond)
	}
	srv.stop()
	return nil, 0, fmt.Errorf("server did not answer /health within 15s (log: %s)", srv.logTail())
}

func (s *server) stop() {
	if s.cmd == nil || s.cmd.Process == nil {
		return
	}
	_ = s.cmd.Process.Signal(os.Interrupt)
	select {
	case <-s.done: //nolint:errcheck // wait completion only
	case <-time.After(5 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.done //nolint:errcheck // wait completion only
	}
	if s.logf != nil {
		_ = s.logf.Close()
	}
}

func (s *server) logTail() string {
	if s.logf == nil {
		return ""
	}
	data, err := os.ReadFile(s.logf.Name())
	if err != nil {
		return ""
	}
	str := strings.TrimSpace(string(data))
	if len(str) > 2000 {
		str = str[len(str)-2000:]
	}
	return str
}

func capturePprof(addr, outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	for _, name := range []string{"heap", "goroutine"} {
		resp, err := client.Get(fmt.Sprintf("http://%s/debug/pprof/%s", addr, name)) //nolint:gosec // loopback pprof
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("pprof %s: status %d", name, resp.StatusCode)
		}
		if err := os.WriteFile(filepath.Join(outDir, name+".pprof"), body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// captureCPUProfile fetches a 5s CPU profile; run concurrently with load.
func captureCPUProfile(addr, outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://%s/debug/pprof/profile?seconds=5", addr)) //nolint:gosec // loopback pprof
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("cpu profile: status %d", resp.StatusCode)
	}
	return os.WriteFile(filepath.Join(outDir, "cpu.pprof"), body, 0o644)
}

// --- build / files ---

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		gomod := filepath.Join(dir, "go.mod")
		if data, err := os.ReadFile(gomod); err == nil && strings.Contains(string(data), "module pingfin") {
			if st, err := os.Stat(filepath.Join(dir, "cmd", "pingfin")); err == nil && st.IsDir() {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not find pingfin repo root (go.mod) from %s", dir)
		}
		dir = parent
	}
}

func serverVersion(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "cmd", "pingfin", "main.go"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "var version") && strings.Contains(line, "\"") {
			parts := strings.Split(line, "\"")
			if len(parts) >= 2 {
				return parts[1]
			}
		}
	}
	return ""
}

func buildServer(root, out string, withPprof bool) error {
	version := serverVersion(root)
	args := []string{"build", "-trimpath"}
	// Keep in sync with the mise build tasks: release binaries omit the
	// bundled HTTP/2 implementation (pin-gtag). The --pprof tag combines.
	tags := "nethttpomithttp2"
	if withPprof {
		tags = "nethttpomithttp2 pprof"
	}
	args = append(args, "-tags", tags)
	args = append(args, "-ldflags", fmt.Sprintf("-s -w -X main.version=%s", version), "-o", out, "./cmd/pingfin")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmdCtx := exec.CommandContext(ctx, "go", args...) //nolint:gosec // fixed args, repo-local build
	cmdCtx.Dir = root
	cmdCtx.Env = append(os.Environ(), "CGO_ENABLED=0")
	cmdCtx.Stdout = os.Stderr
	cmdCtx.Stderr = os.Stderr
	if err := cmdCtx.Run(); err != nil {
		return fmt.Errorf("go build server: %w", err)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // bench-internal paths
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func removeDBSidecars(dbPath string) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(dbPath + suffix)
	}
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

// --- rendering ---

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
