package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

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
	cmd := exec.Command(binary, "web", "--host", "127.0.0.1", "--port", fmt.Sprint(port), "--db", dbPath)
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
		resp, err := client.Get(base + "/health")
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
	case <-s.done: //nolint:errcheck
	case <-time.After(5 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.done //nolint:errcheck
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
		resp, err := client.Get(fmt.Sprintf("http://%s/debug/pprof/%s", addr, name))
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

func captureCPUProfile(addr, outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://%s/debug/pprof/profile?seconds=5", addr))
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
	tags := "nethttpomithttp2"
	if withPprof {
		tags = "nethttpomithttp2 pprof"
	}
	args = append(args, "-tags", tags)
	args = append(args, "-ldflags", fmt.Sprintf("-s -w -X main.version=%s", version), "-o", out, "./cmd/pingfin")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmdCtx := exec.CommandContext(ctx, "go", args...)
	cmdCtx.Dir = root
	cmdCtx.Env = append(os.Environ(), "CGO_ENABLED=0")
	cmdCtx.Stdout = os.Stderr
	cmdCtx.Stderr = os.Stderr
	if err := cmdCtx.Run(); err != nil {
		return fmt.Errorf("go build server: %w", err)
	}
	return nil
}
