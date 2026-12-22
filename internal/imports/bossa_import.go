package imports

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

type bossaImportOptions struct {
	AccountID  *int64
	TaxWrapper string
}

func previewBossaImportRows(ctx context.Context, q sqlutil.Executor, rows []*BossaParsedRow, opts bossaImportOptions) (*BossaImportPreview, error) {
	hints := bossaBuildSymbolHints(rows)
	accountIDs := map[string]*int64{}
	dedupByAccount := map[int64][2]map[string]bool{}
	var accountsToCreate []string
	seenNewAccounts := map[string]bool{}
	var instrumentsToCreate []string
	seenNewInstrumentKeys := map[string]bool{}
	seenInFileExt := map[string]bool{}
	seenInFileHash := map[string]bool{}
	var warningMessages []string
	newCount, dupCount, warningCount := 0, 0, 0

	var overrideID *int64
	if opts.AccountID != nil {
		id, err := ResolveAccountID(ctx, q, opts.AccountID, "", "")
		if err != nil {
			return nil, err
		}
		overrideID = id
		extSet, hashSet, err := loadTxDedupSets(ctx, q, *id)
		if err != nil {
			return nil, err
		}
		dedupByAccount[*id] = [2]map[string]bool{extSet, hashSet}
	}

	for _, row := range rows {
		var accID *int64
		accountDedupKey := row.AccountRaw
		if overrideID != nil {
			accID = overrideID
			accountDedupKey = "id:" + fmt.Sprintf("%d", *overrideID)
		} else {
			if _, ok := accountIDs[row.AccountRaw]; !ok {
				existing, err := bossaFindExistingAccountID(ctx, q, row.AccountRaw)
				if err != nil {
					return nil, err
				}
				accountIDs[row.AccountRaw] = existing
				if existing != nil {
					if _, loaded := dedupByAccount[*existing]; !loaded {
						extSet, hashSet, err := loadTxDedupSets(ctx, q, *existing)
						if err != nil {
							return nil, err
						}
						dedupByAccount[*existing] = [2]map[string]bool{extSet, hashSet}
					}
				} else if !seenNewAccounts[row.AccountRaw] {
					seenNewAccounts[row.AccountRaw] = true
					taxWrapper := firstNonEmpty(opts.TaxWrapper, row.TaxWrapper)
					accountsToCreate = append(accountsToCreate, fmt.Sprintf("%s (%s)", bossaCanonicalAccountName(row.AccountRaw), taxWrapper))
				}
			}
			accID = accountIDs[row.AccountRaw]
		}
		isDup := false
		seenExtKey, seenHashKey := "", ""
		if row.ExternalID != nil {
			fileKey := accountDedupKey + "\x00" + *row.ExternalID
			if seenInFileExt[fileKey] || (accID != nil && dedupByAccount[*accID][0][*row.ExternalID]) {
				isDup = true
			}
			seenExtKey = fileKey
		} else if row.ImportHash != nil {
			fileKey := accountDedupKey + "\x00" + *row.ImportHash
			if seenInFileHash[fileKey] || (accID != nil && dedupByAccount[*accID][1][*row.ImportHash]) {
				isDup = true
			}
			seenHashKey = fileKey
		}
		row.IsDuplicate = isDup

		if row.TxType == nil {
			row.Status = BossaRowStatusWarning
			warningCount++
			if row.Warning != nil {
				warningMessages = append(warningMessages, fmt.Sprintf("Line %d: %s", row.RowNumber, *row.Warning))
			}
			continue
		}
		if seenExtKey != "" {
			seenInFileExt[seenExtKey] = true
		}
		if seenHashKey != "" {
			seenInFileHash[seenHashKey] = true
		}
		if isDup {
			row.Status = BossaRowStatusDuplicate
			dupCount++
		} else {
			if row.Warning != nil {
				warningMessages = append(warningMessages, fmt.Sprintf("Line %d: %s", row.RowNumber, *row.Warning))
				warningCount++
			}
			row.Status = BossaRowStatusNew
			newCount++
			if bossaIsInstrumentTx(row.TxType) {
				isin := row.ISIN
				ticker := row.Ticker
				name := row.InstrumentName
				if isin == nil && ticker != nil {
					if hint, ok := hints[strings.ToUpper(*ticker)]; ok {
						isin = &hint.isin
						ticker = &hint.ticker
						name = &hint.name
					}
				}
				instKey := strings.ToUpper(firstNonEmpty(bossaStrVal(isin), bossaStrVal(ticker), bossaStrVal(name)))
				if instKey != "" && !seenNewInstrumentKeys[instKey] {
					existing, err := bossaFindExistingInstrumentID(ctx, q, isin, ticker, name, row.Currency)
					if err != nil {
						return nil, err
					}
					seenNewInstrumentKeys[instKey] = true
					if existing == nil {
						label := firstNonEmpty(bossaStrVal(ticker), bossaStrVal(name))
						if isin != nil && *isin != "" {
							label += " (" + *isin + ")"
						}
						instrumentsToCreate = append(instrumentsToCreate, label)
					}
				}
			}
		}
	}
	if warningMessages == nil {
		warningMessages = []string{}
	}
	if accountsToCreate == nil {
		accountsToCreate = []string{}
	}
	if instrumentsToCreate == nil {
		instrumentsToCreate = []string{}
	}
	return &BossaImportPreview{
		Rows: rows, Total: len(rows), New: newCount, Duplicates: dupCount, Warnings: warningCount,
		WarningMessages: warningMessages, AccountsToCreate: accountsToCreate, InstrumentsToCreate: instrumentsToCreate,
	}, nil
}

func PreviewBossaImport(ctx context.Context, db *sql.DB, content []byte) (*BossaImportPreview, error) {
	rows, err := ParseBossaCSV(content)
	if err != nil {
		return nil, err
	}
	return previewBossaImportRows(ctx, db, rows, bossaImportOptions{})
}

type bossaCommitOutcome struct {
	result               *BossaImportResult
	skippedWarnings      int
	skippedWarningMsgs   []string
	createdInstrumentIDs []int64
}

func commitBossaImportRows(ctx context.Context, tx *sql.Tx, rows []*BossaParsedRow, opts bossaImportOptions) (*bossaCommitOutcome, error) {
	preview, err := previewBossaImportRows(ctx, tx, rows, opts)
	if err != nil {
		return nil, err
	}
	hints := bossaBuildSymbolHints(preview.Rows)
	inserted := 0
	skippedDuplicates := 0
	skippedWarnings := 0
	var skippedWarningMsgs []string
	var createdAccountNames []string
	var createdInstrumentTickers []string
	var createdInstrumentIDs []int64
	accountCache := map[string]int64{}
	var overrideAccountID *int64
	if opts.AccountID != nil {
		id, err := ResolveAccountID(ctx, tx, opts.AccountID, "", "")
		if err != nil {
			return nil, err
		}
		overrideAccountID = id
	}

	for _, row := range preview.Rows {
		if row.TxType == nil {
			skippedWarnings++
			if row.Warning != nil {
				skippedWarningMsgs = append(skippedWarningMsgs, fmt.Sprintf("Line %d: %s", row.RowNumber, *row.Warning))
			}
			continue
		}
		if row.IsDuplicate {
			skippedDuplicates++
			continue
		}
		var accountID int64
		if overrideAccountID != nil {
			accountID = *overrideAccountID
		} else if cached, ok := accountCache[row.AccountRaw]; ok {
			accountID = cached
		} else {
			taxWrapper := firstNonEmpty(opts.TaxWrapper, row.TaxWrapper)
			id, createdName, err := bossaGetOrCreateAccount(ctx, tx, row.AccountRaw, taxWrapper)
			if err != nil {
				return nil, err
			}
			accountID = id
			accountCache[row.AccountRaw] = id
			if createdName != nil {
				createdAccountNames = append(createdAccountNames, *createdName)
			}
		}
		instrumentID, createdTicker, err := bossaGetOrCreateInstrument(ctx, tx, row, hints)
		if err != nil {
			return nil, err
		}
		if createdTicker != nil {
			createdInstrumentTickers = append(createdInstrumentTickers, *createdTicker)
			if instrumentID != nil {
				createdInstrumentIDs = append(createdInstrumentIDs, *instrumentID)
			}
		}
		if err := insertImportedTx(ctx, tx, importedTx{
			accountID:    accountID,
			instrumentID: sqlutil.NullInt64(instrumentID),
			txType:       *row.TxType,
			tradeDate:    row.TradeDate,
			quantity:     row.Quantity,
			unitPrice:    row.UnitPrice,
			grossAmount:  row.GrossAmount,
			fee:          row.Fee,
			tax:          row.Tax,
			netAmount:    row.NetAmount,
			currency:     row.Currency,
			fxRate:       nullDecimal(row.FxRate, money.ScaleE6),
			source:       "BOSSA",
			externalID:   sqlutil.NullString(row.ExternalID),
			importHash:   sqlutil.NullString(row.ImportHash),
			notes:        bossaFormatRowNotes(row),
		}); err != nil {
			return nil, err
		}
		inserted++
	}
	if createdAccountNames == nil {
		createdAccountNames = []string{}
	}
	if createdInstrumentTickers == nil {
		createdInstrumentTickers = []string{}
	}
	if createdInstrumentIDs == nil {
		createdInstrumentIDs = []int64{}
	}
	if skippedWarningMsgs == nil {
		skippedWarningMsgs = []string{}
	}
	return &bossaCommitOutcome{
		result: &BossaImportResult{
			Inserted: inserted, SkippedDuplicates: skippedDuplicates, Warnings: preview.Warnings,
			CreatedAccounts: len(createdAccountNames), CreatedInstruments: len(createdInstrumentTickers),
			CreatedAccountNames: createdAccountNames, CreatedInstrumentTickers: createdInstrumentTickers,
		},
		skippedWarnings:      skippedWarnings,
		skippedWarningMsgs:   skippedWarningMsgs,
		createdInstrumentIDs: createdInstrumentIDs,
	}, nil
}

func CommitBossaImport(ctx context.Context, db *sql.DB, content []byte) (*BossaImportResult, error) {
	rows, err := ParseBossaCSV(content)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	outcome, err := commitBossaImportRows(ctx, tx, rows, bossaImportOptions{})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return outcome.result, nil
}
