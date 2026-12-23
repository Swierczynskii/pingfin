package imports

import (
	"context"
	"path/filepath"
	"testing"

	"pingfin/internal/db"
)

func TestBuildGenericCSVProfileValidationAndNormalization(t *testing.T) {
	invalid := []GenericCSVMapping{
		{},
		{DateCol: "Data"},
		{DateCol: "Data", QuantityCol: "Qty"},
		{DateCol: "Data", GrossAmountCol: "Wartosc", DateLayout: "bogus-layout"},
		{DateCol: "Data", GrossAmountCol: "Wartosc", DecimalLocale: "bogus"},
		{DateCol: "Data", GrossAmountCol: "Wartosc", DefaultCurrency: "xx"},
		{DateCol: "Data", GrossAmountCol: "Wartosc", DefaultTxType: "BOGUS"},
		{DateCol: "Data", GrossAmountCol: "Wartosc", ActionMap: map[string]string{"x": "BOGUS"}},
		{DateCol: "Data", NetAmountCol: "Amount"},
	}
	for i, m := range invalid {
		if _, err := BuildGenericCSVProfile(m); err == nil {
			t.Errorf("case %d expected validation error for %+v", i, m)
		}
	}
	profile, err := BuildGenericCSVProfile(GenericCSVMapping{
		PresetID:        "My Preset!",
		PresetName:      "My CSV",
		BrokerName:      "My Broker",
		SourceSlug:      " my broker!! ",
		DefaultCurrency: "pln",
		DateLayout:      "DD.MM.YYYY",
		DecimalLocale:   "PL",
		DateCol:         "Data",
		ActionCol:       "Typ",
		TickerCol:       "Walor",
		QuantityCol:     "Ilosc",
		UnitPriceCol:    "Kurs",
		GrossAmountCol:  "Wartosc",
		CurrencyCol:     "Waluta",
		ActionMap:       map[string]string{"kupno": "BUY"},
	})
	if err != nil {
		t.Fatalf("BuildGenericCSVProfile: %v", err)
	}
	if profile.ID != "custom_my_preset" || profile.SourceSlug != "MY_BROKER" || profile.DefaultCurrency != "PLN" {
		t.Errorf("normalized profile = %+v", profile)
	}
	if profile.DecimalLocale != "pl" || len(profile.DateLayouts) != 1 || profile.DateLayouts[0] != "02.01.2006" {
		t.Errorf("formats = %q %v", profile.DecimalLocale, profile.DateLayouts)
	}
	if profile.ActionMap["sell"] != "SELL" || profile.ActionMap["kupno"] != "BUY" {
		t.Errorf("action map = %v", profile.ActionMap)
	}
	if len(profile.Detect.RequiredHeaders) != 7 {
		t.Errorf("required headers = %v", profile.Detect.RequiredHeaders)
	}
	auto := GenericCSVMapping{DateCol: "Date", NetAmountCol: "Amount", DefaultTxType: "DEPOSIT"}
	autoProfile, err := BuildGenericCSVProfile(auto)
	if err != nil {
		t.Fatalf("auto profile: %v", err)
	}
	if autoProfile.SourceSlug != "GENERIC_CSV" || autoProfile.ID != "custom_profile" || len(autoProfile.DateLayouts) < 2 {
		t.Errorf("defaults = %+v", autoProfile)
	}
}

func TestGenericCSVCustomProfileEndToEnd(t *testing.T) {
	ctx := context.Background()
	mapping := GenericCSVMapping{
		PresetID:        "my_csv",
		PresetName:      "My CSV",
		BrokerName:      "My Broker",
		SourceSlug:      "custom broker",
		DefaultCurrency: "PLN",
		DateLayout:      "DD.MM.YYYY",
		DecimalLocale:   "pl",
		DateCol:         "Data",
		ActionCol:       "Typ",
		TickerCol:       "Walor",
		QuantityCol:     "Ilosc",
		UnitPriceCol:    "Kurs",
		GrossAmountCol:  "Wartosc",
		CurrencyCol:     "Waluta",
		NotesCol:        "Opis",
	}
	profile, err := BuildGenericCSVProfile(mapping)
	if err != nil {
		t.Fatalf("BuildGenericCSVProfile: %v", err)
	}
	if profile.ID != "custom_my_csv" {
		t.Fatalf("profile ID = %q", profile.ID)
	}
	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	if err := SaveCustomProfile(ctx, mgr, profile); err != nil {
		t.Fatalf("SaveCustomProfile: %v", err)
	}
	loaded, err := LoadCustomProfiles(ctx, mgr.Queries())
	if err != nil || len(loaded) != 1 || loaded[0].ID != "custom_my_csv" {
		t.Fatalf("LoadCustomProfiles = %+v err=%v", loaded, err)
	}

	csv := "Data;Typ;Walor;Ilosc;Kurs;Wartosc;Waluta;Opis\n" +
		"15.01.2026;Kupno;XYZ;5;20,00;100,00;PLN;Test buy\n" +
		"16.01.2026;Deposit;;;;500,00;PLN;Deposit\n"
	file, err := ExtractCSV("custom.csv", []byte(csv))
	if err != nil {
		t.Fatalf("ExtractCSV: %v", err)
	}
	files := []ExtractedFile{file}

	reg, err := RegistryWithCustomProfiles(ctx, mgr.Queries())
	if err != nil {
		t.Fatalf("RegistryWithCustomProfiles: %v", err)
	}
	matches := reg.SniffFile(file)
	found := false
	for _, m := range matches {
		if m.ProfileID == "custom_my_csv" {
			found = true
			if m.Confidence < 70 {
				t.Errorf("confidence = %d, want >= 70", m.Confidence)
			}
		}
	}
	if !found {
		t.Fatalf("custom profile not detected: %+v", matches)
	}
	imp, _, ok := reg.BestMatch(file)
	if !ok || imp.ID() != "custom_my_csv" {
		t.Fatalf("BestMatch = %v/%v", imp, ok)
	}
	preview, err := imp.Preview(ctx, mgr.DB(), files, PreviewOptions{})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if preview.Total != 2 || preview.New != 2 || preview.Warnings != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview.InstrumentsToCreate) != 1 || preview.InstrumentsToCreate[0] != "XYZ" {
		t.Errorf("instruments to create = %v", preview.InstrumentsToCreate)
	}
	result, err := imp.Commit(ctx, mgr, files, CommitOptions{})
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if result.Inserted != 2 || result.CreatedAccounts != 1 || result.CreatedInstruments != 1 {
		t.Fatalf("commit result = %+v", result)
	}
	var source string
	if err := mgr.DB().QueryRowContext(ctx, "SELECT source FROM transactions LIMIT 1").Scan(&source); err != nil {
		t.Fatalf("query source: %v", err)
	}
	if source != "CUSTOM_BROKER" {
		t.Errorf("source = %q, want CUSTOM_BROKER", source)
	}
	var yf, stooq string
	if err := mgr.DB().QueryRowContext(ctx, "SELECT yfinance_symbol, stooq_symbol FROM instruments WHERE ticker='XYZ'").Scan(&yf, &stooq); err != nil {
		t.Fatalf("query instrument: %v", err)
	}
	if yf != "XYZ.WA" || stooq != "xyz" {
		t.Errorf("symbols = %q/%q", yf, stooq)
	}

	reg2, err := RegistryWithCustomProfiles(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	imp2, _, ok := reg2.BestMatch(file)
	if !ok || imp2.ID() != "custom_my_csv" {
		t.Fatalf("second BestMatch = %v/%v", imp2, ok)
	}
	result2, err := imp2.Commit(ctx, mgr, files, CommitOptions{})
	if err != nil {
		t.Fatalf("re-commit: %v", err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != 2 || result2.CreatedInstruments != 0 {
		t.Errorf("re-commit = %+v", result2)
	}

	if err := DeleteCustomProfile(ctx, mgr, "custom_my_csv"); err != nil {
		t.Fatalf("DeleteCustomProfile: %v", err)
	}
	afterDelete, err := LoadCustomProfiles(ctx, mgr.Queries())
	if err != nil || len(afterDelete) != 0 {
		t.Fatalf("after delete profiles = %+v err=%v", afterDelete, err)
	}
	reg3, err := RegistryWithCustomProfiles(ctx, mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range reg3.SniffFile(file) {
		if m.ProfileID == "custom_my_csv" {
			t.Errorf("deleted profile still detected: %+v", m)
		}
	}

	if err := db.SaveCustomImportProfilesJSON(ctx, mgr, []byte(`{"not":"array"}`)); err == nil {
		t.Error("SaveCustomImportProfilesJSON should reject non-array JSON")
	}
}
