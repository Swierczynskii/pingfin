package web

import (
	"context"
	"testing"

	"pingfin/internal/bonds"
	"pingfin/internal/portfolio"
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

func TestTranslateEnum(t *testing.T) {
	t.Parallel()
	tr := mustTranslator(t)

	cases := []struct {
		name     string
		lang     string
		category string
		value    any
		want     string
	}{
		{"tx_type en", "en", "tx_type", "BUY", "Buy"},
		{"tx_type pl", "pl", "tx_type", "BUY", "Kupno"},
		{"mixed case + spaces", "pl", "tx_type", " dividend_reversal ", "Korekta dywidendy"},
		{"typed bonds redemption en", "en", "redemption_type", bonds.RedemptionEarly, "Early Redemption"},
		{"typed bonds redemption pl", "pl", "redemption_type", bonds.RedemptionMaturity, "Wykup w terminie zapadalności"},
		{"typed price source en", "en", "price_source", portfolio.PriceSourceYFinance, "Yahoo Finance"},
		{"typed price source pl", "pl", "price_source", portfolio.PriceSourceManual, "Ręczne"},
		{"lowercase price source pl", "pl", "price_source", "manual", "Ręczne"},
		{"tax_wrapper standard en", "en", "tax_wrapper", "STANDARD", "Standard"},
		{"tax_wrapper standard pl", "pl", "tax_wrapper", "STANDARD", "Standardowe"},
		{"tax_wrapper ike pl", "pl", "tax_wrapper", "IKE", "IKE"},
		{"etl_job_type pl", "pl", "etl_job_type", "ALL", "Wszystkie"},
		{"etl_source en", "en", "etl_source", "NBP", "NBP FX"},
		{"unknown falls back to raw", "pl", "tx_type", "CUSTOM_CODE", "CUSTOM_CODE"},
		{"unknown category falls back to raw", "en", "unknown_cat", "FOO", "FOO"},
		{"empty string", "pl", "tx_type", "", ""},
		{"nil value", "en", "tx_type", nil, ""},
	}
	for _, tc := range cases {
		if got := tr.TranslateEnum(tc.lang, tc.category, tc.value); got != tc.want {
			t.Errorf("%s: TranslateEnum(%q, %q, %v) = %q, want %q", tc.name, tc.lang, tc.category, tc.value, got, tc.want)
		}
	}

	var nilTr *Translator
	if got := nilTr.TranslateEnum("pl", "tx_type", "BUY"); got != "BUY" {
		t.Errorf("nil translator = %q, want BUY", got)
	}
}
