package web

import (
	"context"
	"testing"
)

func mustTranslator(t *testing.T) *Translator {
	t.Helper()
	tr, err := NewTranslator()
	if err != nil {
		t.Fatalf("NewTranslator: %v", err)
	}
	return tr
}

func TestTranslateBasicsAndPlaceholders(t *testing.T) {
	t.Parallel()
	tr := mustTranslator(t)

	cases := []struct {
		name string
		got  string
		want string
	}{
		{"en plain", tr.Translate("en", "dashboard.net_worth"), "Net Worth"},
		{"pl plain", tr.Translate("pl", "dashboard.net_worth"), "Wartość netto"},
		{"en pair placeholder", tr.Translate("en", "dashboard.net_worth_ccy", "ccy", "PLN"), "Net Worth (PLN)"},
		{"pl pair placeholder", tr.Translate("pl", "dashboard.net_worth_ccy", "ccy", "PLN"), "Wartość netto (PLN)"},
		{"map placeholder", tr.Translate("en", "dashboard.net_worth_ccy", map[string]any{"ccy": "EUR"}), "Net Worth (EUR)"},
		{"missing key yields key", tr.Translate("pl", "nonexistent.key"), "nonexistent.key"},
		{"unsupported lang falls back to en", tr.Translate("de", "dashboard.net_worth"), "Net Worth"},
		{"no args leaves placeholder", tr.Translate("en", "dashboard.net_worth_ccy"), "Net Worth ({ccy})"},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestTranslateEnglishFallbackForMissingPolishKey(t *testing.T) {
	t.Parallel()
	tr := &Translator{
		en: map[string]string{"only.en": "English only {name}"},
		pl: map[string]string{},
	}
	if got := tr.Translate("pl", "only.en", "name", "Ala"); got != "English only Ala" {
		t.Fatalf("fallback: got %q, want %q", got, "English only Ala")
	}
}

func TestCatalogKeyParity(t *testing.T) {
	t.Parallel()
	tr := mustTranslator(t)
	if len(tr.en) == 0 || len(tr.en) != len(tr.pl) {
		t.Fatalf("key count mismatch: en=%d pl=%d", len(tr.en), len(tr.pl))
	}
	for key := range tr.en {
		if _, ok := tr.pl[key]; !ok {
			t.Fatalf("key %q missing in pl catalog", key)
		}
	}
}

func TestLangContextDefaultAndNormalize(t *testing.T) {
	t.Parallel()
	if got := LangFromContext(context.Background()); got != "en" {
		t.Fatalf("default lang = %q, want en", got)
	}
	ctx := contextWithLang(context.Background(), " PL ")
	if got := LangFromContext(ctx); got != "pl" {
		t.Fatalf("lang = %q, want pl", got)
	}
	if got := NormalizeLang("fr"); got != "en" {
		t.Fatalf("NormalizeLang(fr) = %q, want en", got)
	}
}
