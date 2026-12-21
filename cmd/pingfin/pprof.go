//go:build pprof

package main

import (
	"fmt"
	"net/http"
	_ "net/http/pprof"
	"os"
)

func maybeStartPProf() {
	addr := os.Getenv("PINGFIN_PPROF")
	if addr == "" {
		return
	}
	go func() {
		fmt.Fprintf(os.Stderr, "pingfin: pprof listening on http://%s/debug/pprof/\n", addr)
		_ = http.ListenAndServe(addr, nil) //nolint:gosec
	}()
}
