// JSON i18n loading with English fallback and {key} placeholder
// substitution. Catalogs are the script-exported embedded JSON files in
// internal/web/locales (en.json/pl.json, exported from i18n.py — ADR 8);
// this file adds the runtime loader/lookup on top of locales.Load.
package web

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"pingfin/internal/db"
	"pingfin/internal/web/locales"
)

// langContextKey carries the resolved UI language in request.Context().
type langContextKey struct{}

// NormalizeLang mirrors db.NormalizeUILanguage: only "pl" is Polish,
// everything else falls back to English.
func NormalizeLang(raw string) string {
	return db.NormalizeUILanguage(raw)
}

// LangFromContext returns the UI language stored by UiLanguageMiddleware,
// defaulting to English when absent.
func LangFromContext(ctx context.Context) string {
	if ctx == nil {
		return db.DefaultUILanguage
	}
	if lang, ok := ctx.Value(langContextKey{}).(string); ok && lang != "" {
		// contextWithLang stores an already-normalized value.
		if lang == db.UILanguageEN || lang == db.UILanguagePL {
			return lang
		}
		return NormalizeLang(lang)
	}
	return db.DefaultUILanguage
}

func contextWithLang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, langContextKey{}, NormalizeLang(lang))
}

// Translator holds the loaded EN/PL catalogs.
type Translator struct {
	en map[string]string
	pl map[string]string
	// navOnce/navEN/navPL cache the per-language navigation items
	// (pin-9293): built once per Translator instead of allocating a
	// slice and translating 5 keys on every page render. Lazily built
	// so Translator literals in tests behave like NewTranslator ones.
	navOnce sync.Once
	navEN   []NavItem
	navPL   []NavItem
}

// NewTranslator loads the embedded EN/PL catalogs.
func NewTranslator() (*Translator, error) {
	en, err := locales.Load(db.UILanguageEN)
	if err != nil {
		return nil, fmt.Errorf("load en catalog: %w", err)
	}
	pl, err := locales.Load(db.UILanguagePL)
	if err != nil {
		return nil, fmt.Errorf("load pl catalog: %w", err)
	}
	tr := &Translator{en: en, pl: pl}
	tr.navItems() // warm the per-language nav cache at startup (pin-9293)
	return tr, nil
}

// catalogFor returns the catalog for lang (PL only when lang == "pl").
func (t *Translator) catalogFor(lang string) map[string]string {
	if NormalizeLang(lang) == db.UILanguagePL {
		return t.pl
	}
	return t.en
}

// catalogForNormalized returns the catalog for an already-normalized lang
// ("en"/"pl" as produced by NormalizeLang), avoiding a repeat
// NormalizeLang (TrimSpace+ToLower) per lookup.
func (t *Translator) catalogForNormalized(normalized string) map[string]string {
	if normalized == db.UILanguagePL {
		return t.pl
	}
	return t.en
}

// Lookup returns the raw template for key in lang, falling back to English
// and finally to the key itself (mirrors Python translate()).
func (t *Translator) Lookup(lang, key string) string {
	if template, ok := t.catalogFor(lang)[key]; ok {
		return template
	}
	if template, ok := t.en[key]; ok {
		return template
	}
	return key
}

// Translate looks up key in lang (English fallback), substituting {name}
// placeholders from args. Args may be alternating name/value pairs
// (Translate(lang, key, "ccy", "PLN")) or a single map[string]any.
// Unknown placeholders are left untouched; a nil receiver / missing key
// yields the key itself after substitution.
func (t *Translator) Translate(lang, key string, args ...any) string {
	if t == nil {
		return substitutePlaceholders(key, args)
	}
	return substitutePlaceholders(t.Lookup(lang, key), args)
}

// TranslateForLang is Translate with a pre-bound language, for use as the
// template `t` function: {{t "key" "ccy" .Ccy}}.
//
// The language is normalized and its catalog resolved once here, so each
// {{t}} call is a direct map lookup (with English fallback for PL) instead
// of re-running NormalizeLang via Translate->Lookup->catalogFor.
func (t *Translator) TranslateForLang(lang string) func(string, ...any) string {
	if t == nil {
		return func(key string, args ...any) string {
			return substitutePlaceholders(key, args)
		}
	}
	catalog := t.catalogForNormalized(NormalizeLang(lang))
	en := t.en
	return func(key string, args ...any) string {
		if template, ok := catalog[key]; ok {
			return substitutePlaceholders(template, args)
		}
		if template, ok := en[key]; ok {
			return substitutePlaceholders(template, args)
		}
		return substitutePlaceholders(key, args)
	}
}

func placeholderArgs(args []any) map[string]any {
	out := make(map[string]any)
	if len(args) == 1 {
		if m, ok := args[0].(map[string]any); ok {
			for k, v := range m {
				out[k] = v
			}
			return out
		}
	}
	for i := 0; i+1 < len(args); i += 2 {
		name, ok := args[i].(string)
		if !ok {
			continue
		}
		out[name] = args[i+1]
	}
	return out
}

func substitutePlaceholders(template string, args []any) string {
	if len(args) == 0 || !strings.Contains(template, "{") {
		return template
	}
	// Common {{t "key" "ccy" .Ccy}} single-pair case: identical result to
	// the map+Replacer path below, without allocating the args map.
	if len(args) == 2 {
		if name, ok := args[0].(string); ok {
			return strings.ReplaceAll(template, "{"+name+"}", fmt.Sprint(args[1]))
		}
	}
	values := placeholderArgs(args)
	if len(values) == 0 {
		return template
	}
	replacements := make([]string, 0, len(values)*2)
	for name, value := range values {
		replacements = append(replacements, "{"+name+"}", fmt.Sprint(value))
	}
	return strings.NewReplacer(replacements...).Replace(template)
}
