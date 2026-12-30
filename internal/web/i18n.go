package web

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"pingfin/internal/db"
	"pingfin/internal/web/locales"
)

type langContextKey struct{}

func NormalizeLang(raw string) string {
	return db.NormalizeUILanguage(raw)
}

func LangFromContext(ctx context.Context) string {
	if ctx == nil {
		return db.DefaultUILanguage
	}
	if lang, ok := ctx.Value(langContextKey{}).(string); ok && lang != "" {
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

type Translator struct {
	en      map[string]string
	pl      map[string]string
	navOnce sync.Once
	navEN   []NavItem
	navPL   []NavItem
}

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
	tr.navItems()
	return tr, nil
}

func (t *Translator) catalogFor(lang string) map[string]string {
	if NormalizeLang(lang) == db.UILanguagePL {
		return t.pl
	}
	return t.en
}

func (t *Translator) catalogForNormalized(normalized string) map[string]string {
	if normalized == db.UILanguagePL {
		return t.pl
	}
	return t.en
}

func (t *Translator) Lookup(lang, key string) string {
	if template, ok := t.catalogFor(lang)[key]; ok {
		return template
	}
	if template, ok := t.en[key]; ok {
		return template
	}
	return key
}

func (t *Translator) Translate(lang, key string, args ...any) string {
	if t == nil {
		return substitutePlaceholders(key, args)
	}
	return substitutePlaceholders(t.Lookup(lang, key), args)
}

func (t *Translator) TranslateEnum(lang, category string, value any) string {
	if value == nil {
		return ""
	}
	raw := fmt.Sprint(value)
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" || t == nil {
		return raw
	}
	key := "enum." + category + "." + norm
	if label, ok := t.catalogFor(lang)[key]; ok {
		return label
	}
	if label, ok := t.en[key]; ok {
		return label
	}
	return raw
}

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
