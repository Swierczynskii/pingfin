package bonds_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"pingfin/internal/bonds"
)

type goldenFile struct {
	AsOf           string           `json:"as_of"`
	CPIMapEffect   map[string]int64 `json:"cpi_map_effective"`
	CPIMonthlyRows []goldenCPIRow   `json:"cpi_monthly_rows"`
	Cases          []goldenCase     `json:"cases"`
}

type goldenCPIRow struct {
	YearMonth string `json:"year_month"`
	YoyBps    int64  `json:"yoy_bps"`
	Notes     string `json:"notes"`
}

type goldenRedemption struct {
	ID             int64  `json:"id"`
	Notes          string `json:"notes"`
	PayoutNetMinor *int64 `json:"payout_net_minor"`
	Quantity       int64  `json:"quantity"`
	RedemptionDate string `json:"redemption_date"`
	RedemptionType string `json:"redemption_type"`
}

type goldenLot struct {
	AccountID     *int64             `json:"account_id"`
	EarlyFee      int64              `json:"early_redemption_fee_minor"`
	EmissionCode  string             `json:"emission_code"`
	FirstRate     int64              `json:"first_period_rate_bps"`
	ID            int64              `json:"id"`
	Margin        int64              `json:"margin_bps"`
	Notes         string             `json:"notes"`
	PurchaseDate  string             `json:"purchase_date"`
	PurchasePrice int64              `json:"purchase_price_minor"`
	Quantity      int64              `json:"quantity"`
	Redemptions   []goldenRedemption `json:"redemptions"`
	SeriesType    string             `json:"series_type"`
	TaxWrapper    string             `json:"tax_wrapper"`
}

type goldenCase struct {
	Lot                 goldenLot                  `json:"lot"`
	PeriodRateOverrides map[string]int64           `json:"period_rate_overrides"`
	Valuations          map[string]json.RawMessage `json:"valuations"`
}

func normalizeDates(v any) any {
	switch x := v.(type) {
	case string:
		if strings.Contains(x, "T") && len(x) > 10 {
			return x[:10]
		}
		return x
	case map[string]any:
		for k, val := range x {
			x[k] = normalizeDates(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = normalizeDates(val)
		}
		return x
	default:
		return v
	}
}

func toMap(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestGoldenBondsExactGrosz(t *testing.T) {
	path := filepath.Join("..", "..", "testdata", "golden", "bonds.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var gf goldenFile
	if err := json.Unmarshal(data, &gf); err != nil {
		t.Fatal(err)
	}
	if len(gf.Cases) == 0 {
		t.Fatal("no golden cases")
	}

	// cpi_map_effective must be reproducible from raw rows via BuildBondCPIMap.
	rows := make([]bonds.CPIMonthlyRow, 0, len(gf.CPIMonthlyRows))
	for _, r := range gf.CPIMonthlyRows {
		rows = append(rows, bonds.CPIMonthlyRow{YearMonth: r.YearMonth, YoyBps: r.YoyBps, Notes: r.Notes})
	}
	built := bonds.BuildBondCPIMap(rows)
	if !reflect.DeepEqual(built, gf.CPIMapEffect) {
		t.Errorf("built CPI map = %v, golden effective = %v", built, gf.CPIMapEffect)
	}

	for _, c := range gf.Cases {
		gl := c.Lot
		purchase, err := time.Parse("2006-01-02", gl.PurchaseDate)
		if err != nil {
			t.Fatal(err)
		}
		lot := bonds.BondLot{
			ID: gl.ID, AccountID: gl.AccountID, EmissionCode: gl.EmissionCode,
			SeriesType:   bonds.SeriesType(gl.SeriesType),
			PurchaseDate: bonds.Date(purchase.Year(), purchase.Month(), purchase.Day()),
			Quantity:     gl.Quantity, PurchasePriceMinor: gl.PurchasePrice,
			TaxWrapper:         bonds.TaxWrapper(gl.TaxWrapper),
			FirstPeriodRateBps: gl.FirstRate, MarginBps: gl.Margin,
			EarlyRedemptionFeeMinor: gl.EarlyFee, Notes: gl.Notes,
		}
		for _, r := range gl.Redemptions {
			rd, err := time.Parse("2006-01-02", r.RedemptionDate)
			if err != nil {
				t.Fatal(err)
			}
			lot.Redemptions = append(lot.Redemptions, bonds.BondRedemption{
				ID: r.ID, RedemptionDate: bonds.Date(rd.Year(), rd.Month(), rd.Day()),
				RedemptionType: bonds.RedemptionType(r.RedemptionType),
				Quantity:       r.Quantity, PayoutNetMinor: r.PayoutNetMinor, Notes: r.Notes,
			})
		}
		overrides := map[int64]int64{}
		for k, v := range c.PeriodRateOverrides {
			n, err := strconv.ParseInt(k, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			overrides[n] = v
		}
		for name, raw := range c.Valuations {
			want := toMap(t, raw)
			vdStr, _ := want["valuation_date"].(string)
			vd, err := time.Parse("2006-01-02", vdStr)
			if err != nil {
				t.Fatalf("%s/%s valuation_date %q: %v", gl.EmissionCode, name, vdStr, err)
			}
			gotVal := bonds.ValuateBondLot(lot, vd, gf.CPIMapEffect, overrides)
			gotRaw, err := json.Marshal(gotVal)
			if err != nil {
				t.Fatal(err)
			}
			got := normalizeDates(toMap(t, gotRaw)).(map[string]any)
			if !reflect.DeepEqual(got, want) {
				// Report differing top-level keys concisely.
				keys := map[string]bool{}
				for k := range got {
					keys[k] = true
				}
				for k := range want {
					keys[k] = true
				}
				for k := range keys {
					if !reflect.DeepEqual(got[k], want[k]) {
						t.Errorf("%s/%s field %s: got %v, want %v", gl.EmissionCode, name, k, got[k], want[k])
					}
				}
			}
		}
	}
}
