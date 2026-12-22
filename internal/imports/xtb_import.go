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

type xtbImportOptions struct {
	AccountID  *int64
	TaxWrapper string
}

type xtbPreviewAccountState struct {
	accountID   *int64
	accountName string
	willCreate  bool
	taxWrapper  string
	existingExt map[string]bool
	existingHsh map[string]bool
	seenExt     map[string]bool
	seenHash    map[string]bool
}

func previewXTBWorkbooks(ctx context.Context, q sqlutil.Executor, workbooks []*XTBParsedWorkbook, opts xtbImportOptions) ([]*XTBImportPreview, error) {
	states := map[string]*xtbPreviewAccountState{}
	var overrideID *int64
	overrideName := ""
	if opts.AccountID != nil {
		id, err := ResolveAccountID(ctx, q, opts.AccountID, "", "")
		if err != nil {
			return nil, err
		}
		name, err := accountNameByID(ctx, q, *id)
		if err != nil {
			return nil, err
		}
		overrideID = id
		overrideName = name
	}
	previews := make([]*XTBImportPreview, 0, len(workbooks))
	for _, parsed := range workbooks {
		effectiveTax := firstNonEmpty(opts.TaxWrapper, parsed.TaxWrapper)
		key := "acct:" + parsed.AccountNumber
		if overrideID != nil {
			key = fmt.Sprintf("id:%d", *overrideID)
		}
		state, ok := states[key]
		if !ok {
			state = &xtbPreviewAccountState{
				existingExt: map[string]bool{}, existingHsh: map[string]bool{},
				seenExt: map[string]bool{}, seenHash: map[string]bool{},
			}
			if overrideID != nil {
				state.accountID = overrideID
				state.accountName = overrideName
				state.taxWrapper = effectiveTax
				state.willCreate = false
				extSet, hashSet, err := loadTxDedupSets(ctx, q, *overrideID)
				if err != nil {
					return nil, err
				}
				state.existingExt, state.existingHsh = extSet, hashSet
			} else if existingID, existingName, found, err := xtbFindExistingAccount(ctx, q, parsed.AccountNumber); err != nil {
				return nil, err
			} else if found {
				state.accountID = &existingID
				state.accountName = existingName
				state.taxWrapper = parsed.TaxWrapper
				state.willCreate = false
				extSet, hashSet, err := loadTxDedupSets(ctx, q, existingID)
				if err != nil {
					return nil, err
				}
				state.existingExt, state.existingHsh = extSet, hashSet
			} else {
				state.accountName = xtbProposedAccountName(parsed.AccountNumber, effectiveTax)
				state.taxWrapper = effectiveTax
				state.willCreate = true
			}
			states[key] = state
		}
		flaggedRows := make([]*XTBParsedRow, 0, len(parsed.Rows))
		newCount, duplicateCount, skippedCount := 0, 0, 0
		for _, row := range parsed.Rows {
			flagged := *row
			if row.IsSkipped {
				skippedCount++
				flagged.IsDuplicate = row.IsDuplicate
				flaggedRows = append(flaggedRows, &flagged)
				continue
			}
			isDup := false
			if row.ExternalID != "" && (state.existingExt[row.ExternalID] || state.seenExt[row.ExternalID]) {
				isDup = true
			}
			if row.ImportHash != "" && (state.existingHsh[row.ImportHash] || state.seenHash[row.ImportHash]) {
				isDup = true
			}
			if row.ExternalID != "" {
				state.seenExt[row.ExternalID] = true
			}
			if row.ImportHash != "" {
				state.seenHash[row.ImportHash] = true
			}
			if isDup {
				duplicateCount++
			} else {
				newCount++
			}
			flagged.IsDuplicate = isDup
			flaggedRows = append(flaggedRows, &flagged)
		}
		previews = append(previews, &XTBImportPreview{
			AccountNumber:     parsed.AccountNumber,
			AccountID:         state.accountID,
			AccountName:       state.accountName,
			WillCreateAccount: state.willCreate,
			Currency:          parsed.Currency,
			TaxWrapper:        state.taxWrapper,
			Filename:          parsed.Filename,
			DateFrom:          parsed.DateFrom,
			DateTo:            parsed.DateTo,
			Rows:              flaggedRows,
			TotalCount:        len(flaggedRows),
			NewCount:          newCount,
			DuplicateCount:    duplicateCount,
			SkippedCount:      skippedCount,
			Warnings:          parsed.Warnings,
		})
	}
	return previews, nil
}

func PreviewXTBImport(ctx context.Context, db *sql.DB, content []byte, filename string) (*XTBImportPreview, error) {
	parsed, err := ParseXTBXLSX(content, filename)
	if err != nil {
		return nil, err
	}
	previews, err := previewXTBWorkbooks(ctx, db, []*XTBParsedWorkbook{parsed}, xtbImportOptions{})
	if err != nil {
		return nil, err
	}
	return previews[0], nil
}

func xtbResolveOrCreateAccount(ctx context.Context, exec sqlutil.Executor, accountNumber, currency, taxWrapper string) (int64, string, int, error) {
	if id, name, found, err := xtbFindExistingAccount(ctx, exec, accountNumber); err != nil {
		return 0, "", 0, err
	} else if found {
		return id, name, 0, nil
	}
	name := xtbProposedAccountName(accountNumber, taxWrapper)
	notes := fmt.Sprintf("Auto-created from XTB import (account_number=%s)", accountNumber)
	ccy, ok := normalizeCurrency(currency)
	if !ok {
		return 0, "", 0, fmt.Errorf("invalid account currency %q", currency)
	}
	res, err := exec.ExecContext(ctx, `
		INSERT INTO accounts (name, broker, account_type, tax_wrapper, currency, notes)
		VALUES (?, 'XTB', 'BROKERAGE', ?, ?, ?)`,
		name, taxWrapper, ccy, notes)
	if err != nil {
		return 0, "", 0, fmt.Errorf("create XTB account: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", 0, fmt.Errorf("create XTB account: %w", err)
	}
	return id, name, 1, nil
}

func xtbFindExistingInstrumentID(ctx context.Context, exec sqlutil.Executor, row *XTBParsedRow) (int64, bool, error) {
	if row == nil || row.Ticker == "" || row.ExchangeMIC == "" {
		return 0, false, nil
	}
	var instID int64
	err := exec.QueryRowContext(ctx, `
		SELECT id FROM instruments
		WHERE exchange_mic = ? AND ticker = ?`, row.ExchangeMIC, row.Ticker).Scan(&instID)
	if err == nil {
		return instID, true, nil
	}
	if err != sql.ErrNoRows {
		return 0, false, fmt.Errorf("find instrument: %w", err)
	}
	if row.ExchangeMIC != "XXXX" {
		return 0, false, nil
	}
	fallbackCandidates := []string{row.Ticker}
	if row.RawTicker != "" && row.RawTicker != row.Ticker {
		fallbackCandidates = append(fallbackCandidates, row.RawTicker)
	}
	for _, candidate := range fallbackCandidates {
		err := exec.QueryRowContext(ctx, `
			SELECT id FROM instruments
			WHERE ticker = ?
			ORDER BY id ASC
			LIMIT 1`, candidate).Scan(&instID)
		if err == nil {
			return instID, true, nil
		}
		if err != sql.ErrNoRows {
			return 0, false, fmt.Errorf("find instrument by ticker: %w", err)
		}
	}
	return 0, false, nil
}

func xtbResolveOrCreateInstrument(ctx context.Context, exec sqlutil.Executor, row *XTBParsedRow, cache map[string]int64) (int64, bool, error) {
	cacheKey := row.ExchangeMIC + ":" + row.Ticker
	if id, ok := cache[cacheKey]; ok {
		return id, false, nil
	}
	if instID, found, err := xtbFindExistingInstrumentID(ctx, exec, row); err != nil {
		return 0, false, err
	} else if found {
		cache[cacheKey] = instID
		return instID, false, nil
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
	if ccy, ok := normalizeCurrency(instCurrency); ok {
		instCurrency = ccy
	} else {
		return 0, false, fmt.Errorf("invalid instrument currency %q", instCurrency)
	}
	yf, stooq := InferMarketSymbols(row.Ticker, row.ExchangeMIC)
	if row.YfinanceSymbol != nil {
		yf = row.YfinanceSymbol
	}
	res, err := exec.ExecContext(ctx, `
		INSERT INTO instruments (
			isin, exchange_mic, ticker, name, asset_class, currency, yfinance_symbol, stooq_symbol
		)
		VALUES (NULL, ?, ?, ?, ?, ?, ?, ?)`,
		row.ExchangeMIC, row.Ticker, instName, assetClass, instCurrency,
		sqlutil.NullString(yf), sqlutil.NullString(stooq))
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

type xtbCommittedAccount struct {
	id       int64
	name     string
	number   string
	currency string
}

type xtbBatchCommitOutcome struct {
	inserted                 int
	skippedDuplicates        int
	skippedWarnings          int
	createdAccounts          int
	createdInstruments       int
	createdAccountNames      []string
	createdInstrumentIDs     []int64
	createdInstrumentTickers []string
	warnings                 []string
	accounts                 []xtbCommittedAccount
}

type xtbCommitAccountState struct {
	id     int64
	name   string
	extIDs map[string]bool
	hashes map[string]bool
}

func commitXTBWorkbooksTx(ctx context.Context, tx *sql.Tx, workbooks []*XTBParsedWorkbook, opts xtbImportOptions) (*xtbBatchCommitOutcome, error) {
	outcome := &xtbBatchCommitOutcome{
		createdAccountNames:      []string{},
		createdInstrumentIDs:     []int64{},
		createdInstrumentTickers: []string{},
		warnings:                 []string{},
		accounts:                 make([]xtbCommittedAccount, 0, len(workbooks)),
	}
	states := map[string]*xtbCommitAccountState{}
	var overrideID *int64
	overrideName := ""
	if opts.AccountID != nil {
		id, err := ResolveAccountID(ctx, tx, opts.AccountID, "", "")
		if err != nil {
			return nil, err
		}
		name, err := accountNameByID(ctx, tx, *id)
		if err != nil {
			return nil, err
		}
		overrideID = id
		overrideName = name
		extSet, hashSet, err := loadTxDedupSets(ctx, tx, *id)
		if err != nil {
			return nil, err
		}
		states[fmt.Sprintf("id:%d", *id)] = &xtbCommitAccountState{id: *id, name: name, extIDs: extSet, hashes: hashSet}
	}
	instrumentCache := map[string]int64{}
	for _, wb := range workbooks {
		effectiveTax := firstNonEmpty(opts.TaxWrapper, wb.TaxWrapper)
		key := "acct:" + wb.AccountNumber
		if overrideID != nil {
			key = fmt.Sprintf("id:%d", *overrideID)
		}
		state, ok := states[key]
		if !ok {
			accountID, accountName, createdAccounts, err := xtbResolveOrCreateAccount(ctx, tx, wb.AccountNumber, wb.Currency, effectiveTax)
			if err != nil {
				return nil, err
			}
			extSet, hashSet, err := loadTxDedupSets(ctx, tx, accountID)
			if err != nil {
				return nil, err
			}
			state = &xtbCommitAccountState{id: accountID, name: accountName, extIDs: extSet, hashes: hashSet}
			states[key] = state
			if createdAccounts > 0 {
				outcome.createdAccounts++
				outcome.createdAccountNames = append(outcome.createdAccountNames, accountName)
			}
		}
		acct := xtbCommittedAccount{id: state.id, name: state.name, number: wb.AccountNumber, currency: wb.Currency}
		if overrideID != nil {
			acct.name = overrideName
		}
		for _, row := range wb.Rows {
			if row.IsSkipped || row.TxType == nil {
				outcome.skippedWarnings++
				continue
			}
			if (row.ExternalID != "" && state.extIDs[row.ExternalID]) ||
				(row.ImportHash != "" && state.hashes[row.ImportHash]) {
				outcome.skippedDuplicates++
				continue
			}
			var instrumentID sql.NullInt64
			if row.Ticker != "" && row.ExchangeMIC != "" {
				id, createdInst, err := xtbResolveOrCreateInstrument(ctx, tx, row, instrumentCache)
				if err != nil {
					return nil, err
				}
				if createdInst {
					outcome.createdInstruments++
					outcome.createdInstrumentIDs = append(outcome.createdInstrumentIDs, id)
					outcome.createdInstrumentTickers = append(outcome.createdInstrumentTickers, row.Ticker)
				}
				instrumentID = sql.NullInt64{Int64: id, Valid: true}
			}
			if err := insertImportedTx(ctx, tx, importedTx{
				accountID:    state.id,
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
			if row.ExternalID != "" {
				state.extIDs[row.ExternalID] = true
			}
			if row.ImportHash != "" {
				state.hashes[row.ImportHash] = true
			}
			outcome.inserted++
		}
		outcome.warnings = append(outcome.warnings, wb.Warnings...)
		outcome.accounts = append(outcome.accounts, acct)
	}
	return outcome, nil
}

func CommitXTBImport(ctx context.Context, db *sql.DB, content []byte, filename string) (*XTBImportResult, error) {
	parsed, err := ParseXTBXLSX(content, filename)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin XTB import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	outcome, err := commitXTBWorkbooksTx(ctx, tx, []*XTBParsedWorkbook{parsed}, xtbImportOptions{})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit XTB import: %w", err)
	}
	acct := outcome.accounts[0]
	accountID := acct.id
	return &XTBImportResult{
		AccountID:          &accountID,
		AccountName:        acct.name,
		AccountNumber:      acct.number,
		Currency:           acct.currency,
		Inserted:           outcome.inserted,
		SkippedDuplicates:  outcome.skippedDuplicates,
		SkippedWarnings:    outcome.skippedWarnings,
		CreatedAccounts:    outcome.createdAccounts,
		CreatedInstruments: outcome.createdInstruments,
		Warnings:           outcome.warnings,
	}, nil
}
