package benchmarks

import "testing"

func TestAllReturnsStableCopies(t *testing.T) {
	t.Parallel()
	first := All()
	if len(first) != 11 {
		t.Fatalf("len(All())=%d want 11", len(first))
	}
	first[0].Key = "mutated"
	first[0].Aliases[0] = "mutated-alias"
	if second := All(); second[0].Key != "wig20" || second[0].Aliases[0] != "wig" {
		t.Fatalf("All() exposed mutable catalog: %q %v", second[0].Key, second[0].Aliases)
	}
	for _, def := range All() {
		if def.Key == "" || def.Ticker == "" || def.LabelKey == "" || def.Currency == "" ||
			def.ExchangeMIC == "" || def.YFinanceSymbol == "" {
			t.Errorf("incomplete definition: %+v", def)
		}
	}
}

func TestLookupNormalizesAndMatchesAliases(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		" WIG20 ":      "wig20",
		"WIG20.WA":     "wig20",
		"ETFBW20TR.WA": "wig20",
		"wig":          "wig20",
		"wig20":        "wig20",
		"MWIG40.WA":    "mwig40",
		"ETFBM40TR.WA": "mwig40",
		"^GSPC":        "sp500",
		"s&p 500":      "sp500",
		"^NDX":         "nasdaq100",
		"nasdaq":       "nasdaq100",
		"URTH":         "msci_world",
		"msciworld":    "msci_world",
		"ACWI":         "msci_acwi",
		"^GDAXI":       "dax",
		"ftse":         "ftse100",
		"^N225":        "nikkei225",
		"eurostoxx50":  "eurostoxx50",
		"stoxx50":      "eurostoxx50",
		"^FCHI":        "cac40",
		"cac":          "cac40",
	}
	for raw, want := range cases {
		def, ok := Lookup(raw)
		if !ok || def.Key != want {
			t.Errorf("Lookup(%q) = %q, %v; want %q, true", raw, def.Key, ok, want)
		}
	}
	for _, raw := range []string{"", "   ", "cpi", "none", "UNKNOWN"} {
		if def, ok := Lookup(raw); ok {
			t.Errorf("Lookup(%q) = %+v, true; want false", raw, def)
		}
	}
}

func TestDefaultKeysFilterAndNormalize(t *testing.T) {
	t.Parallel()
	defaults := DefaultKeys()
	wantDefaults := []string{"wig20", "sp500", "nasdaq100", "dax"}
	if len(defaults) != len(wantDefaults) {
		t.Fatalf("DefaultKeys()=%v want %v", defaults, wantDefaults)
	}
	for i, w := range wantDefaults {
		if defaults[i] != w {
			t.Fatalf("DefaultKeys()[%d]=%q want %q", i, defaults[i], w)
		}
	}
	defaults[0] = "mutated"
	if DefaultKeys()[0] != "wig20" {
		t.Fatalf("DefaultKeys() exposed mutable slice")
	}

	filtered := FilterByKeys([]string{"nikkei225", "wig20"})
	if len(filtered) != 2 || filtered[0].Key != "wig20" || filtered[1].Key != "nikkei225" {
		t.Fatalf("FilterByKeys=%+v want [wig20 nikkei225]", filtered)
	}
	if len(FilterByKeys(nil)) != 0 {
		t.Fatalf("FilterByKeys(nil) want empty")
	}

	valid, invalid := NormalizeKeys([]string{" DAX ", "wig20", "dax", "bogus", ""})
	if len(valid) != 2 || valid[0] != "wig20" || valid[1] != "dax" {
		t.Fatalf("NormalizeKeys valid=%v want [wig20 dax]", valid)
	}
	if len(invalid) != 1 || invalid[0] != "bogus" {
		t.Fatalf("NormalizeKeys invalid=%v want [bogus]", invalid)
	}
}
