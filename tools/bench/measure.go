package main

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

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
	resp, err := client.Get(url)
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
