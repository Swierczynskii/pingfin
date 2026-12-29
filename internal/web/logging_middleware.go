package web

import (
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

type loggingResponseWriter struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (r *loggingResponseWriter) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status = code
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *loggingResponseWriter) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

func (r *loggingResponseWriter) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func isNoisyHTTPPath(path string) bool {
	return path == "/health" || strings.HasPrefix(path, "/static/")
}

func LoggingMiddleware(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log := logger
		if log == nil {
			log = slog.Default()
		}
		start := time.Now()
		rw := &loggingResponseWriter{ResponseWriter: w, status: http.StatusOK}
		htmx := IsHtmxRequest(r)

		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				status := rw.status
				if !rw.wroteHeader {
					status = http.StatusInternalServerError
				}
				durationMs := float64(time.Since(start).Microseconds()) / 1000.0
				log.Error("http panic recovered",
					"method", r.Method,
					"path", r.URL.Path,
					"status", status,
					"htmx", htmx,
					"duration_ms", durationMs,
					"panic", fmt.Sprint(rec),
					"stack", string(debug.Stack()),
				)
				if !rw.wroteHeader {
					http.Error(rw, "Internal Server Error", http.StatusInternalServerError)
				}
			}
		}()

		next.ServeHTTP(rw, r)

		durationMs := float64(time.Since(start).Microseconds()) / 1000.0
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", rw.status,
			"bytes", rw.bytes,
			"duration_ms", durationMs,
			"htmx", htmx,
		}
		switch {
		case rw.status >= http.StatusInternalServerError:
			log.Error("http request failed", attrs...)
		case isNoisyHTTPPath(r.URL.Path):
			log.Debug("http request", attrs...)
		case rw.status >= http.StatusBadRequest:
			log.Warn("http request", attrs...)
		default:
			log.Info("http request", attrs...)
		}
	})
}
