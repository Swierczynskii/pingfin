//go:build !pprof

package main

// maybeStartPProf is a no-op in default builds; see pprof.go (-tags pprof).
func maybeStartPProf() {}
