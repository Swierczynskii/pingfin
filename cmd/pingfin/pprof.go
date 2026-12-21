//go:build pprof

package main

import (
	"fmt"
	"net/http"
	_ "net/http/pprof" // registers /debug/pprof handlers on DefaultServeMux
	"os"
)

// maybeStartPProf starts a loopback pprof server when PINGFIN_PPROF is
// set (e.g. PINGFIN_PPROF=127.0.0.1:6060). Only compiled in with
// `-tags pprof` (used by tools/bench --pprof); the default release
// binary carries no pprof handlers.
func maybeStartPProf() {
	addr := os.Getenv("PINGFIN_PPROF")
	if addr == "" {
		return
	}
	go func() {
		fmt.Fprintf(os.Stderr, "pingfin: pprof listening on http://%s/debug/pprof/\n", addr)
		_ = http.ListenAndServe(addr, nil) //nolint:gosec // opt-in loopback profiling only
	}()
}
