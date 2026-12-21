package web

import (
	"context"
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

func IsHtmxRequest(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true")
}

type UILanguageFunc func(ctx context.Context) string

func defaultUILanguageFunc(dbPath string) UILanguageFunc {
	return func(ctx context.Context) string {
		lang, err := db.GetUILanguageForPath(ctx, dbPath)
		if err != nil {
			return db.DefaultUILanguage
		}
		return NormalizeLang(lang)
	}
}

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

type WriteGuardOptions struct {
	DBPath      string
	LockHeld    func(dbPath string) bool
	Translator  *Translator
	Templates   *Templates
	UILanguage  UILanguageFunc
	ExemptPaths map[string]bool
}

var DefaultWriteGuardExemptPaths = map[string]bool{"/etl/trigger": true, "/etl/quotes/refresh": true}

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
			writeHTMXBanner(w, r, opts.Templates, lang, Banner{
				Level:       "warning",
				Title:       title,
				Message:     message,
				Dismissible: true,
			}, http.StatusConflict)
			return
		}
		writeJSONDetail(w, http.StatusConflict, message)
	})
}
