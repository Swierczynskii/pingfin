package imports

import (
	"context"
	"testing"
)

func TestDefaultRegistryDetectsBossaAndXTB(t *testing.T) {
	reg := DefaultRegistry()

	bossaFile, err := ExtractCSV("my_bossa_export.csv", buildFullSyntheticBossaCSV(false, false))
	if err != nil {
		t.Fatalf("ExtractCSV: %v", err)
	}
	matches := reg.SniffFile(bossaFile)
	foundBossa := false
	for _, m := range matches {
		if m.ProfileID == "bossa_csv" {
			foundBossa = true
			if m.Confidence < 95 {
				t.Errorf("bossa confidence = %d, want >= 95", m.Confidence)
			}
		}
		if m.ProfileID == "xtb_xlsx" {
			t.Errorf("unexpected xtb match on csv: %+v", m)
		}
	}
	if !foundBossa {
		t.Fatalf("bossa_csv not detected: %+v", matches)
	}
	if imp, conf, ok := reg.BestMatch(bossaFile); !ok || imp.ID() != "bossa_csv" || conf < 95 {
		t.Errorf("BestMatch bossa = %v/%d/%v", imp, conf, ok)
	}

	usd := "USD"
	xtbContent := xtbBuildSyntheticWorkbook(t, "99900001", &usd, true, true, xtbDefaultCashRows(), true)
	xtbFile, err := ExtractFile("xtb_statement.xlsx", xtbContent)
	if err != nil {
		t.Fatalf("ExtractFile xtb: %v", err)
	}
	matches = reg.SniffFile(xtbFile)
	foundXTB := false
	for _, m := range matches {
		if m.ProfileID == "xtb_xlsx" {
			foundXTB = true
			if m.Confidence < 90 {
				t.Errorf("xtb confidence = %d, want >= 90", m.Confidence)
			}
		}
		if m.ProfileID == "bossa_csv" {
			t.Errorf("unexpected bossa match on xlsx: %+v", m)
		}
	}
	if !foundXTB {
		t.Fatalf("xtb_xlsx not detected: %+v", matches)
	}
	if imp, conf, ok := reg.BestMatch(xtbFile); !ok || imp.ID() != "xtb_xlsx" || conf < 90 {
		t.Errorf("BestMatch xtb = %v/%d/%v", imp, conf, ok)
	}

	other, err := ExtractCSV("unrelated.csv", []byte("Date,Ticker,Amount\n2026-01-01,CDR,10\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range reg.SniffFile(other) {
		if m.ProfileID == "bossa_csv" || m.ProfileID == "xtb_xlsx" {
			t.Errorf("unrelated csv matched %+v", m)
		}
	}
	if _, _, ok := reg.BestMatch(other); ok {
		t.Error("unrelated csv should not have BestMatch")
	}
}

func TestBossaAdapterCountsAndIdempotent(t *testing.T) {
	ctx := context.Background()
	reg := DefaultRegistry()
	imp, _, ok := reg.BestMatch(mustExtractCSV(t, "bossa.csv", buildFullSyntheticBossaCSV(false, false)))
	if !ok || imp.ID() != "bossa_csv" {
		t.Fatalf("detected importer = %v", imp)
	}
	payload := buildFullSyntheticBossaCSV(false, false)
	file, err := ExtractCSV("bossa.csv", payload)
	if err != nil {
		t.Fatal(err)
	}
	files := []ExtractedFile{file}

	mgr := openBossaTestDB(t)
	preview, err := imp.Preview(ctx, mgr.DB(), files, PreviewOptions{})
	if err != nil {
		t.Fatalf("adapter preview: %v", err)
	}
	if preview.Total != 20 || preview.New != 20 || preview.Duplicates != 0 || preview.Warnings != 0 ||
		len(preview.Rows) != 20 || len(preview.AccountsToCreate) != 3 || len(preview.InstrumentsToCreate) != 3 {
		t.Fatalf("preview = %+v", preview)
	}
	if preview.ProfileID != "bossa_csv" || preview.SourceSlug != "BOSSA" {
		t.Errorf("preview identity = %q/%q", preview.ProfileID, preview.SourceSlug)
	}

	result, err := imp.Commit(ctx, mgr, files, CommitOptions{})
	if err != nil {
		t.Fatalf("adapter commit: %v", err)
	}
	if len(result.CreatedInstrumentIDs) != result.CreatedInstruments || len(result.CreatedInstrumentTickers) != result.CreatedInstruments {
		t.Errorf("created instruments tracking = %+v", result)
	}
	if result.Inserted != 20 || result.CreatedAccounts != 3 || result.CreatedInstruments != 3 {
		t.Errorf("result = %+v", result)
	}
	result2, err := imp.Commit(ctx, mgr, files, CommitOptions{})
	if err != nil {
		t.Fatalf("adapter re-commit: %v", err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != len(preview.Rows) ||
		result2.CreatedAccounts != 0 || result2.CreatedInstruments != 0 ||
		len(result2.CreatedInstrumentIDs) != 0 {
		t.Errorf("re-commit = %+v", result2)
	}
}

func TestXTBAdapterMatchesLegacyCountsAndIdempotent(t *testing.T) {
	ctx := context.Background()
	usd := "USD"
	content := xtbBuildSyntheticWorkbook(t, "99900001", &usd, true, true, xtbDefaultCashRows(), true)
	filename := "xtb_USD_99900001_IKZE_2026-01-01_2026-01-31.xlsx"
	file, err := ExtractFile(filename, content)
	if err != nil {
		t.Fatal(err)
	}
	files := []ExtractedFile{file}
	reg := DefaultRegistry()
	imp, _, ok := reg.BestMatch(file)
	if !ok || imp.ID() != "xtb_xlsx" {
		t.Fatalf("detected importer = %v", imp)
	}

	mgr := openBossaTestDB(t)
	preview, err := imp.Preview(ctx, mgr.DB(), files, PreviewOptions{})
	if err != nil {
		t.Fatalf("adapter preview: %v", err)
	}
	if preview.Total != 18 || preview.New != 18 || preview.Duplicates != 0 || preview.Skipped != 0 ||
		len(preview.Rows) != 18 {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview.AccountsToCreate) != 1 || preview.AccountsToCreate[0] != "XTB IKZE 99900001" || len(preview.InstrumentsToCreate) != 4 {
		t.Errorf("to-create lists = %v / %v", preview.AccountsToCreate, preview.InstrumentsToCreate)
	}

	result, err := imp.Commit(ctx, mgr, files, CommitOptions{})
	if err != nil {
		t.Fatalf("adapter commit: %v", err)
	}
	if len(result.CreatedInstrumentIDs) != result.CreatedInstruments || len(result.CreatedInstrumentTickers) != result.CreatedInstruments {
		t.Errorf("created instruments tracking = %+v", result)
	}
	if result.Inserted != 18 || result.SkippedDuplicates != 0 || result.SkippedWarnings != 0 ||
		result.CreatedAccounts != 1 || result.CreatedInstruments != 4 {
		t.Errorf("result = %+v", result)
	}
	result2, err := imp.Commit(ctx, mgr, files, CommitOptions{})
	if err != nil {
		t.Fatalf("adapter re-commit: %v", err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != len(preview.Rows) ||
		result2.CreatedAccounts != 0 || result2.CreatedInstruments != 0 ||
		len(result2.CreatedInstrumentIDs) != 0 {
		t.Errorf("re-commit = %+v", result2)
	}
}

func mustExtractCSV(t *testing.T, filename string, content []byte) ExtractedFile {
	t.Helper()
	file, err := ExtractCSV(filename, content)
	if err != nil {
		t.Fatal(err)
	}
	return file
}
