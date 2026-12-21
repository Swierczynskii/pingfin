package imports

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"pingfin/internal/sqlutil"
)

func xtbProposedAccountName(accountNumber, taxWrapper string) string {
	if taxWrapper != "STANDARD" {
		return fmt.Sprintf("XTB %s %s", taxWrapper, accountNumber)
	}
	return fmt.Sprintf("XTB %s", accountNumber)
}

func xtbFindExistingAccount(ctx context.Context, exec sqlutil.Executor, accountNumber string) (int64, string, bool, error) {
	var id int64
	var name string
	err := exec.QueryRowContext(ctx, `
		SELECT id, name
		FROM accounts
		WHERE broker = 'XTB'
		  AND (
		      name = ?
		      OR name = ?
		      OR name = ?
		      OR instr(notes, ?) > 0
		  )
		ORDER BY id ASC
		LIMIT 1`,
		"XTB "+accountNumber,
		"XTB IKE "+accountNumber,
		"XTB IKZE "+accountNumber,
		"account_number="+accountNumber,
	).Scan(&id, &name)
	if err == sql.ErrNoRows {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, fmt.Errorf("find XTB account: %w", err)
	}
	return id, name, true, nil
}

func PreviewXTBImport(ctx context.Context, db *sql.DB, content []byte, filename string) (*XTBImportPreview, error) {
	parsed, err := ParseXTBXLSX(content, filename)
	if err != nil {
		return nil, err
	}
	existingID, existingName, found, err := xtbFindExistingAccount(ctx, db, parsed.AccountNumber)
	if err != nil {
		return nil, err
	}

	var accountID *int64
	var accountName string
	willCreateAccount := false
	existingExtIDs := map[string]bool{}
	existingHashes := map[string]bool{}
	if found {
		accountID = &existingID
		accountName = existingName
		existingExtIDs, existingHashes, err = loadTxDedupSets(ctx, db, existingID)
		if err != nil {
			return nil, err
		}
	} else {
		accountName = xtbProposedAccountName(parsed.AccountNumber, parsed.TaxWrapper)
		willCreateAccount = true
	}

	seenInFile := map[string]bool{}
	flaggedRows := make([]*XTBParsedRow, 0, len(parsed.Rows))
	newCount, duplicateCount, skippedCount := 0, 0, 0
	for _, row := range parsed.Rows {
		if row.IsSkipped {
			skippedCount++
			flaggedRows = append(flaggedRows, row)
			continue
		}
		isDup := existingExtIDs[row.ExternalID] ||
			(row.ImportHash != "" && existingHashes[row.ImportHash]) ||
			seenInFile[row.ExternalID]
		seenInFile[row.ExternalID] = true
		if isDup {
			duplicateCount++
		} else {
			newCount++
		}
		flagged := *row
		flagged.IsDuplicate = isDup
		flaggedRows = append(flaggedRows, &flagged)
	}

	return &XTBImportPreview{
		AccountNumber:     parsed.AccountNumber,
		AccountID:         accountID,
		AccountName:       accountName,
		WillCreateAccount: willCreateAccount,
		Currency:          parsed.Currency,
		TaxWrapper:        parsed.TaxWrapper,
		Filename:          parsed.Filename,
		DateFrom:          parsed.DateFrom,
		DateTo:            parsed.DateTo,
		Rows:              flaggedRows,
		TotalCount:        len(flaggedRows),
		NewCount:          newCount,
		DuplicateCount:    duplicateCount,
		SkippedCount:      skippedCount,
		Warnings:          parsed.Warnings,
	}, nil
}

func xtbResolveOrCreateAccount(ctx context.Context, exec sqlutil.Executor, accountNumber, currency, taxWrapper string) (int64, string, int, error) {
	if id, name, found, err := xtbFindExistingAccount(ctx, exec, accountNumber); err != nil {
		return 0, "", 0, err
	} else if found {
		return id, name, 0, nil
	}
	name := xtbProposedAccountName(accountNumber, taxWrapper)
	notes := fmt.Sprintf("Auto-created from XTB import (account_number=%s)", accountNumber)
	res, err := exec.ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES (?, 'XTB', 'BROKERAGE', ?, ?, ?)`,
		name, taxWrapper, currency, notes)
	if err != nil {
		return 0, "", 0, fmt.Errorf("create XTB account: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", 0, fmt.Errorf("create XTB account: %w", err)
	}
	return id, name, 1, nil
}

func xtbResolveOrCreateInstrument(ctx context.Context, exec sqlutil.Executor, row *XTBParsedRow, cache map[string]int64) (int64, bool, error) {
	cacheKey := row.ExchangeMIC + ":" + row.Ticker
	if id, ok := cache[cacheKey]; ok {
		return id, false, nil
	}
	var instID int64
	err := exec.QueryRowContext(ctx, `
		SELECT id
		FROM instruments
		WHERE exchange_mic = ? AND ticker = ?`,
		row.ExchangeMIC, row.Ticker).Scan(&instID)
	if err == nil {
		cache[cacheKey] = instID
		return instID, false, nil
	} else if err != sql.ErrNoRows {
		return 0, false, fmt.Errorf("find instrument: %w", err)
	}

	fallbackCandidates := []string{row.Ticker}
	if row.RawTicker != "" && row.RawTicker != row.Ticker {
		fallbackCandidates = append(fallbackCandidates, row.RawTicker)
	}
	for _, candidate := range fallbackCandidates {
		err := exec.QueryRowContext(ctx, `
			SELECT id
			FROM instruments
			WHERE ticker = ?
			ORDER BY id ASC
			LIMIT 1`, candidate).Scan(&instID)
		if err == nil {
			cache[cacheKey] = instID
			return instID, false, nil
		} else if err != sql.ErrNoRows {
			return 0, false, fmt.Errorf("find instrument by ticker: %w", err)
		}
	}

	instName := strings.TrimSpace(row.InstrumentName)
	if instName == "" {
		instName = row.Ticker
	}
	assetClass := xtbMapAssetClass(row.Category)
	instCurrency := strings.ToUpper(row.Currency)
	if row.InstrumentCurrency != nil {
		instCurrency = strings.ToUpper(*row.InstrumentCurrency)
	}
	res, err := exec.ExecContext(ctx, `
		INSERT INTO instruments (
			isin, exchange_mic, ticker, name, asset_class, currency, yfinance_symbol
		)
		VALUES (NULL, ?, ?, ?, ?, ?, ?)`,
		row.ExchangeMIC, row.Ticker, instName, assetClass, instCurrency, sqlutil.NullString(row.YfinanceSymbol))
	if err != nil {
		return 0, false, fmt.Errorf("create instrument: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, false, fmt.Errorf("create instrument: %w", err)
	}
	cache[cacheKey] = id
	return id, true, nil
}

func CommitXTBImport(ctx context.Context, db *sql.DB, content []byte, filename string) (*XTBImportResult, error) {
	preview, err := PreviewXTBImport(ctx, db, content, filename)
	if err != nil {
		return nil, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin XTB import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	accountID, accountName, createdAccounts, err := xtbResolveOrCreateAccount(ctx, tx, preview.AccountNumber, preview.Currency, preview.TaxWrapper)
	if err != nil {
		return nil, err
	}
	existingExtIDs, existingHashes, err := loadTxDedupSets(ctx, tx, accountID)
	if err != nil {
		return nil, err
	}

	instrumentCache := map[string]int64{}
	inserted, skippedDuplicates, skippedWarnings, createdInstruments := 0, 0, 0, 0

	for _, row := range preview.Rows {
		if row.IsSkipped || row.TxType == nil {
			skippedWarnings++
			continue
		}
		if row.IsDuplicate || existingExtIDs[row.ExternalID] ||
			(row.ImportHash != "" && existingHashes[row.ImportHash]) {
			skippedDuplicates++
			continue
		}

		var instrumentID sql.NullInt64
		if row.Ticker != "" && row.ExchangeMIC != "" {
			id, createdInst, err := xtbResolveOrCreateInstrument(ctx, tx, row, instrumentCache)
			if err != nil {
				return nil, err
			}
			if createdInst {
				createdInstruments++
			}
			instrumentID = sql.NullInt64{Int64: id, Valid: true}
		}

		if err := insertImportedTx(ctx, tx, importedTx{
			accountID:    accountID,
			instrumentID: instrumentID,
			txType:       *row.TxType,
			tradeDate:    row.TradeDate,
			quantity:     row.Quantity,
			unitPrice:    row.Price,
			grossAmount:  row.GrossAmount,
			fee:          row.Fee,
			tax:          row.Tax,
			netAmount:    row.NetAmount,
			currency:     row.Currency,
			source:       "XTB",
			externalID:   sql.NullString{String: row.ExternalID, Valid: true},
			importHash:   sql.NullString{String: row.ImportHash, Valid: true},
			notes:        row.Notes,
		}); err != nil {
			return nil, fmt.Errorf("insert XTB transaction: %w", err)
		}
		existingExtIDs[row.ExternalID] = true
		if row.ImportHash != "" {
			existingHashes[row.ImportHash] = true
		}
		inserted++
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit XTB import: %w", err)
	}

	return &XTBImportResult{
		AccountID:          &accountID,
		AccountName:        accountName,
		AccountNumber:      preview.AccountNumber,
		Currency:           preview.Currency,
		Inserted:           inserted,
		SkippedDuplicates:  skippedDuplicates,
		SkippedWarnings:    skippedWarnings,
		CreatedAccounts:    createdAccounts,
		CreatedInstruments: createdInstruments,
		Warnings:           preview.Warnings,
	}, nil
}
