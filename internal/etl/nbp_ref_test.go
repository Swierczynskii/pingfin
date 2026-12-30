package etl

import (
	"context"
	"testing"

	"pingfin/internal/db/sqlcdb"
)

func TestSeedMacroBaselinesIdempotent(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()

	if err := q.UpsertCpiMonthly(ctx, sqlcdb.UpsertCpiMonthlyParams{
		YearMonth: "2025-01",
		YoyBps:    999,
		Notes:     "Custom",
	}); err != nil {
		t.Fatal(err)
	}

	n1, err := SeedCPIBaseline(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if n1 != 335 {
		t.Fatalf("first CPI seed inserted %d, want 335", n1)
	}
	n2, err := SeedCPIBaseline(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if n2 != 0 {
		t.Fatalf("second CPI seed inserted %d, want 0", n2)
	}
	cpiRows, err := q.ListCpiMonthlyAsc(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cpiRows) != 336 {
		t.Fatalf("len(cpiRows) = %d, want 336", len(cpiRows))
	}
	for _, r := range cpiRows {
		if r.YearMonth == "2025-01" && r.YoyBps != 999 {
			t.Fatalf("custom CPI row overwritten: %+v", r)
		}
	}

	m1, err := SeedNBPBaseline(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if m1 != 95 {
		t.Fatalf("first NBP seed inserted %d, want 95", m1)
	}
	m2, err := SeedNBPBaseline(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if m2 != 0 {
		t.Fatalf("second NBP seed inserted %d, want 0", m2)
	}
	nbpRows, err := q.ListNBPReferenceRatesAsc(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(nbpRows) != 95 {
		t.Fatalf("len(nbpRows) = %d, want 95", len(nbpRows))
	}
	if nbpRows[0].EffectiveDate != "1998-02-26" || nbpRows[0].RateBps != 2400 {
		t.Fatalf("first nbp row = %+v", nbpRows[0])
	}
	if nbpRows[len(nbpRows)-1].EffectiveDate != "2025-12-04" || nbpRows[len(nbpRows)-1].RateBps != 400 {
		t.Fatalf("last nbp row = %+v", nbpRows[len(nbpRows)-1])
	}
}

func TestParseAndSyncNBPReferenceRates(t *testing.T) {
	xmlPayload := []byte("\xef\xbb\xbf" + `<?xml version="1.0" encoding="utf-8"?>
<stopy_procentowe_archiwum>
  <pozycje obowiazuje_od="2026-02-05">
    <pozycja id="ref" oprocentowanie="3,75" />
    <pozycja id="lom" oprocentowanie="4,25" />
  </pozycje>
  <pozycje obowiazuje_od="2025-12-04">
    <pozycja id="ref" oprocentowanie="4,00" />
  </pozycje>
</stopy_procentowe_archiwum>`)

	recs, err := ParseNBPReferenceRatesXML(xmlPayload)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 {
		t.Fatalf("len(recs) = %d, want 2", len(recs))
	}
	if recs[0].EffectiveDate != "2025-12-04" || recs[0].RateBps != 400 {
		t.Fatalf("recs[0] = %+v", recs[0])
	}
	if recs[1].EffectiveDate != "2026-02-05" || recs[1].RateBps != 375 {
		t.Fatalf("recs[1] = %+v", recs[1])
	}

	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()
	fetcher := FetcherFunc(func(_ context.Context, _ string) ([]byte, error) {
		return xmlPayload, nil
	})
	sum1, err := SyncNBPReferenceRates(ctx, q, NBPReferenceSyncOptions{Fetcher: fetcher})
	if err != nil {
		t.Fatal(err)
	}
	if sum1.Status != "succeeded" || sum1.RowsWritten != 2 {
		t.Fatalf("sum1 = %+v", sum1)
	}
	sum2, err := SyncNBPReferenceRates(ctx, q, NBPReferenceSyncOptions{Fetcher: fetcher})
	if err != nil {
		t.Fatal(err)
	}
	if sum2.Status != "succeeded" || sum2.RowsWritten != 0 {
		t.Fatalf("sum2 = %+v", sum2)
	}
	latest, err := q.LatestNBPReferenceRateAsOf(ctx, "2026-01-15")
	if err != nil {
		t.Fatal(err)
	}
	if latest.EffectiveDate != "2025-12-04" || latest.RateBps != 400 {
		t.Fatalf("latest = %+v", latest)
	}
}
