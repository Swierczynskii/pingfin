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
			def.ExchangeMIC == "" || def.YFinanceSymbol == "" || def.StooqSymbol == "" {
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
