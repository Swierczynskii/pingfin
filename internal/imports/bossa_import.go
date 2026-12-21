package imports

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

func PreviewBossaImport(ctx context.Context, db *sql.DB, content []byte) (*BossaImportPreview, error) {
	rows, err := ParseBossaCSV(content)
	if err != nil {
		return nil, err
	}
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

	for _, row := range rows {
		if _, ok := accountIDs[row.AccountRaw]; !ok {
			accID, err := bossaFindExistingAccountID(ctx, db, row.AccountRaw)
			if err != nil {
				return nil, err
			}
			accountIDs[row.AccountRaw] = accID
			if accID != nil {
				extSet, hashSet, err := loadTxDedupSets(ctx, db, *accID)
				if err != nil {
					return nil, err
				}
				dedupByAccount[*accID] = [2]map[string]bool{extSet, hashSet}
			} else if !seenNewAccounts[row.AccountRaw] {
				seenNewAccounts[row.AccountRaw] = true
				accountsToCreate = append(accountsToCreate, fmt.Sprintf("%s (%s)", bossaCanonicalAccountName(row.AccountRaw), row.TaxWrapper))
			}
		}
		accID := accountIDs[row.AccountRaw]
		isDup := false
		if row.ExternalID != nil {
			fileKey := row.AccountRaw + "\x00" + *row.ExternalID
			if seenInFileExt[fileKey] || (accID != nil && dedupByAccount[*accID][0][*row.ExternalID]) {
				isDup = true
			}
			seenInFileExt[fileKey] = true
		} else if row.ImportHash != nil {
			fileKey := row.AccountRaw + "\x00" + *row.ImportHash
			if seenInFileHash[fileKey] || (accID != nil && dedupByAccount[*accID][1][*row.ImportHash]) {
				isDup = true
			}
			seenInFileHash[fileKey] = true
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
					existing, err := bossaFindExistingInstrumentID(ctx, db, isin, ticker, name, row.Currency)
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

func CommitBossaImport(ctx context.Context, db *sql.DB, content []byte) (*BossaImportResult, error) {
	preview, err := PreviewBossaImport(ctx, db, content)
	if err != nil {
		return nil, err
	}
	hints := bossaBuildSymbolHints(preview.Rows)
	inserted := 0
	skippedDuplicates := 0
	var createdAccountNames []string
	var createdInstrumentTickers []string
	accountCache := map[string]int64{}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, row := range preview.Rows {
		if row.TxType == nil {
			continue
		}
		if row.IsDuplicate {
			skippedDuplicates++
			continue
		}
		var accountID int64
		if cached, ok := accountCache[row.AccountRaw]; ok {
			accountID = cached
		} else {
			id, createdName, err := bossaGetOrCreateAccount(ctx, tx, row.AccountRaw, row.TaxWrapper)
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
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if createdAccountNames == nil {
		createdAccountNames = []string{}
	}
	if createdInstrumentTickers == nil {
		createdInstrumentTickers = []string{}
	}
	return &BossaImportResult{
		Inserted: inserted, SkippedDuplicates: skippedDuplicates, Warnings: preview.Warnings,
		CreatedAccounts: len(createdAccountNames), CreatedInstruments: len(createdInstrumentTickers),
		CreatedAccountNames: createdAccountNames, CreatedInstrumentTickers: createdInstrumentTickers,
	}, nil
}
