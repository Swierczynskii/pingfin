// UiLanguage and EtlWriteGuard middleware (ports of web/i18n.py
// UiLanguageMiddleware and web/write_guard.py), in the execution order
// SameOrigin -> UiLanguage -> EtlWriteGuard (app.py:85-97).
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/etl"
)

var mutatingMethods = map[string]bool{
	http.MethodPost:   true,
	http.MethodPut:    true,
	http.MethodPatch:  true,
	http.MethodDelete: true,
}

// IsHtmxRequest reports whether the request was initiated by HTMX.
func IsHtmxRequest(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true")
}

// UILanguageFunc resolves the UI language (normalized "en"/"pl").
type UILanguageFunc func(ctx context.Context) string

// defaultUILanguageFunc mirrors get_ui_language(db_path): read-only DB
// lookup that defaults to English for missing files/tables. Fallback
// only: production wires DBManager.CachedUILanguage (pooled + cached)
// through Server.uiLanguage instead of opening a connection per request.
func defaultUILanguageFunc(dbPath string) UILanguageFunc {
	return func(ctx context.Context) string {
		lang, err := db.GetUILanguageForPath(ctx, dbPath)
		if err != nil {
			return db.DefaultUILanguage
		}
		return NormalizeLang(lang)
	}
}

// UiLanguageMiddleware stores the resolved ui_language in the request
// context, skipping /static/ paths (i18n.py parity) and /health: the
// health probe must answer without a DB-backed language lookup (pin-o9af
// cold start) and never renders localized content. NOTE for pin-nmfr:
// this path bypass is intentionally minimal; the language lookup itself
// is cached separately there.
func UiLanguageMiddleware(next http.Handler, langFunc UILanguageFunc) http.Handler {
	if langFunc == nil {
		langFunc = func(context.Context) string { return db.DefaultUILanguage }
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" || strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r.WithContext(contextWithLang(r.Context(), langFunc(r.Context()))))
	})
}

// WriteGuardOptions configures EtlWriteGuardMiddleware.
type WriteGuardOptions struct {
	DBPath      string
	LockHeld    func(dbPath string) bool
	Translator  *Translator
	Templates   *Templates
	UILanguage  UILanguageFunc // fallback when context has no lang
	ExemptPaths map[string]bool
}

// DefaultWriteGuardExemptPaths are paths the write guard never blocks.
var DefaultWriteGuardExemptPaths = map[string]bool{"/etl/trigger": true, "/etl/quotes/refresh": true}

// EtlWriteGuardMiddleware rejects mutating requests with 409 Conflict
// while the ETL flock is held (HTMX gets the banner partial with
// HX-Retarget/HX-Reswap headers; other clients get JSON {"detail": ...}).
// Reads and exempt paths bypass immediately.
func EtlWriteGuardMiddleware(next http.Handler, opts WriteGuardOptions) http.Handler {
	lockHeld := opts.LockHeld
	if lockHeld == nil {
		lockHeld = etl.IsEtlLockHeld
	}
	translator := opts.Translator
	if translator == nil {
		translator, _ = NewTranslator()
	}
	exempt := opts.ExemptPaths
	if exempt == nil {
		exempt = DefaultWriteGuardExemptPaths
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !mutatingMethods[strings.ToUpper(r.Method)] {
			next.ServeHTTP(w, r)
			return
		}
		if exempt[r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}
		if !lockHeld(opts.DBPath) {
			next.ServeHTTP(w, r)
			return
		}

		lang := LangFromContext(r.Context())
		if _, ok := r.Context().Value(langContextKey{}).(string); !ok && opts.UILanguage != nil {
			lang = NormalizeLang(opts.UILanguage(r.Context()))
		}
		title := translator.Translate(lang, "write_guard.title")
		message := translator.Translate(lang, "write_guard.message")

		if IsHtmxRequest(r) {
			w.Header().Set("HX-Retarget", "#status-banner")
			w.Header().Set("HX-Reswap", "innerHTML")
			data := map[string]any{
				"Lang": lang,
				"Banner": Banner{
					Level:       "warning",
					Title:       title,
					Message:     message,
					Dismissible: true,
				},
			}
			if opts.Templates != nil {
				if err := opts.Templates.RenderPartial(w, r, "banner", data, http.StatusConflict); err != nil {
					writeJSONDetail(w, http.StatusConflict, message)
				}
				return
			}
			writeJSONDetail(w, http.StatusConflict, message)
			return
		}
		writeJSONDetail(w, http.StatusConflict, message)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONDetail(w http.ResponseWriter, status int, detail string) {
	writeJSON(w, status, map[string]string{"detail": detail})
}
