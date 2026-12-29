package db

import (
	"regexp"
	"strings"
)

var (
	etlRunsCPICheckRe            = regexp.MustCompile(`(?is)\bCHECK\s*\(\s*(?:"job_type"|job_type)\s+IN\s*\([^)]*'CPI'[^)]*\)\s*\)`)
	etlRunsCreateRe              = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"etl_runs"|etl_runs)\s*\(`)
	transactionsSourceINRe       = regexp.MustCompile(`(?is)(?:^|[^A-Za-z0-9_])(?:"source"|source)\s+IN\s*\([^)]*\)`)
	transactionsSourceUpperRe    = regexp.MustCompile(`(?is)(?:^|[^A-Za-z0-9_])(?:"source"|source)\s*=\s*upper\s*\(\s*(?:"source"|source)\s*\)`)
	transactionsSourceNonEmptyRe = regexp.MustCompile(`(?is)length\s*\(\s*trim\s*\(\s*(?:"source"|source)\s*\)\s*\)\s*>\s*0`)
	transactionsSourceSlugRe     = regexp.MustCompile(`(?is)(?:^|[^A-Za-z0-9_])(?:"source"|source)\s+GLOB\s+'[^']*'`)
	transactionsSourceNotSlugRe  = regexp.MustCompile(`(?is)(?:^|[^A-Za-z0-9_])(?:"source"|source)\s+NOT\s+GLOB\s+'[^']*'`)
	transactionsCreateRe         = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"transactions"|transactions)\s*\(`)
	benchmarkSymbolColumnRe      = regexp.MustCompile(`(?is)(?:^|[,(])\s*(?:"symbol"|symbol)\s+TEXT\b`)
	quantityUnitColumnRe         = regexp.MustCompile(`(?is)(?:^|[,(])\s*(?:"quantity_unit"|quantity_unit)\s+TEXT\b`)
	createTableRe                = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+`)
	createUniqueIdxRe            = regexp.MustCompile(`(?i)\bCREATE\s+UNIQUE\s+INDEX\s+`)
	createIndexRe                = regexp.MustCompile(`(?i)\bCREATE\s+INDEX\s+`)
	createObjectRe               = regexp.MustCompile(`(?i)\bCREATE\s+(?:TABLE|UNIQUE\s+INDEX|INDEX)\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"([^"]+)"|([A-Za-z0-9_]+))`)
)

func EtlRunsHasCPICheck(ddl string) bool {
	return etlRunsCPICheckRe.MatchString(ddl)
}

func BenchmarkPricesHasSymbolColumn(ddl string) bool {
	return benchmarkSymbolColumnRe.MatchString(ddl)
}

func InstrumentsHasQuantityUnitColumn(ddl string) bool {
	return quantityUnitColumnRe.MatchString(ddl)
}

func TransactionsHasFlexibleSourceCheck(ddl string) bool {
	if ddl == "" || transactionsSourceINRe.MatchString(ddl) {
		return false
	}
	if !transactionsSourceUpperRe.MatchString(ddl) || !transactionsSourceNonEmptyRe.MatchString(ddl) {
		return false
	}
	return transactionsSourceSlugRe.MatchString(ddl) && transactionsSourceNotSlugRe.MatchString(ddl)
}

func splitSQLStatements(script string) []string {
	var out []string
	var b strings.Builder
	inQuote, inComment := false, false
	runes := []rune(script)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if inComment {
			b.WriteRune(ch)
			if ch == '\n' {
				inComment = false
			}
			continue
		}
		if inQuote {
			b.WriteRune(ch)
			if ch == '\'' {
				if i+1 < len(runes) && runes[i+1] == '\'' {
					b.WriteRune('\'')
					i++
					continue
				}
				inQuote = false
			}
			continue
		}
		if ch == '-' && i+1 < len(runes) && runes[i+1] == '-' {
			inComment = true
			b.WriteString("--")
			i++
			continue
		}
		if ch == '\'' {
			inQuote = true
			b.WriteRune(ch)
			continue
		}
		if ch == ';' {
			b.WriteRune(';')
			stmt := strings.TrimSpace(b.String())
			if stmt != "" && stmt != ";" {
				if strings.Trim(strings.TrimSpace(strings.TrimPrefix(stmt, "--")), ";") != "" || !strings.HasPrefix(stmt, "--") {
					out = append(out, stmt)
				}
			}
			b.Reset()
			continue
		}
		b.WriteRune(ch)
	}
	if tail := strings.TrimSpace(b.String()); tail != "" {
		out = append(out, tail)
	}
	return out
}

func isCommentOnly(stmt string) bool {
	for _, line := range strings.Split(stmt, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		return false
	}
	return true
}

func extractCreateTable(script, name string) string {
	re := regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:"` + regexp.QuoteMeta(name) + `"|` + regexp.QuoteMeta(name) + `)\s*\(`)
	loc := re.FindStringIndex(script)
	if loc == nil {
		return ""
	}
	pos := loc[1] - 1
	depth := 0
	inQuote, inComment := false, false
	start := loc[0]
	i := pos
	for i < len(script) {
		ch := script[i]
		if inComment {
			if ch == '\n' {
				inComment = false
			}
			i++
			continue
		}
		if inQuote {
			if ch == '\'' {
				if i+1 < len(script) && script[i+1] == '\'' {
					i += 2
					continue
				}
				inQuote = false
			}
			i++
			continue
		}
		if ch == '-' && i+1 < len(script) && script[i+1] == '-' {
			inComment = true
			i += 2
			continue
		}
		if ch == '\'' {
			inQuote = true
		} else if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 {
				i++
				break
			}
		}
		i++
	}
	if depth != 0 {
		return ""
	}
	tail := script[i:]
	m := regexp.MustCompile(`(?i)^\s*(?:STRICT\b)?`).FindString(tail)
	end := i + len(m)
	return strings.TrimSpace(script[start:end])
}

func targetEtlRunsCreateSQL(schemaText string) string {
	create := extractCreateTable(schemaText, "etl_runs")
	if create == "" || !EtlRunsHasCPICheck(create) {
		return ""
	}
	return create
}

func targetTransactionsCreateSQL(schemaText string) string {
	create := extractCreateTable(schemaText, "transactions")
	if create == "" || !TransactionsHasFlexibleSourceCheck(create) {
		return ""
	}
	return create
}

func idempotent(stmt string) string {
	if strings.Contains(strings.ToUpper(stmt), "IF NOT EXISTS") {
		return stmt
	}
	stmt = createTableRe.ReplaceAllString(stmt, "CREATE TABLE IF NOT EXISTS ")
	stmt = createUniqueIdxRe.ReplaceAllString(stmt, "CREATE UNIQUE INDEX IF NOT EXISTS ")
	stmt = createIndexRe.ReplaceAllString(stmt, "CREATE INDEX IF NOT EXISTS ")
	return stmt
}

func createdObjectName(stmt string) string {
	m := createObjectRe.FindStringSubmatch(stmt)
	if m == nil {
		return ""
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}
