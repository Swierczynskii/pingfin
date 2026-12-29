package imports

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
)

func canonicalPayload(row *CanonicalRow) string {
	parts := []string{
		strings.ToUpper(strings.TrimSpace(row.SourceSlug)),
		strings.TrimSpace(row.TradeDate),
		strings.ToUpper(strings.TrimSpace(row.TxType)),
		strings.ToUpper(strings.TrimSpace(row.Ticker)),
		strings.ToUpper(strings.TrimSpace(row.ISIN)),
		strings.ToUpper(strings.TrimSpace(row.Currency)),
		row.Quantity.StringFixed(8),
		row.UnitPrice.StringFixed(6),
		row.GrossAmount.StringFixed(2),
		row.Fee.StringFixed(2),
		row.Tax.StringFixed(2),
		row.NetAmount.StringFixed(2),
		strings.ToUpper(strings.TrimSpace(row.ExchangeMIC)),
		canonicalFxRate(row.FxRate),
		strings.TrimSpace(row.Notes),
	}
	if extID := strings.TrimSpace(row.ExternalID); extID != "" {
		parts = append(parts, extID)
	}
	return strings.Join(parts, "|")
}

func canonicalFxRate(rate *decimal.Decimal) string {
	if rate == nil {
		return ""
	}
	return rate.StringFixed(6)
}

func ComputeCanonicalHash(row *CanonicalRow, occurrence int) string {
	return sha256Hex(fmt.Sprintf("%s|%d", canonicalPayload(row), occurrence))
}

type canonicalDedupState struct {
	extIDs map[string]bool
	hashes map[string]bool
}

type instrumentLabelEntry struct {
	label string
	mic   string
}

func canonicalAccountKey(row *CanonicalRow, opts PreviewOptions) string {
	if opts.AccountID != nil {
		return fmt.Sprintf("id:%d", *opts.AccountID)
	}
	broker := strings.ToLower(strings.TrimSpace(row.BrokerName))
	if marker := strings.ToLower(strings.TrimSpace(row.AccountMarker)); marker != "" {
		return "marker:" + broker + ":" + marker
	}
	return "name:" + broker + ":" + strings.ToLower(strings.TrimSpace(row.AccountName))
}

func sortedUnique(values map[string]bool) []string {
	out := make([]string, 0, len(values))
	for v := range values {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func unresolvedAccountIdentityKey(row *CanonicalRow, pending map[string]string) string {
	broker := strings.TrimSpace(row.BrokerName)
	name := strings.TrimSpace(row.AccountName)
	if name == "" {
		name = firstNonEmpty(broker, "Imported Account")
	}
	if broker == "" {
		broker = "Imported"
	}
	lowerBroker := strings.ToLower(broker)
	keys := []string{"name:" + lowerBroker + ":" + strings.ToLower(name)}
	for _, alias := range row.AccountAliases {
		if trimmed := strings.TrimSpace(alias); trimmed != "" {
			keys = append(keys, "name:"+lowerBroker+":"+strings.ToLower(trimmed))
		}
	}
	if marker := strings.TrimSpace(row.AccountMarker); marker != "" {
		keys = append(keys, "marker:"+lowerBroker+":"+strings.ToLower(marker))
	}
	candidate := ""
	for _, key := range keys {
		existing, ok := pending[key]
		if !ok || existing == "" {
			continue
		}
		if candidate == "" {
			candidate = existing
			continue
		}
		if candidate != existing {
			for k, v := range pending {
				if v == existing {
					pending[k] = candidate
				}
			}
		}
	}
	if candidate == "" {
		candidate = keys[0]
	}
	for _, key := range keys {
		pending[key] = candidate
	}
	return candidate
}

func PreviewCanonicalRows(ctx context.Context, q sqlutil.Executor, profileID, profileName, sourceSlug string, rows []*CanonicalRow, opts PreviewOptions) (*UnifiedPreview, error) {
	if sourceSlug == "" {
		sourceSlug = "GENERIC_CSV"
	}
	sigCounts := map[string]int{}
	for _, row := range rows {
		if row == nil {
			continue
		}
		if strings.TrimSpace(row.SourceSlug) == "" {
			row.SourceSlug = sourceSlug
		}
		if row.Status == RowStatusSkipped || strings.TrimSpace(row.Warning) != "" {
			continue
		}
		if strings.TrimSpace(row.ExternalID) == "" || strings.TrimSpace(row.ImportHash) == "" {
			sig := fmt.Sprintf("%d\x00%s\x00%s\x00%s", row.FileOrdinal, strings.TrimSpace(row.SourceFile), canonicalAccountKey(row, opts), canonicalPayload(row))
			occ := sigCounts[sig]
			sigCounts[sig] = occ + 1
			if strings.TrimSpace(row.ExternalID) == "" {
				row.OccurrenceIndex = occ
			}
			if strings.TrimSpace(row.ImportHash) == "" {
				row.ImportHash = ComputeCanonicalHash(row, occ)
			}
		}
	}

	resolvedAccounts := map[string]*int64{}
	dedupStates := map[string]*canonicalDedupState{}
	pendingAccountKeys := map[string]string{}
	accountNames := map[string]bool{}
	instrumentLabels := map[string]instrumentLabelEntry{}
	preview := &UnifiedPreview{
		ProfileID:       profileID,
		ProfileName:     profileName,
		SourceSlug:      sourceSlug,
		Rows:            rows,
		Total:           0,
		WarningMessages: []string{},
	}

	for _, row := range rows {
		if row == nil {
			continue
		}
		preview.Total++
		if row.Status != RowStatusSkipped && strings.TrimSpace(row.Warning) == "" {
			if isin := strings.TrimSpace(row.ISIN); isin != "" && len(isin) != 12 {
				row.Warning = fmt.Sprintf("invalid ISIN %q", isin)
			}
		}
		accountKey := canonicalAccountKey(row, opts)
		accID, ok := resolvedAccounts[accountKey]
		if !ok {
			id, err := resolveAccountIDForRow(ctx, q, opts.AccountID, row)
			if err != nil {
				return nil, err
			}
			accID = id
			resolvedAccounts[accountKey] = accID
		}
		var dedupKey string
		if accID != nil {
			dedupKey = fmt.Sprintf("id:%d", *accID)
		} else {
			dedupKey = unresolvedAccountIdentityKey(row, pendingAccountKeys)
		}
		state, ok := dedupStates[dedupKey]
		if !ok {
			state = &canonicalDedupState{extIDs: map[string]bool{}, hashes: map[string]bool{}}
			if accID != nil {
				ext, hashes, err := loadTxDedupSets(ctx, q, *accID)
				if err != nil {
					return nil, err
				}
				state.extIDs = ext
				state.hashes = hashes
			}
			dedupStates[dedupKey] = state
		}
		extID := strings.TrimSpace(row.ExternalID)
		hash := strings.TrimSpace(row.ImportHash)
		isDup := false
		if extID != "" && state.extIDs[extID] {
			isDup = true
		}
		if hash != "" && state.hashes[hash] {
			isDup = true
		}

		switch {
		case row.Status == RowStatusSkipped:
			row.Status = RowStatusSkipped
			preview.Skipped++
		case strings.TrimSpace(row.Warning) != "":
			row.Status = RowStatusWarning
			preview.Warnings++
			preview.WarningMessages = append(preview.WarningMessages, fmt.Sprintf("Line %d: %s", row.RowNumber, row.Warning))
		case row.Status == RowStatusDuplicate || isDup:
			row.Status = RowStatusDuplicate
			preview.Duplicates++
		default:
			row.Status = RowStatusNew
			preview.New++
			if extID != "" {
				state.extIDs[extID] = true
			}
			if hash != "" {
				state.hashes[hash] = true
			}
		}

		if row.Status == RowStatusNew {
			if accID == nil {
				name := strings.TrimSpace(row.AccountName)
				if name == "" {
					name = firstNonEmpty(strings.TrimSpace(row.BrokerName), "Imported Account")
				}
				accountNames[name] = true
			}
			if isInstrumentTxType(row.TxType) {
				instID, err := ResolveInstrumentID(ctx, q, row)
				if err != nil {
					return nil, err
				}
				if instID == nil {
					label := firstNonEmpty(strings.TrimSpace(row.Ticker), strings.TrimSpace(row.InstrumentName), strings.TrimSpace(row.ISIN))
					if label != "" {
						mic := strings.ToUpper(strings.TrimSpace(row.ExchangeMIC))
						key := mic + "\x00" + strings.ToUpper(label)
						if _, exists := instrumentLabels[key]; !exists {
							instrumentLabels[key] = instrumentLabelEntry{label: label, mic: mic}
						}
					}
				}
			}
		}
	}
	preview.AccountsToCreate = sortedUnique(accountNames)
	labelCounts := map[string]int{}
	for _, entry := range instrumentLabels {
		labelCounts[entry.label]++
	}
	labels := make([]string, 0, len(instrumentLabels))
	for _, entry := range instrumentLabels {
		label := entry.label
		if labelCounts[entry.label] > 1 && entry.mic != "" {
			label = fmt.Sprintf("%s (%s)", label, entry.mic)
		}
		labels = append(labels, label)
	}
	sort.Strings(labels)
	preview.InstrumentsToCreate = labels
	return preview, nil
}

func CommitCanonicalRows(ctx context.Context, mgr *db.DBManager, profileID, profileName, sourceSlug string, rows []*CanonicalRow, opts CommitOptions) (*UnifiedCommitResult, error) {
	if sourceSlug == "" {
		sourceSlug = "GENERIC_CSV"
	}
	result := &UnifiedCommitResult{
		ProfileID:                profileID,
		ProfileName:              profileName,
		CreatedAccountNames:      []string{},
		CreatedInstrumentTickers: []string{},
		CreatedInstrumentIDs:     []int64{},
		Warnings:                 []string{},
	}
	err := mgr.WithTx(ctx, func(tx *sql.Tx) error {
		preview, err := PreviewCanonicalRows(ctx, tx, profileID, profileName, sourceSlug, rows, PreviewOptions{AccountID: opts.AccountID, TaxWrapper: opts.TaxWrapper})
		if err != nil {
			return err
		}
		createdInstrumentSet := map[int64]bool{}
		for _, row := range preview.Rows {
			if row == nil {
				continue
			}
			switch row.Status {
			case RowStatusDuplicate:
				result.SkippedDuplicates++
				continue
			case RowStatusSkipped:
				result.SkippedWarnings++
				continue
			case RowStatusWarning:
				result.SkippedWarnings++
				result.Warnings = append(result.Warnings, fmt.Sprintf("Line %d: %s", row.RowNumber, row.Warning))
				continue
			}
			taxWrapper := firstNonEmpty(opts.TaxWrapper, row.TaxWrapper, "STANDARD")
			accountCurrency := firstNonEmpty(strings.TrimSpace(row.AccountCurrency), strings.TrimSpace(row.Currency), "PLN")
			if _, ok := normalizeCurrency(accountCurrency); !ok {
				return fmt.Errorf("row %d: invalid account currency %q", row.RowNumber, row.AccountCurrency)
			}
			txType := strings.ToUpper(strings.TrimSpace(row.TxType))
			if txType == "" {
				return fmt.Errorf("row %d: missing transaction type", row.RowNumber)
			}
			accountID, createdAccount, created, err := GetOrCreateAccountForRow(ctx, tx, opts.AccountID, row, taxWrapper, accountCurrency)
			if err != nil {
				return err
			}
			if created {
				result.CreatedAccounts++
				result.CreatedAccountNames = append(result.CreatedAccountNames, createdAccount)
			}
			var instrumentID *int64
			if isInstrumentTxType(txType) {
				id, createdInst, err := GetOrCreateInstrument(ctx, tx, row)
				if err != nil {
					return err
				}
				instrumentID = id
				if createdInst && id != nil && !createdInstrumentSet[*id] {
					createdInstrumentSet[*id] = true
					result.CreatedInstruments++
					result.CreatedInstrumentIDs = append(result.CreatedInstrumentIDs, *id)
					ticker := firstNonEmpty(strings.TrimSpace(row.Ticker), strings.TrimSpace(row.InstrumentName), strings.TrimSpace(row.ISIN))
					result.CreatedInstrumentTickers = append(result.CreatedInstrumentTickers, ticker)
				}
			}
			currency, ok := normalizeCurrency(row.Currency)
			if !ok {
				return fmt.Errorf("row %d: invalid currency %q", row.RowNumber, row.Currency)
			}
			source := strings.ToUpper(strings.TrimSpace(firstNonEmpty(row.SourceSlug, sourceSlug)))
			if source == "" {
				source = "MANUAL"
			}
			if !sourceSlugRe.MatchString(source) {
				return fmt.Errorf("row %d: invalid source slug %q", row.RowNumber, source)
			}
			if err := insertImportedTx(ctx, tx, importedTx{
				accountID:    accountID,
				instrumentID: sqlutil.NullInt64(instrumentID),
				txType:       txType,
				tradeDate:    strings.TrimSpace(row.TradeDate),
				quantity:     row.Quantity,
				unitPrice:    row.UnitPrice,
				grossAmount:  row.GrossAmount,
				fee:          row.Fee,
				tax:          row.Tax,
				netAmount:    row.NetAmount,
				currency:     currency,
				fxRate:       nullDecimal(row.FxRate, money.ScaleE6),
				source:       source,
				externalID:   sqlutil.NullStringValue(row.ExternalID),
				importHash:   sqlutil.NullStringValue(row.ImportHash),
				notes:        row.Notes,
			}); err != nil {
				return fmt.Errorf("insert canonical transaction: %w", err)
			}
			result.Inserted++
		}
		if opts.CustomProfile != nil {
			if err := saveCustomProfileTx(ctx, tx, *opts.CustomProfile); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		slog.Error("import commit failed", "profile_id", profileID, "source", sourceSlug, "error", err)
		return nil, err
	}
	slog.Info("import committed",
		"profile_id", profileID,
		"source", sourceSlug,
		"inserted", result.Inserted,
		"skipped_duplicates", result.SkippedDuplicates,
		"skipped_warnings", result.SkippedWarnings,
		"created_accounts", result.CreatedAccounts,
		"created_instruments", result.CreatedInstruments,
	)
	if result.CreatedAccountNames == nil {
		result.CreatedAccountNames = []string{}
	}
	if result.CreatedInstrumentTickers == nil {
		result.CreatedInstrumentTickers = []string{}
	}
	if result.CreatedInstrumentIDs == nil {
		result.CreatedInstrumentIDs = []int64{}
	}
	if result.Warnings == nil {
		result.Warnings = []string{}
	}
	return result, nil
}
