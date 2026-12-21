package ops

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

const RedactedValue = "[REDACTED]"

var UserOwnedTables = []string{
	"accounts",
	"instruments",
	"transactions",
	"cash_balances",
	"manual_prices",
	"bond_purchases",
	"bond_redemptions",
	"bond_period_rates",
	"cpi_monthly",
	"app_settings",
}

var secretKeyMarkers = []string{"key", "secret", "token", "password", "passphrase", "credential"}

func isSecretSetting(key string, isSecret bool) bool {
	if isSecret {
		return true
	}
	lowered := strings.ToLower(key)
	for _, marker := range secretKeyMarkers {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}

type orderedRow struct {
	keys []string
	vals []any
}

func (r orderedRow) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range r.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		keyJSON, _ := json.Marshal(k)
		buf.Write(keyJSON)
		buf.WriteByte(':')
		valJSON, err := json.Marshal(r.vals[i])
		if err != nil {
			return nil, err
		}
		buf.Write(valJSON)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func normalizeValue(v any) any {
	switch value := v.(type) {
	case []byte:
		return string(value)
	default:
		return v
	}
}

func fetchUserTableRows(ctx context.Context, handle *sql.DB, table string) ([]string, []orderedRow, error) {
	rows, err := handle.QueryContext(ctx, fmt.Sprintf("SELECT * FROM %s ORDER BY 1", sqlutil.QuoteIdentifier(table)))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	keyIdx, secretIdx := -1, -1
	for i, c := range columns {
		if c == "key" {
			keyIdx = i
		}
		if c == "is_secret" {
			secretIdx = i
		}
	}
	var out []orderedRow
	for rows.Next() {
		raw := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		vals := make([]any, len(columns))
		for i, v := range raw {
			vals[i] = normalizeValue(v)
		}
		if table == "app_settings" {
			key := ""
			if keyIdx >= 0 {
				if s, ok := vals[keyIdx].(string); ok {
					key = s
				} else if vals[keyIdx] != nil {
					key = fmt.Sprint(vals[keyIdx])
				}
			}
			isSecret := false
			if secretIdx >= 0 {
				switch v := vals[secretIdx].(type) {
				case int64:
					isSecret = v != 0
				case string:
					isSecret = v == "1" || strings.EqualFold(v, "true")
				}
			}
			if isSecretSetting(key, isSecret) {
				for i, c := range columns {
					if c == "value" {
						vals[i] = RedactedValue
					}
				}
			}
		}
		out = append(out, orderedRow{keys: columns, vals: vals})
	}
	if out == nil {
		out = []orderedRow{}
	}
	return columns, out, rows.Err()
}

func collectUserExport(ctx context.Context, handle *sql.DB) (map[string][]string, map[string][]orderedRow, error) {
	tables, err := listTables(ctx, handle)
	if err != nil {
		return nil, nil, err
	}
	existing := make(map[string]bool, len(tables))
	for _, t := range tables {
		existing[t] = true
	}
	columnsByTable := make(map[string][]string, len(UserOwnedTables))
	rowsByTable := make(map[string][]orderedRow, len(UserOwnedTables))
	for _, table := range UserOwnedTables {
		if !existing[table] {
			return nil, nil, &ValidationError{Message: fmt.Sprintf("Database is missing user table '%s'", table)}
		}
		cols, rows, err := fetchUserTableRows(ctx, handle, table)
		if err != nil {
			return nil, nil, err
		}
		columnsByTable[table] = cols
		rowsByTable[table] = rows
	}
	return columnsByTable, rowsByTable, nil
}

func ExportUserDataJSON(ctx context.Context, handle *sql.DB) (string, error) {
	if handle == nil {
		return "", fmt.Errorf("export user data: nil db handle")
	}
	_, rowsByTable, err := collectUserExport(ctx, handle)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	buf.WriteString("{\n  \"exported_at\": ")
	stamp, _ := json.Marshal(timeutil.UTCNowISO(time.Time{}))
	buf.Write(stamp)
	buf.WriteString(",\n  \"tables\": {")
	for i, table := range UserOwnedTables {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString("\n    ")
		nameJSON, _ := json.Marshal(table)
		buf.Write(nameJSON)
		buf.WriteString(": ")
		rowsJSON, err := json.MarshalIndent(rowsByTable[table], "    ", "  ")
		if err != nil {
			return "", err
		}
		buf.Write(rowsJSON)
	}
	buf.WriteString("\n  }\n}")
	return buf.String(), nil
}

func ExportUserDataZipCSV(ctx context.Context, handle *sql.DB) ([]byte, error) {
	if handle == nil {
		return nil, fmt.Errorf("export user data: nil db handle")
	}
	columnsByTable, rowsByTable, err := collectUserExport(ctx, handle)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, table := range UserOwnedTables {
		var csvBuf bytes.Buffer
		w := csv.NewWriter(&csvBuf)
		if err := w.Write(columnsByTable[table]); err != nil {
			return nil, err
		}
		for _, row := range rowsByTable[table] {
			record := make([]string, len(row.vals))
			for i, v := range row.vals {
				if v == nil {
					record[i] = ""
				} else {
					record[i] = fmt.Sprint(v)
				}
			}
			if err := w.Write(record); err != nil {
				return nil, err
			}
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return nil, err
		}
		fw, err := zw.Create(table + ".csv")
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(csvBuf.Bytes()); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
