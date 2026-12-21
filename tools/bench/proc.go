package main

import (
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
)

// clkTCK is USER_HZ on Linux x86_64/arm64 (see getconf CLK_TCK).
const clkTCK = 100.0

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// readVmRSSKiB returns VmRSS (KiB) from /proc/<pid>/status.
func readVmRSSKiB(pid int) (int64, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				return strconv.ParseInt(fields[1], 10, 64)
			}
		}
	}
	return 0, fmt.Errorf("VmRSS not found for pid %d", pid)
}

// procCPUSeconds returns user+sys+child? No: utime+stime (fields 14+15)
// in seconds for pid. Children (fields 16+17) are excluded so a bench
// server spawning no subprocesses reports only its own CPU.
func readProcCPU(pid int) (userSec, sysSec float64, err error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0, err
	}
	u, s, err := parseProcStat(string(data))
	return float64(u) / clkTCK, float64(s) / clkTCK, err
}

// parseProcStat parses /proc/<pid>/stat contents and returns utime and
// stime in clock ticks. Field 2 (comm) may contain spaces/parens, so
// fields after the last ')' start at field 3 (state).
func parseProcStat(s string) (utimeTicks, stimeTicks int64, err error) {
	idx := strings.LastIndex(s, ")")
	if idx < 0 || idx+1 >= len(s) {
		return 0, 0, fmt.Errorf("malformed /proc stat: %q", s)
	}
	rest := strings.Fields(strings.TrimSpace(s[idx+1:]))
	// rest[0] is field 3; field 14 (utime) is rest[11], field 15 rest[12].
	if len(rest) < 13 {
		return 0, 0, fmt.Errorf("short /proc stat: %d fields", len(rest))
	}
	utimeTicks, err = strconv.ParseInt(rest[11], 10, 64)
	if err != nil {
		return 0, 0, err
	}
	stimeTicks, err = strconv.ParseInt(rest[12], 10, 64)
	return utimeTicks, stimeTicks, err
}

// parseSmapsRollup parses /proc/<pid>/smaps_rollup into KiB per key.
func parseSmapsRollup(s string) map[string]int64 {
	out := map[string]int64{}
	for _, line := range strings.Split(s, "\n") {
		if !strings.Contains(line, ":") {
			continue
		}
		key, rest, _ := strings.Cut(line, ":")
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		if v, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
			out[strings.TrimSpace(key)] = v
		}
	}
	return out
}

func readSmapsRollup(pid int) (map[string]int64, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", pid))
	if err != nil {
		return nil, err
	}
	return parseSmapsRollup(string(data)), nil
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if p <= 0 {
		return sorted[0]
	}
	rank := int((p / 100 * float64(len(sorted))) + 0.999999)
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

func sortedCopy(v []float64) []float64 {
	out := make([]float64, len(v))
	copy(out, v)
	sort.Float64s(out)
	return out
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(len(v))
}

func median(v []float64) float64 {
	s := sortedCopy(v)
	if len(s) == 0 {
		return 0
	}
	return percentile(s, 50)
}

func minMax(v []float64) (float64, float64) {
	if len(v) == 0 {
		return 0, 0
	}
	s := sortedCopy(v)
	return s[0], s[len(s)-1]
}

func kibToMiB(kib int64) float64 { return float64(kib) / 1024.0 }
