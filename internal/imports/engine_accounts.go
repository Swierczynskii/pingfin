package imports

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"pingfin/internal/sqlutil"
)

func lookupAccountByName(ctx context.Context, q sqlutil.Executor, name, broker string, requireBroker bool) (*int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	if requireBroker && strings.TrimSpace(broker) == "" {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, "SELECT id, name, broker FROM accounts ORDER BY id ASC")
	if err != nil {
		return nil, fmt.Errorf("lookup account by name: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var candidateName, candidateBroker string
		if err := rows.Scan(&id, &candidateName, &candidateBroker); err != nil {
			return nil, fmt.Errorf("lookup account by name: %w", err)
		}
		if !strings.EqualFold(strings.TrimSpace(candidateName), name) {
			continue
		}
		if requireBroker && !strings.EqualFold(strings.TrimSpace(candidateBroker), strings.TrimSpace(broker)) {
			continue
		}
		return &id, nil
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lookup account by name: %w", err)
	}
	return nil, nil
}

func isMarkerWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func notesContainMarker(notes, marker string) bool {
	lowerNotes := strings.ToLower(notes)
	lowerMarker := strings.ToLower(strings.TrimSpace(marker))
	if lowerMarker == "" || len(lowerMarker) > len(lowerNotes) {
		return false
	}
	start := 0
	for start <= len(lowerNotes)-len(lowerMarker) {
		idx := strings.Index(lowerNotes[start:], lowerMarker)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(lowerMarker)
		beforeOK := pos == 0 || !isMarkerWordByte(lowerNotes[pos-1])
		afterOK := end >= len(lowerNotes) || !isMarkerWordByte(lowerNotes[end])
		if beforeOK && afterOK {
			return true
		}
		start = pos + 1
	}
	return false
}

func lookupAccountByMarker(ctx context.Context, q sqlutil.Executor, marker, broker string, requireBroker bool) (*int64, error) {
	marker = strings.TrimSpace(marker)
	if marker == "" {
		return nil, nil
	}
	if requireBroker && strings.TrimSpace(broker) == "" {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, "SELECT id, notes, broker FROM accounts WHERE notes IS NOT NULL ORDER BY id ASC")
	if err != nil {
		return nil, fmt.Errorf("lookup account by marker: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var notes sql.NullString
		var candidateBroker string
		if err := rows.Scan(&id, &notes, &candidateBroker); err != nil {
			return nil, fmt.Errorf("lookup account by marker: %w", err)
		}
		if requireBroker && !strings.EqualFold(strings.TrimSpace(candidateBroker), strings.TrimSpace(broker)) {
			continue
		}
		if notes.Valid && notesContainMarker(notes.String, marker) {
			return &id, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lookup account by marker: %w", err)
	}
	return nil, nil
}

func resolveAccountHints(ctx context.Context, q sqlutil.Executor, accountID *int64, name, broker string, aliases []string, marker string) (*int64, error) {
	if accountID != nil {
		var id int64
		err := q.QueryRowContext(ctx, "SELECT id FROM accounts WHERE id = ?", *accountID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("account %d not found", *accountID)
		}
		if err != nil {
			return nil, fmt.Errorf("lookup account by id: %w", err)
		}
		return &id, nil
	}
	broker = strings.TrimSpace(broker)
	names := make([]string, 0, len(aliases)+1)
	for _, alias := range aliases {
		if trimmed := strings.TrimSpace(alias); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		names = append(names, trimmed)
	}
	marker = strings.TrimSpace(marker)
	if broker != "" {
		if marker != "" {
			found, err := lookupAccountByMarker(ctx, q, marker, broker, true)
			if err != nil {
				return nil, err
			}
			if found != nil {
				return found, nil
			}
		}
		for _, candidate := range names {
			found, err := lookupAccountByName(ctx, q, candidate, broker, true)
			if err != nil {
				return nil, err
			}
			if found != nil {
				return found, nil
			}
		}
		if marker != "" {
			found, err := lookupAccountByMarker(ctx, q, marker, broker, false)
			if err != nil {
				return nil, err
			}
			if found != nil {
				return nil, fmt.Errorf("account marker matches an account for a different broker")
			}
		}
		for _, candidate := range names {
			found, err := lookupAccountByName(ctx, q, candidate, broker, false)
			if err != nil {
				return nil, err
			}
			if found != nil {
				return nil, fmt.Errorf("account %q matches an account for a different broker", candidate)
			}
		}
		return nil, nil
	}
	if marker != "" {
		found, err := lookupAccountByMarker(ctx, q, marker, broker, false)
		if err != nil {
			return nil, err
		}
		if found != nil {
			return found, nil
		}
	}
	for _, candidate := range names {
		found, err := lookupAccountByName(ctx, q, candidate, broker, false)
		if err != nil {
			return nil, err
		}
		if found != nil {
			return found, nil
		}
	}
	return nil, nil
}

func ResolveAccountID(ctx context.Context, q sqlutil.Executor, accountID *int64, name, broker string) (*int64, error) {
	return resolveAccountHints(ctx, q, accountID, name, broker, nil, "")
}

func resolveAccountIDForRow(ctx context.Context, q sqlutil.Executor, accountID *int64, row *CanonicalRow) (*int64, error) {
	if row == nil {
		return nil, nil
	}
	return resolveAccountHints(ctx, q, accountID, row.AccountName, row.BrokerName, row.AccountAliases, row.AccountMarker)
}

func GetOrCreateAccountForRow(ctx context.Context, q sqlutil.Executor, accountID *int64, row *CanonicalRow, taxWrapper, currency string) (int64, string, bool, error) {
	if row == nil {
		return 0, "", false, fmt.Errorf("missing account row")
	}
	name := strings.TrimSpace(row.AccountName)
	broker := strings.TrimSpace(row.BrokerName)
	if name == "" {
		name = firstNonEmpty(broker, "Imported Account")
	}
	if broker == "" {
		broker = "Imported"
	}
	existing, err := resolveAccountIDForRow(ctx, q, accountID, row)
	if err != nil {
		return 0, "", false, err
	}
	if existing != nil {
		return *existing, "", false, nil
	}
	taxWrapper = strings.ToUpper(strings.TrimSpace(taxWrapper))
	if taxWrapper == "" {
		taxWrapper = "STANDARD"
	}
	ccy, ok := normalizeCurrency(currency)
	if !ok {
		return 0, "", false, fmt.Errorf("invalid account currency %q", currency)
	}
	notes := strings.TrimSpace(row.AccountNotes)
	res, err := q.ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES (?, ?, 'BROKERAGE', ?, ?, ?)`, name, broker, taxWrapper, ccy, notes)
	if err != nil {
		return 0, "", false, fmt.Errorf("create account %q: %w", name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", false, fmt.Errorf("create account id: %w", err)
	}
	return id, name, true, nil
}

func GetOrCreateAccount(ctx context.Context, q sqlutil.Executor, accountID *int64, name, broker, taxWrapper, currency string) (int64, string, bool, error) {
	return GetOrCreateAccountForRow(ctx, q, accountID, &CanonicalRow{AccountName: name, BrokerName: broker}, taxWrapper, currency)
}
