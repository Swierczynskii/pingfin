package portfolio

import (
	"math"
	"testing"

	"github.com/shopspring/decimal"
)

func nwDec(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestTreemapOtherBucketStaysLast(t *testing.T) {
	raw := make([]rawTreemapItem, 0, 14)
	for i := 1; i <= 14; i++ {
		raw = append(raw, rawTreemapItem{
			id:            "inv-" + itoa(i),
			label:         "ETF" + pad2(i),
			subtitle:      "Account A",
			category:      CategoryInvestments,
			categoryLabel: "Investments",
			value:         nwDec("1000.00"),
			href:          "/investments/positions/" + itoa(i),
			colorToken:    "--color-series-indigo",
		})
	}
	tiles := layoutSquarifiedTreemap(raw, nwDec("14000.00"))
	if len(tiles) != 10 {
		t.Fatalf("tiles = %d, want 10", len(tiles))
	}
	last := tiles[len(tiles)-1]
	if last.ID != "treemap-other" || last.GroupedCount != 5 || !last.Value.Equal(nwDec("5000.00")) {
		t.Fatalf("last tile = %+v", last)
	}
	if last.Subtitle == "" {
		t.Fatal("other subtitle empty")
	}
	slices := buildDonutSlices(tiles)
	if len(slices) == 0 || slices[len(slices)-1].ID != "treemap-other" {
		t.Fatalf("donut last = %+v", slices[len(slices)-1])
	}
	total := 0.0
	for _, tile := range tiles {
		total += tile.Width * tile.Height
		if tile.X < 0 || tile.Y < 0 || tile.X+tile.Width > 100.01 || tile.Y+tile.Height > 100.01 {
			t.Errorf("tile out of bounds: %+v", tile)
		}
	}
	if math.Abs(total-10000) > 10 {
		t.Errorf("total area = %v, want ~10000", total)
	}
}

func TestDonutSingleHoldingFullRing(t *testing.T) {
	raw := []rawTreemapItem{{
		id: "inv-1", label: "VWCE", subtitle: "Vanguard FTSE All-World",
		category: CategoryInvestments, categoryLabel: "Investments",
		value: nwDec("10000.00"), href: "/investments/positions/1?currency=PLN",
		colorToken: "--color-series-indigo",
	}}
	tiles := layoutSquarifiedTreemap(raw, nwDec("10000.00"))
	slices := buildDonutSlices(tiles)
	if len(slices) != 1 {
		t.Fatalf("slices = %d, want 1", len(slices))
	}
	s := slices[0]
	if s.StartAngleDeg != 0 || s.EndAngleDeg != 360 {
		t.Errorf("angles = %v..%v, want 0..360", s.StartAngleDeg, s.EndAngleDeg)
	}
	count := 0
	for i := 0; i+1 < len(s.PathD); i++ {
		if s.PathD[i] == 'M' && s.PathD[i+1] == ' ' {
			count++
		}
	}
	if count != 2 {
		t.Errorf("full-ring path M count = %d, want 2: %s", count, s.PathD)
	}
}

func TestTreemapAspectRatioPreservesArea(t *testing.T) {
	weights := []struct {
		label string
		w     string
	}{
		{"EDO0135", "24.50"}, {"VWCE", "18.20"}, {"VUAA", "12.96"}, {"MCD", "12.92"},
		{"MSFT", "10.42"}, {"CASH-PLN", "9.00"}, {"TOS0129", "7.00"}, {"AAPL", "5.00"},
	}
	total := decZero
	raw := make([]rawTreemapItem, 0, len(weights))
	for _, w := range weights {
		v := nwDec(w.w).Mul(decimal.NewFromInt(100))
		total = total.Add(v)
		raw = append(raw, rawTreemapItem{
			id: "item-" + w.label, label: w.label, subtitle: w.label,
			category: CategoryInvestments, categoryLabel: "Investments",
			value: v, href: "/investments/" + w.label, colorToken: "--color-series-indigo",
		})
	}
	tiles := layoutSquarifiedTreemap(raw, total)
	if len(tiles) != len(weights) {
		t.Fatalf("tiles = %d, want %d", len(tiles), len(weights))
	}
	totalArea := 0.0
	for _, tile := range tiles {
		totalArea += tile.Width * tile.Height
		expF, _ := tile.Value.Div(total).Mul(decHundred).Float64()
		actual := tile.Width * tile.Height / 100.0
		if math.Abs(actual-expF) >= 0.05 {
			t.Errorf("%s area pct = %v, want ~%v", tile.Label, actual, expF)
		}
	}
	if math.Abs(totalArea-10000) > 5 {
		t.Errorf("total area = %v, want ~10000", totalArea)
	}
	for i := 0; i < len(tiles); i++ {
		for j := i + 1; j < len(tiles); j++ {
			a, b := tiles[i], tiles[j]
			eps := 1e-3
			separated := a.X+a.Width <= b.X+eps || b.X+b.Width <= a.X+eps || a.Y+a.Height <= b.Y+eps || b.Y+b.Height <= a.Y+eps
			if !separated {
				t.Errorf("tiles %s and %s overlap: %+v vs %+v", a.Label, b.Label, a, b)
			}
		}
	}
}

func TestAllocationBreakdownColorTokensAreDistinct(t *testing.T) {
	currencyTokens := map[string]bool{}
	for _, code := range []string{"PLN", "USD", "EUR"} {
		tok := currencyColorToken(code)
		if tok == "" {
			t.Fatalf("currency %s has empty token", code)
		}
		if currencyTokens[tok] {
			t.Errorf("currency %s duplicates token %s", code, tok)
		}
		currencyTokens[tok] = true
	}
	wrapperTokens := map[string]bool{}
	for _, wrapper := range []string{"STANDARD", "IKE", "IKZE", "OKI"} {
		tok := wrapperColorToken(wrapper)
		if tok == "" {
			t.Fatalf("wrapper %s has empty token", wrapper)
		}
		if wrapperTokens[tok] {
			t.Errorf("wrapper %s duplicates token %s", wrapper, tok)
		}
		wrapperTokens[tok] = true
	}
	if normalizeAllocationWrapper("") != "STANDARD" || normalizeAllocationWrapper("ike") != "IKE" || normalizeAllocationWrapper("unknown") != "STANDARD" {
		t.Errorf("normalizeAllocationWrapper mapping mismatch")
	}
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}

func pad2(i int) string {
	if i < 10 {
		return "0" + itoa(i)
	}
	return itoa(i)
}

func TestHeatmapTierForChange(t *testing.T) {
	if got := HeatmapTierForChange(nil); got != HeatmapTierNeutral {
		t.Errorf("nil -> %q, want %q", got, HeatmapTierNeutral)
	}
	cases := []struct {
		val  string
		want string
	}{
		{"0.00", HeatmapTierFlat},
		{"0.04", HeatmapTierFlat},
		{"-0.04", HeatmapTierFlat},
		{"0.05", HeatmapTierPos1},
		{"1.99", HeatmapTierPos1},
		{"2.00", HeatmapTierPos2},
		{"4.99", HeatmapTierPos2},
		{"5.00", HeatmapTierPos3},
		{"12.34", HeatmapTierPos3},
		{"-0.05", HeatmapTierNeg1},
		{"-1.99", HeatmapTierNeg1},
		{"-2.00", HeatmapTierNeg2},
		{"-4.99", HeatmapTierNeg2},
		{"-5.00", HeatmapTierNeg3},
		{"-18.90", HeatmapTierNeg3},
	}
	for _, tc := range cases {
		d := nwDec(tc.val)
		if got := HeatmapTierForChange(&d); got != tc.want {
			t.Errorf("HeatmapTierForChange(%s) = %q, want %q", tc.val, got, tc.want)
		}
	}
}

func TestTreemapOtherTileIsNeutral(t *testing.T) {
	pos := nwDec("6.50")
	raw := make([]rawTreemapItem, 0, 12)
	for i := 1; i <= 12; i++ {
		raw = append(raw, rawTreemapItem{
			id:            "inv-" + itoa(i),
			label:         "ETF" + pad2(i),
			subtitle:      "Account A",
			category:      CategoryInvestments,
			categoryLabel: "Investments",
			value:         nwDec("1000.00"),
			href:          "/investments/positions/" + itoa(i),
			colorToken:    "--color-series-indigo",
			change1MPct:   &pos,
		})
	}
	tiles := layoutSquarifiedTreemap(raw, nwDec("12000.00"))
	last := tiles[len(tiles)-1]
	if last.ID != "treemap-other" {
		t.Fatalf("last.ID = %q, want treemap-other", last.ID)
	}
	if last.Change1MPct != nil || last.HeatmapTier != HeatmapTierNeutral {
		t.Fatalf("other tile = (%v, %q), want (nil, %q)", last.Change1MPct, last.HeatmapTier, HeatmapTierNeutral)
	}
	slices := buildDonutSlices(tiles)
	if slices[0].ColorToken != "--color-series-indigo" {
		t.Errorf("donut slice ColorToken = %q, want pillar token", slices[0].ColorToken)
	}
}
