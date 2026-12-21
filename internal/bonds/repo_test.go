package bonds_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"pingfin/internal/bonds"
	"pingfin/internal/db"
)

func newMgr(t *testing.T) *db.DBManager {
	t.Helper()
	mgr, _, err := db.OpenInitialized(filepath.Join(t.TempDir(), "pingfin.db"))
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func TestRepoPurchaseRedemptionPeriodRatesCPI(t *testing.T) {
	mgr := newMgr(t)
	ctx := context.Background()
	q := mgr.Queries()

	lotID, err := bonds.CreateBondPurchase(ctx, q, bonds.BondPurchaseInput{
		EmissionCode: "edo1034", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-10-15"),
		Quantity: 10, PurchasePriceMinor: 9_990, TaxWrapper: bonds.TaxStandard,
		FirstPeriodRateBps: 655, MarginBps: 200, EarlyRedemptionFeeMinor: 300, Notes: " roll ",
	})
	if err != nil {
		t.Fatal(err)
	}
	lot, err := bonds.GetBondLot(ctx, q, lotID)
	if err != nil || lot == nil {
		t.Fatalf("GetBondLot: %v %v", lot, err)
	}
	eq(t, "emission upper", lot.EmissionCode, "EDO1034")
	eq(t, "notes trimmed", lot.Notes, "roll")
	eq(t, "purchase price", lot.PurchasePriceMinor, int64(9_990))
	eq(t, "purchase date", lot.PurchaseDate.Format("2006-01-02"), "2024-10-15")

	// Update
	updated, err := bonds.UpdateBondPurchase(ctx, q, lotID, bonds.BondPurchaseInput{
		EmissionCode: "EDO1034", SeriesType: bonds.SeriesEDO, PurchaseDate: d("2024-10-15"),
		Quantity: 10, PurchasePriceMinor: 10_000, TaxWrapper: bonds.TaxIKE,
		FirstPeriodRateBps: 655, MarginBps: 200, EarlyRedemptionFeeMinor: 300,
	})
	if err != nil || !updated {
		t.Fatalf("UpdateBondPurchase ok=%v err=%v", updated, err)
	}
	lot, _ = bonds.GetBondLot(ctx, q, lotID)
	eq(t, "wrapper updated", lot.TaxWrapper, bonds.TaxIKE)

	// Redemption validation: before purchase, over-quantity, missing lot.
	if _, err := bonds.CreateBondRedemption(ctx, q, bonds.BondRedemptionInput{
		LotID: lotID, RedemptionDate: d("2024-10-01"), RedemptionType: bonds.RedemptionEarly, Quantity: 1,
	}); err == nil || !strings.Contains(err.Error(), "cannot be earlier") {
		t.Fatalf("early redemption err = %v", err)
	}
	if _, err := bonds.CreateBondRedemption(ctx, q, bonds.BondRedemptionInput{
		LotID: lotID, RedemptionDate: d("2025-01-15"), RedemptionType: bonds.RedemptionEarly, Quantity: 11,
	}); err == nil || !strings.Contains(err.Error(), "exceeds remaining") {
		t.Fatalf("over redemption err = %v", err)
	}
	if _, err := bonds.CreateBondRedemption(ctx, q, bonds.BondRedemptionInput{
		LotID: 99999, RedemptionDate: d("2025-01-15"), RedemptionType: bonds.RedemptionEarly, Quantity: 1,
	}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing lot err = %v", err)
	}
	redID, err := bonds.CreateBondRedemption(ctx, q, bonds.BondRedemptionInput{
		LotID: lotID, RedemptionDate: d("2025-06-15"), RedemptionType: bonds.RedemptionEarly, Quantity: 4, Notes: " partial ",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Second redemption exceeding remaining (10-4=6).
	if _, err := bonds.CreateBondRedemption(ctx, q, bonds.BondRedemptionInput{
		LotID: lotID, RedemptionDate: d("2025-07-15"), RedemptionType: bonds.RedemptionEarly, Quantity: 7,
	}); err == nil {
		t.Fatal("expected over-remaining error")
	}

	lots, err := bonds.ListBondLots(ctx, q)
	if err != nil || len(lots) != 1 || len(lots[0].Redemptions) != 1 || lots[0].Redemptions[0].ID != redID {
		t.Fatalf("ListBondLots = %+v err=%v", lots, err)
	}
	eq(t, "redemption qty", lots[0].Redemptions[0].Quantity, int64(4))
	eq(t, "redemption notes trimmed", lots[0].Redemptions[0].Notes, "partial")

	// Period rates
	if err := bonds.UpsertBondPeriodRate(ctx, q, lotID, 2, 850, " override "); err != nil {
		t.Fatal(err)
	}
	rates, err := bonds.GetBondPeriodRatesByLot(ctx, q, lotID)
	if err != nil || rates[2] != 850 {
		t.Fatalf("rates = %v err=%v", rates, err)
	}
	allRates, err := bonds.ListBondPeriodRates(ctx, q)
	if err != nil || allRates[lotID][2] != 850 {
		t.Fatalf("all rates = %v err=%v", allRates, err)
	}
	if ok, err := bonds.DeleteBondPeriodRate(ctx, q, lotID, 2); !ok || err != nil {
		t.Fatalf("delete rate ok=%v err=%v", ok, err)
	}

	// Delete redemption returns lot id.
	backLot, err := bonds.DeleteBondRedemption(ctx, q, redID)
	if err != nil || backLot == nil || *backLot != lotID {
		t.Fatalf("delete redemption lot=%v err=%v", backLot, err)
	}
	if backLot, err := bonds.DeleteBondRedemption(ctx, q, redID); err != nil || backLot != nil {
		t.Fatalf("delete absent redemption lot=%v err=%v", backLot, err)
	}

	// CPI: GUS January -> MF preliminary in GetCPIMap; manual preserved.
	if err := bonds.UpsertCPIMonthly(ctx, q, "2025-01", 490, "GUS DBW (revised)"); err != nil {
		t.Fatal(err)
	}
	if err := bonds.UpsertCPIMonthly(ctx, q, "2024-01", 400, "Manual override"); err != nil {
		t.Fatal(err)
	}
	cpiMap, err := bonds.GetCPIMap(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "gus jan prelim", cpiMap["2025-01"], int64(530))
	eq(t, "manual jan verbatim", cpiMap["2024-01"], int64(400))

	rows, err := bonds.ListCPIMonthly(ctx, q)
	if err != nil || len(rows) != 2 || rows[0].YearMonth != "2025-01" {
		t.Fatalf("ListCPIMonthly = %+v err=%v", rows, err)
	}
	if ok, err := bonds.DeleteCPIMonthly(ctx, q, "2024-01"); !ok || err != nil {
		t.Fatalf("delete cpi ok=%v err=%v", ok, err)
	}

	// Missing lot -> nil, nil.
	missing, err := bonds.GetBondLot(ctx, q, 424242)
	if err != nil || missing != nil {
		t.Fatalf("missing lot = %v err=%v", missing, err)
	}
	if ok, err := bonds.DeleteBondPurchase(ctx, q, lotID); !ok || err != nil {
		t.Fatalf("delete purchase ok=%v err=%v", ok, err)
	}
	if ok, err := bonds.DeleteBondPurchase(ctx, q, lotID); ok || err != nil {
		t.Fatalf("re-delete purchase ok=%v err=%v", ok, err)
	}
}
