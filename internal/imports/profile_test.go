package imports

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"pingfin/internal/db"
)

const syntheticProfileJSON = `{
  "id": "synthetic_broker",
  "name": "Synthetic Broker CSV",
  "source_slug": "SYNTH",
  "broker_name": "Synthetic Broker",
  "default_account_name": "Synthetic Account",
  "default_currency": "PLN",
  "default_exchange_mic": "XWAR",
  "format": "csv",
  "detect": {
    "required_headers": ["Data", "Walor", "Typ", "Liczba", "Kurs", "Płn"],
    "optional_headers": ["Opis"]
  },
  "columns": {
    "trade_date": ["Data"],
    "action": ["Typ"],
    "ticker": ["Walor", "Instrument"],
    "instrument_name": ["Nazwa Instrumentu", "Walor"],
    "exchange": ["Giełda"],
    "quantity": ["Liczba"],
    "unit_price": ["Kurs"],
    "price_currency": ["Waluta#0"],
    "fee": ["Prowizja"],
    "fee_currency": ["Waluta#1"],
    "tax": ["Podatek"],
    "currency": ["Waluta#2"],
    "gross_amount": ["Wartość"],
    "notes": ["Opis"]
  },
  "date_layouts": ["02.01.2006", "2006-01-02"],
  "decimal_locale": "pl",
  "action_map": {
    "kupno": "BUY",
    "sprzedaz": "SELL",
    "dywidenda": "DIVIDEND",
    "podatek od dywidendy": "TAX"
  },
  "exchange_map": {
    "WWA-GPW": "XWAR",
    "GBR-LSE": "XLON"
  },
  "currency_transforms": {
    "GBX": {"to": "GBP", "divisor": "100"},
    "GBp": {"to": "GBP", "divisor": "100"}
  },
  "skip_rows": [
    {"prefixes": ["Suma", "Razem", "Podsumowanie"]}
  ]
}`

func syntheticProfile(t *testing.T) BrokerProfile {
	t.Helper()
	adjusted := strings.Replace(syntheticProfileJSON, `"Płn"`, `"Waluta"`, 1)
	var p BrokerProfile
	if err := json.Unmarshal([]byte(adjusted), &p); err != nil {
		t.Fatalf("unmarshal profile: %v", err)
	}
	return p
}

func syntheticCSV(t *testing.T) []byte {
	t.Helper()
	lines := []string{
		"Raport portfela",
		"wygenerowany 2026-01-01",
		"Data;WALOR;Giełda;Typ;Liczba;Kurs;Waluta;Prowizja;Waluta;Podatek;Waluta;Wartość;Nazwa   Instrumentu;Opis",
		"02.01.2026;CDR;;kupno;10;100,00;PLN;5,00;PLN;0,00;PLN;1 000,00;CD Projekt;Kupno CDR",
		"03.01.2026;AZN;GBR-LSE;kupno;2;1 200,00;GBX;10,00;GBX;0,00;GBX;2 400,00;AstraZeneca;Kupno AZN",
		"04.01.2026;CDR;;dywidenda;;;PLN;;PLN;5,00;PLN;50,00;CD Projekt;Dywidenda KGHM",
		"05.01.2026;CDR;;podatek od dywidendy;;;PLN;;PLN;5,00;PLN;5,00;CD Projekt;WHT",
		"Suma;;;;0;0;;0;;5,00;;50,00;;",
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func extractSyntheticFile(t *testing.T, csv string) ExtractedFile {
	t.Helper()
	file, err := ExtractCSV("synthetic.csv", []byte(csv))
	if err != nil {
		t.Fatalf("ExtractCSV: %v", err)
	}
	return file
}

func TestDeclarativeProfileParseVariants(t *testing.T) {
	profile := syntheticProfile(t)
	if err := ValidateBrokerProfile(profile); err != nil {
		t.Fatalf("ValidateBrokerProfile: %v", err)
	}
	imp, err := NewDeclarativeImporter(profile)
	if err != nil {
		t.Fatalf("NewDeclarativeImporter: %v", err)
	}
	file := extractSyntheticFile(t, string(syntheticCSV(t)))
	rows, warnings, err := imp.Parse(file)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4 (%v warnings=%v)", len(rows), rows, warnings)
	}
	buy := rows[0]
	if buy.TxType != "BUY" || buy.Ticker != "CDR" || buy.InstrumentName != "CD Projekt" || buy.Currency != "PLN" ||
		buy.Quantity.String() != "10" || buy.UnitPrice.String() != "100" || buy.GrossAmount.String() != "1000" ||
		buy.Fee.String() != "5" || buy.NetAmount.String() != "-1005" || buy.ExchangeMIC != "XWAR" {
		t.Errorf("buy row = %+v", buy)
	}
	gbx := rows[1]
	if gbx.Currency != "GBP" || gbx.ExchangeMIC != "XLON" || gbx.UnitPrice.String() != "12" ||
		gbx.GrossAmount.String() != "24" || gbx.Fee.String() != "0.1" || gbx.NetAmount.String() != "-24.1" {
		t.Errorf("GBX row = %+v", gbx)
	}
	div := rows[2]
	if div.TxType != "DIVIDEND" || div.GrossAmount.String() != "50" || div.Tax.String() != "5" || div.NetAmount.String() != "45" {
		t.Errorf("dividend row = %+v", div)
	}
	tax := rows[3]
	if tax.TxType != "TAX" || tax.Tax.String() != "5" || tax.NetAmount.String() != "-5" {
		t.Errorf("standalone tax row = %+v", tax)
	}
	for _, r := range rows {
		if r.Warning != "" {
			t.Errorf("unexpected warning row %d: %s", r.RowNumber, r.Warning)
		}
	}
}

func TestDeclarativeRegistrySniffDetect(t *testing.T) {
	profile := syntheticProfile(t)
	imp, err := NewDeclarativeImporter(profile)
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	reg.Register(imp)
	file := extractSyntheticFile(t, string(syntheticCSV(t)))
	matches := reg.SniffFile(file)
	if len(matches) != 1 || matches[0].ProfileID != "synthetic_broker" || matches[0].Confidence < 70 {
		t.Fatalf("matches = %+v", matches)
	}
	best, conf, ok := reg.BestMatch(file)
	if !ok || best.ID() != "synthetic_broker" || conf < 50 {
		t.Errorf("BestMatch = %v/%d/%v", best, conf, ok)
	}
	other := extractSyntheticFile(t, "Date,Ticker,Amount\n2026-01-01,CDR,10\n")
	if matches := reg.SniffFile(other); len(matches) != 0 {
		t.Errorf("non-matching matches = %+v", matches)
	}
	if _, _, ok := reg.BestMatch(other); ok {
		t.Error("non-matching BestMatch should be false")
	}
	if conf := imp.Detect(ExtractedFile{Filename: "x.xlsx", Format: FileFormatXLSX}); conf != 0 {
		t.Errorf("format mismatch Detect = %d, want 0", conf)
	}
}

func TestDeclarativeProfilePreviewCommitIdempotent(t *testing.T) {
	profile := syntheticProfile(t)
	imp, err := NewDeclarativeImporter(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	ctx := context.Background()
	file := extractSyntheticFile(t, string(syntheticCSV(t)))
	files := []ExtractedFile{file}

	preview, err := imp.Preview(ctx, mgr.DB(), files, PreviewOptions{})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if preview.Total != 4 || preview.New != 4 || preview.Duplicates != 0 || preview.Warnings != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview.AccountsToCreate) != 1 || preview.AccountsToCreate[0] != "Synthetic Account" {
		t.Errorf("accounts to create = %v", preview.AccountsToCreate)
	}
	if len(preview.InstrumentsToCreate) != 2 || preview.InstrumentsToCreate[0] != "AZN" || preview.InstrumentsToCreate[1] != "CDR" {
		t.Errorf("instruments to create = %v", preview.InstrumentsToCreate)
	}

	result, err := imp.Commit(ctx, mgr, files, CommitOptions{})
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if result.Inserted != 4 || result.CreatedAccounts != 1 || result.CreatedInstruments != 2 {
		t.Fatalf("commit result = %+v", result)
	}
	var yf, stooq string
	if err := mgr.DB().QueryRowContext(ctx, "SELECT yfinance_symbol, stooq_symbol FROM instruments WHERE ticker='CDR'").Scan(&yf, &stooq); err != nil {
		t.Fatalf("query CDR: %v", err)
	}
	if yf != "CDR.WA" || stooq != "cdr" {
		t.Errorf("CDR symbols = %q/%q", yf, stooq)
	}
	if err := mgr.DB().QueryRowContext(ctx, "SELECT yfinance_symbol, stooq_symbol FROM instruments WHERE ticker='AZN'").Scan(&yf, &stooq); err != nil {
		t.Fatalf("query AZN: %v", err)
	}
	if yf != "AZN.L" || stooq != "azn.uk" {
		t.Errorf("AZN symbols = %q/%q", yf, stooq)
	}
	var gross, fee, net, tax int64
	if err := mgr.DB().QueryRowContext(ctx, "SELECT gross_amount_minor, fee_minor, net_amount_minor, tax_minor FROM transactions WHERE notes='Kupno AZN'").Scan(&gross, &fee, &net, &tax); err != nil {
		t.Fatalf("query AZN tx: %v", err)
	}
	if gross != 2400 || fee != 10 || net != -2410 || tax != 0 {
		t.Errorf("AZN tx amounts = gross %d fee %d net %d tax %d", gross, fee, net, tax)
	}
	if err := mgr.DB().QueryRowContext(ctx, "SELECT tax_minor, net_amount_minor FROM transactions WHERE notes='Dywidenda KGHM'").Scan(&tax, &net); err != nil {
		t.Fatalf("query dividend tx: %v", err)
	}
	if tax != 500 || net != 4500 {
		t.Errorf("dividend tx tax/net = %d/%d, want 500/4500", tax, net)
	}

	preview2, err := imp.Preview(ctx, mgr.DB(), files, PreviewOptions{})
	if err != nil {
		t.Fatalf("re-preview: %v", err)
	}
	if preview2.New != 0 || preview2.Duplicates != 4 || len(preview2.AccountsToCreate) != 0 || len(preview2.InstrumentsToCreate) != 0 {
		t.Errorf("re-preview = %+v", preview2)
	}
	result2, err := imp.Commit(ctx, mgr, files, CommitOptions{})
	if err != nil {
		t.Fatalf("re-commit: %v", err)
	}
	if result2.Inserted != 0 || result2.SkippedDuplicates != 4 || result2.CreatedAccounts != 0 || result2.CreatedInstruments != 0 {
		t.Errorf("re-commit = %+v", result2)
	}
}
