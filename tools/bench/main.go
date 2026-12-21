package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pingfin/internal/sqlutil"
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

	fixtureDB := filepath.Join(tmp, "fixture.db")
	if o.fixture == "golden" {
		src := filepath.Join(root, "testdata", "golden", "fixture.db")
		if err := sqlutil.CopyFile(src, fixtureDB); err != nil {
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

	coldRuns := make([]float64, 0, o.coldRuns)
	for i := 0; i < o.coldRuns; i++ {
		dbCopy := filepath.Join(tmp, fmt.Sprintf("cold-%d.db", i))
		if err := sqlutil.CopyFile(fixtureDB, dbCopy); err != nil {
			return err
		}
		srv, dur, err := startServer(binary, dbCopy, pprofAddr)
		if err != nil {
			return fmt.Errorf("cold start run %d: %w", i, err)
		}
		coldRuns = append(coldRuns, float64(dur.Microseconds())/1000.0)
		srv.stop()
		_ = os.Remove(dbCopy)
		sqlutil.CleanupSQLiteSidecars(dbCopy)
	}
	mn, mx := minMax(coldRuns)
	rep.ColdStart = coldStart{Runs: coldRuns, MinMs: mn, MedianMs: median(coldRuns), MaxMs: mx}

	mainDB := filepath.Join(tmp, "server.db")
	if err := sqlutil.CopyFile(fixtureDB, mainDB); err != nil {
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

	cpuProfDone := make(chan error, 1)
	if o.pprof {
		go func() { cpuProfDone <- captureCPUProfile(pprofAddr, o.pprofOut) }()
	}

	client := newHTTPClient()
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
