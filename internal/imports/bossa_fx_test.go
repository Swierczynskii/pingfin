package imports

import (
	"strings"
	"testing"
)

func bossaTestCSV(lines ...string) []byte {
	return []byte("Data;Rachunek;Waluta;Tytuł operacji;Wartość\n" + strings.Join(lines, "\n") + "\n")
}

func bossaRequireNoWarning(t *testing.T, row *BossaParsedRow) {
	t.Helper()
	if row.Warning != nil {
		t.Fatalf("row %d unexpected warning: %s", row.RowNumber, *row.Warning)
	}
	if row.Status != BossaRowStatusNew {
		t.Fatalf("row %d status=%q want %q", row.RowNumber, row.Status, BossaRowStatusNew)
	}
}

func bossaRequireWarningContains(t *testing.T, row *BossaParsedRow, fragment string) {
	t.Helper()
	if row.Warning == nil || !strings.Contains(*row.Warning, fragment) {
		t.Fatalf("row %d warning=%v want containing %q", row.RowNumber, row.Warning, fragment)
	}
	if row.Status != BossaRowStatusWarning {
		t.Fatalf("row %d status=%q want %q", row.RowNumber, row.Status, BossaRowStatusWarning)
	}
}

func bossaFindRowByTxType(t *testing.T, rows []*BossaParsedRow, txType string) *BossaParsedRow {
	t.Helper()
	for _, row := range rows {
		if row.TxType != nil && *row.TxType == txType {
			return row
		}
	}
	t.Fatalf("missing %s row", txType)
	return nil
}

func TestBossaFXPairingOrderIndependent(t *testing.T) {
	outLine := "04.12.2024;IKZE 626739;PLN;Wymiana waluty PLN/EUR 4.2980;-1488,29"
	inLine := "04.12.2024;IKZE 626739;EUR;Wymiana waluty PLN/EUR 4.2980;346,28"
	for _, tc := range []struct {
		name  string
		lines []string
	}{
		{"out-before-in", []string{outLine, inLine}},
		{"in-before-out", []string{inLine, outLine}},
		{"reversed-title-direction", []string{inLine, "04.12.2024;IKZE 626739;PLN;Wymiana waluty EUR/PLN 4.2980;-1488,29"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := parseBossaCSVForTest(bossaTestCSV(tc.lines...))
			if err != nil {
				t.Fatal(err)
			}
			outRow := bossaFindRowByTxType(t, rows, "FX_OUT")
			inRow := bossaFindRowByTxType(t, rows, "FX_IN")
			bossaRequireNoWarning(t, outRow)
			bossaRequireNoWarning(t, inRow)
			if outRow.FxPairID == nil || inRow.FxPairID == nil {
				t.Fatalf("missing pair ids out=%v in=%v", outRow.FxPairID, inRow.FxPairID)
			}
			want := "fx:2024-12-04:IKZE 626739:PLN->EUR:1"
			if *outRow.FxPairID != want || *inRow.FxPairID != want {
				t.Fatalf("pair ids out=%q in=%q want %q", *outRow.FxPairID, *inRow.FxPairID, want)
			}
		})
	}
}

func TestBossaFXPairingRoundingTolerance(t *testing.T) {
	rows, err := parseBossaCSVForTest(bossaTestCSV(
		"12.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-425,00",
		"12.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2501;100,01",
	))
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].FxPairID == nil || rows[1].FxPairID == nil || *rows[0].FxPairID != *rows[1].FxPairID {
		t.Fatalf("rounding-tolerant legs not paired: %v %v", rows[0].FxPairID, rows[1].FxPairID)
	}
	bossaRequireNoWarning(t, rows[0])
	bossaRequireNoWarning(t, rows[1])
}

func TestBossaFXMultipleSameDayPairs(t *testing.T) {
	checkPairs := func(t *testing.T, rows []*BossaParsedRow, pairs [][2]int) {
		t.Helper()
		seen := map[string]bool{}
		for _, row := range rows {
			bossaRequireNoWarning(t, row)
		}
		for _, pair := range pairs {
			a, b := rows[pair[0]], rows[pair[1]]
			if a.FxPairID == nil || b.FxPairID == nil {
				t.Fatalf("pair %v missing ids: %v %v", pair, a.FxPairID, b.FxPairID)
			}
			if *a.FxPairID != *b.FxPairID {
				t.Fatalf("pair %v ids differ: %q %q", pair, *a.FxPairID, *b.FxPairID)
			}
			if seen[*a.FxPairID] {
				t.Fatalf("duplicate pair id %q", *a.FxPairID)
			}
			seen[*a.FxPairID] = true
		}
		if len(seen) != len(pairs) {
			t.Fatalf("distinct pair ids=%d want %d", len(seen), len(pairs))
		}
	}
	t.Run("different-rates", func(t *testing.T) {
		rows, err := parseBossaCSVForTest(bossaTestCSV(
			"10.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-425,00",
			"10.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2000;-840,00",
			"10.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2000;200,00",
			"10.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2500;100,00",
		))
		if err != nil {
			t.Fatal(err)
		}
		checkPairs(t, rows, [][2]int{{0, 3}, {1, 2}})
	})
	t.Run("same-rate", func(t *testing.T) {
		rows, err := parseBossaCSVForTest(bossaTestCSV(
			"10.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-425,00",
			"10.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-850,00",
			"10.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2500;100,00",
			"10.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2500;200,00",
		))
		if err != nil {
			t.Fatal(err)
		}
		checkPairs(t, rows, [][2]int{{0, 2}, {1, 3}})
	})
}

func TestBossaFXUnpairedAndMismatchedLegsWarn(t *testing.T) {
	cases := []struct {
		name     string
		lines    []string
		outFrag  string
		inFrag   string
		onlyType string
	}{
		{
			name: "mismatched-amount",
			lines: []string{
				"12.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-425,00",
				"12.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2500;100,50",
			},
			outFrag: "Unpaired FX outflow",
			inFrag:  "Unpaired FX inflow",
		},
		{
			name: "mismatched-rate",
			lines: []string{
				"12.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-425,00",
				"12.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.5000;100,00",
			},
			outFrag: "Unpaired FX outflow",
			inFrag:  "Unpaired FX inflow",
		},
		{
			name: "unpaired-outflow",
			lines: []string{
				"12.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-425,00",
			},
			outFrag:  "Unpaired FX outflow",
			onlyType: "FX_OUT",
		},
		{
			name: "unpaired-inflow",
			lines: []string{
				"12.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2500;100,00",
			},
			inFrag:   "Unpaired FX inflow",
			onlyType: "FX_IN",
		},
		{
			name: "different-dates",
			lines: []string{
				"12.01.2025;IKE 111111;PLN;Wymiana waluty PLN/EUR 4.2500;-425,00",
				"13.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2500;100,00",
			},
			outFrag: "Unpaired FX outflow",
			inFrag:  "Unpaired FX inflow",
		},
		{
			name: "currency-not-in-title",
			lines: []string{
				"12.01.2025;IKE 111111;USD;Wymiana waluty PLN/EUR 4.2500;-425,00",
				"12.01.2025;IKE 111111;EUR;Wymiana waluty PLN/EUR 4.2500;100,00",
			},
			outFrag: "FX outflow currency (USD) does not match PLN/EUR.",
			inFrag:  "Unpaired FX inflow",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := parseBossaCSVForTest(bossaTestCSV(tc.lines...))
			if err != nil {
				t.Fatal(err)
			}
			if tc.onlyType == "FX_OUT" {
				outRow := bossaFindRowByTxType(t, rows, "FX_OUT")
				bossaRequireWarningContains(t, outRow, tc.outFrag)
				if outRow.FxPairID != nil {
					t.Fatalf("unpaired outflow has pair id %q", *outRow.FxPairID)
				}
				return
			}
			if tc.onlyType == "FX_IN" {
				inRow := bossaFindRowByTxType(t, rows, "FX_IN")
				bossaRequireWarningContains(t, inRow, tc.inFrag)
				if inRow.FxPairID != nil {
					t.Fatalf("unpaired inflow has pair id %q", *inRow.FxPairID)
				}
				return
			}
			outRow := bossaFindRowByTxType(t, rows, "FX_OUT")
			inRow := bossaFindRowByTxType(t, rows, "FX_IN")
			bossaRequireWarningContains(t, outRow, tc.outFrag)
			bossaRequireWarningContains(t, inRow, tc.inFrag)
			if outRow.FxPairID != nil || inRow.FxPairID != nil {
				t.Fatalf("mismatched legs paired: %v %v", outRow.FxPairID, inRow.FxPairID)
			}
		})
	}
}

func TestBossaDividendCrossCurrencySettlementNoWarning(t *testing.T) {
	t.Run("without-trade-context", func(t *testing.T) {
		rows, err := parseBossaCSVForTest(bossaTestCSV(
			"27.05.2025;IKZE 626739;USD;Wypłata dywidendy netto DBK 73.62% EUR;1,44",
			"28.05.2025;IKZE 626739;USD;Odwołanie przez emitenta wypłaconej dywidendy DBK EUR;-4,01",
		))
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			bossaRequireNoWarning(t, row)
			if row.Currency != "USD" {
				t.Fatalf("row %d currency=%q want USD", row.RowNumber, row.Currency)
			}
		}
	})
	t.Run("with-matching-instrument-currency", func(t *testing.T) {
		rows, err := parseBossaCSVForTest(bossaTestCSV(
			"05.01.2025;IKZE 626739;EUR;Rozliczenie transakcji kupna: Deutsche Bank AG (DE0005140008) DBK 20.000000 x 15.000000 EUR nr Z20000000002;-300,00",
			"27.05.2025;IKZE 626739;USD;Wypłata dywidendy netto DBK 73.62% EUR;1,44",
			"28.05.2025;IKZE 626739;USD;Odwołanie przez emitenta wypłaconej dywidendy DBK EUR;-4,01",
		))
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			bossaRequireNoWarning(t, row)
		}
	})
}

func TestBossaDividendInconsistentCurrencyStillWarns(t *testing.T) {
	rows, err := parseBossaCSVForTest(bossaTestCSV(
		"05.01.2025;IKE 111111;USD;Rozliczenie transakcji kupna: Acme Corp (US0000000001) ACME 10.000000 x 5.000000 USD nr Z1;-50,00",
		"27.05.2025;IKE 111111;USD;Wypłata dywidendy netto ACME 73.62% EUR;1,44",
		"28.05.2025;IKE 111111;USD;Odwołanie przez emitenta wypłaconej dywidendy ACME EUR;-4,01",
	))
	if err != nil {
		t.Fatal(err)
	}
	bossaRequireNoWarning(t, rows[0])
	for _, row := range rows[1:] {
		bossaRequireWarningContains(t, row, "Currency mismatch between Waluta (USD) and title (EUR).")
	}
}

func TestBossaTradeCurrencyMismatchWarningGuardrail(t *testing.T) {
	rows, err := parseBossaCSVForTest(bossaTestCSV(
		"05.01.2025;IKE 111111;USD;Rozliczenie transakcji kupna: Deutsche Bank AG (DE0005140008) DBK 20.000000 x 15.000000 EUR nr 100000000001;-304,00",
		"06.01.2025;IKE 111111;USD;Rozliczenie transakcji sprzedaży: Deutsche Bank AG (DE0005140008) DBK 5.000000 x 16.000000 EUR nr 100000000002;80,00",
	))
	if err != nil {
		t.Fatal(err)
	}
	buy := bossaFindRowByTxType(t, rows, "BUY")
	sell := bossaFindRowByTxType(t, rows, "SELL")
	bossaRequireWarningContains(t, buy, "Currency mismatch between Waluta (USD) and title (EUR).")
	bossaRequireWarningContains(t, sell, "Currency mismatch between Waluta (USD) and title (EUR).")
}
