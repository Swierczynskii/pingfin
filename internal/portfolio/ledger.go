package portfolio

import (
	"time"

	"github.com/shopspring/decimal"
)

// mutableLot is an open FIFO lot (Python _MutableLot).
type mutableLot struct {
	txID              int64
	accountID         int64
	accountName       string
	taxWrapper        string
	instrumentID      int64
	tradeDate         time.Time
	originalQuantity  decimal.Decimal
	remainingQuantity decimal.Decimal
	unitCostReporting decimal.Decimal
	nativeCurrency    string
}

// ledgerAccumulator accumulates FIFO state for one (account, instrument).
// openQty/openCost are maintained incrementally (BUY adds qty and
// qty*unitCost, SELL subtracts consumed qty/cost, splits adjust by the
// exact lot recomputation delta) so performance-series snapshots sum
// ledger keys instead of re-walking every open lot on every date. The
// aggregates are exactly Σ remainingQuantity and Σ remaining*unitCost
// over lots: decimal mul/add are exact, and the only inexact op (split
// unit-cost division) is mirrored via the per-lot delta on splits.
type ledgerAccumulator struct {
	lots            []*mutableLot
	openQty         decimal.Decimal
	openCost        decimal.Decimal
	realizedGain    decimal.Decimal
	dividendsNet    decimal.Decimal
	interestNet     decimal.Decimal
	tradeFees       decimal.Decimal
	standaloneFees  decimal.Decimal
	taxWrapper      string
	firstBuyDate    time.Time
	lastSellDate    time.Time
	hasSell         bool
	totalBoughtCost decimal.Decimal
}

type ledgerKey struct {
	accountID    int64
	instrumentID int64
}

// ledgerBook owns all ledgers plus chronological split application state.
type ledgerBook struct {
	ledgers   map[ledgerKey]*ledgerAccumulator
	fx        *fxConverter
	reporting ReportingCurrency
	splits    map[int64][]splitEvent
	applied   map[int64]int // next split index per instrument

	// Account-level (no instrument) signed cashflows in reporting
	// currency: ADJUSTMENT is realized gain/loss, INTEREST is income.
	// They have no position row, so report.go folds them into the
	// summary totals directly.
	accountAdjustments decimal.Decimal
	accountInterest    decimal.Decimal
}

func newLedgerBook(fx *fxConverter, reporting ReportingCurrency, splits map[int64][]splitEvent) *ledgerBook {
	return &ledgerBook{
		ledgers:   map[ledgerKey]*ledgerAccumulator{},
		fx:        fx,
		reporting: reporting,
		splits:    splits,
		applied:   map[int64]int{},
	}
}

// applySplitsUpTo applies pending splits for one instrument with
// split_date <= upTo to lots acquired before each split date.
func (b *ledgerBook) applySplitsUpTo(instrumentID int64, upTo time.Time) {
	events := b.splits[instrumentID]
	idx := b.applied[instrumentID]
	for idx < len(events) && !events[idx].date.After(upTo) {
		split := events[idx]
		if split.ratio.GreaterThan(decZero) && !split.ratio.Equal(decOne) {
			for key, acc := range b.ledgers {
				if key.instrumentID != instrumentID {
					continue
				}
				for _, lot := range acc.lots {
					if lot.tradeDate.Before(split.date) {
						oldRemaining := lot.remainingQuantity
						oldCost := lot.remainingQuantity.Mul(lot.unitCostReporting)
						lot.originalQuantity = lot.originalQuantity.Mul(split.ratio)
						lot.remainingQuantity = lot.remainingQuantity.Mul(split.ratio)
						lot.unitCostReporting = lot.unitCostReporting.Div(split.ratio)
						acc.openQty = acc.openQty.Add(lot.remainingQuantity.Sub(oldRemaining))
						acc.openCost = acc.openCost.Add(lot.remainingQuantity.Mul(lot.unitCostReporting).Sub(oldCost))
					}
				}
			}
		}
		idx++
	}
	b.applied[instrumentID] = idx
}

// applySplitsUpToAll applies pending splits for every instrument.
func (b *ledgerBook) applySplitsUpToAll(upTo time.Time) {
	for instID := range b.splits {
		b.applySplitsUpTo(instID, upTo)
	}
}

func buyTotalCostNative(tx txRow) decimal.Decimal {
	gross := tx.grossAmount.Abs()
	if gross.IsZero() {
		gross = tx.quantity.Abs().Mul(tx.unitPrice)
	}
	return gross.Add(tx.fee)
}

func sellNetProceedsNative(tx txRow) decimal.Decimal {
	gross := tx.grossAmount.Abs()
	if gross.IsZero() {
		gross = tx.quantity.Abs().Mul(tx.unitPrice)
	}
	return gross.Sub(tx.fee)
}

func dividendNetNative(tx txRow) decimal.Decimal {
	if !tx.grossAmount.IsZero() {
		return tx.grossAmount.Abs().Sub(tx.tax).Sub(tx.fee)
	}
	return tx.netAmount.Abs()
}

func standaloneFeeNative(tx txRow) decimal.Decimal {
	if tx.fee.GreaterThan(decZero) {
		return tx.fee
	}
	if !tx.grossAmount.IsZero() {
		return tx.grossAmount.Abs()
	}
	return tx.netAmount.Abs()
}

// signedCashNative is the signed brokerage-cash delta of a cash
// operation whose direction carries meaning (ADJUSTMENT, INTEREST):
// net amount when present (XTB stores net == gross == amount for
// these rows, and net_worth's cash delta for ADJUSTMENT is exactly
// net), otherwise the signed gross amount.
func signedCashNative(tx txRow) decimal.Decimal {
	if !tx.netAmount.IsZero() {
		return tx.netAmount
	}
	return tx.grossAmount
}

func standaloneTaxNative(tx txRow) decimal.Decimal {
	if tx.tax.GreaterThan(decZero) {
		return tx.tax
	}
	if !tx.grossAmount.IsZero() {
		return tx.grossAmount.Abs()
	}
	return tx.netAmount.Abs()
}

// applyTransaction applies one transaction to the FIFO ledger, returning
// (externalCashFlow, accountLevelFee) in reporting currency: external
// cash flow > 0 for capital added (buys, standalone fees), < 0 for capital
// returned (sells, net dividends, interest, positive adjustments).
// Mirrors _apply_transaction, with the pin-41v4 correction that
// ADJUSTMENT/INTEREST (and nil-instrument TAX) are no longer ignored.
func (b *ledgerBook) applyTransaction(tx txRow) (decimal.Decimal, decimal.Decimal) {
	conv := func(amt decimal.Decimal) decimal.Decimal {
		return b.fx.convert(amt, tx.currency, string(b.reporting), tx.tradeDate, tx.fxRate)
	}

	if tx.instrumentID == nil {
		switch tx.txType {
		case "FEE":
			feeRep := conv(standaloneFeeNative(tx))
			return feeRep, feeRep
		case "TAX":
			// Account-level tax drag, symmetric with instrument-linked
			// TAX and with nil-instrument FEE above: positive external
			// cash flow, reported via the unassigned-fee channel so it
			// reduces total return.
			taxRep := conv(standaloneTaxNative(tx))
			return taxRep, taxRep
		case "ADJUSTMENT":
			adjRep := conv(signedCashNative(tx))
			b.accountAdjustments = b.accountAdjustments.Add(adjRep)
			return adjRep.Neg(), decZero
		case "INTEREST":
			intRep := conv(signedCashNative(tx))
			b.accountInterest = b.accountInterest.Add(intRep)
			return intRep.Neg(), decZero
		}
		return decZero, decZero
	}

	// Chronological split adjustment for lots held before this transaction.
	b.applySplitsUpTo(*tx.instrumentID, tx.tradeDate)

	key := ledgerKey{accountID: tx.accountID, instrumentID: *tx.instrumentID}
	acc, ok := b.ledgers[key]
	if !ok {
		acc = &ledgerAccumulator{lots: []*mutableLot{}}
		b.ledgers[key] = acc
	}
	acc.taxWrapper = tx.taxWrapper

	switch tx.txType {
	case "BUY":
		qty := tx.quantity.Abs()
		if qty.LessThanOrEqual(decZero) {
			return decZero, decZero
		}
		totalCostRep := conv(buyTotalCostNative(tx))
		unitCostRep := totalCostRep.Div(qty)
		acc.lots = append(acc.lots, &mutableLot{
			txID: tx.id, accountID: tx.accountID, accountName: tx.accountName,
			taxWrapper: tx.taxWrapper, instrumentID: *tx.instrumentID, tradeDate: tx.tradeDate,
			originalQuantity: qty, remainingQuantity: qty,
			unitCostReporting: unitCostRep, nativeCurrency: tx.currency,
		})
		acc.openQty = acc.openQty.Add(qty)
		acc.openCost = acc.openCost.Add(qty.Mul(unitCostRep))
		acc.totalBoughtCost = acc.totalBoughtCost.Add(totalCostRep)
		if acc.firstBuyDate.IsZero() || tx.tradeDate.Before(acc.firstBuyDate) {
			acc.firstBuyDate = tx.tradeDate
		}
		if tx.fee.GreaterThan(decZero) {
			acc.tradeFees = acc.tradeFees.Add(conv(tx.fee))
		}
		return totalCostRep, decZero

	case "SELL":
		qtyToSell := tx.quantity.Abs()
		if qtyToSell.LessThanOrEqual(decZero) {
			return decZero, decZero
		}
		acc.hasSell = true
		if tx.tradeDate.After(acc.lastSellDate) {
			acc.lastSellDate = tx.tradeDate
		}
		proceedsRep := conv(sellNetProceedsNative(tx))
		matchedCostRep := decZero
		consumedQty := decZero
		remaining := qtyToSell
		for remaining.GreaterThan(decZero) && len(acc.lots) > 0 {
			lot := acc.lots[0]
			take := lot.remainingQuantity
			if remaining.LessThan(take) {
				take = remaining
			}
			consumedQty = consumedQty.Add(take)
			matchedCostRep = matchedCostRep.Add(take.Mul(lot.unitCostReporting))
			lot.remainingQuantity = lot.remainingQuantity.Sub(take)
			remaining = remaining.Sub(take)
			if lot.remainingQuantity.LessThanOrEqual(decZero) {
				acc.lots[0] = nil
				acc.lots = acc.lots[1:]
				if len(acc.lots) == 0 {
					acc.lots = []*mutableLot{}
				}
			}
		}
		acc.openQty = acc.openQty.Sub(consumedQty)
		acc.openCost = acc.openCost.Sub(matchedCostRep)
		acc.realizedGain = acc.realizedGain.Add(proceedsRep.Sub(matchedCostRep))
		if tx.fee.GreaterThan(decZero) {
			acc.tradeFees = acc.tradeFees.Add(conv(tx.fee))
		}
		return proceedsRep.Neg(), decZero

	case "DIVIDEND":
		divRep := conv(dividendNetNative(tx))
		acc.dividendsNet = acc.dividendsNet.Add(divRep)
		if tx.fee.GreaterThan(decZero) {
			acc.tradeFees = acc.tradeFees.Add(conv(tx.fee))
		}
		return divRep.Neg(), decZero

	case "DIVIDEND_REVERSAL":
		revRep := conv(dividendNetNative(tx))
		acc.dividendsNet = acc.dividendsNet.Sub(revRep)
		return revRep, decZero

	case "FEE":
		feeRep := conv(standaloneFeeNative(tx))
		acc.standaloneFees = acc.standaloneFees.Add(feeRep)
		return feeRep, decZero

	case "TAX":
		taxRep := conv(standaloneTaxNative(tx))
		acc.dividendsNet = acc.dividendsNet.Sub(taxRep)
		return taxRep, decZero

	case "ADJUSTMENT":
		// Signed realized cash: a positive adjustment (e.g. XTB CFD
		// close-trade profit, cashback, refund) is cash returned to
		// the investor, like a dividend (negative external cash
		// flow); a negative adjustment (CFD close-trade loss,
		// credit-out) is cash paid out, like a fee (positive
		// external cash flow). Returning 0 here (the old behaviour)
		// left the offsetting FEE unopposed in TWR and produced a
		// spurious one-day crash (pin-41v4).
		adjRep := conv(signedCashNative(tx))
		acc.realizedGain = acc.realizedGain.Add(adjRep)
		return adjRep.Neg(), decZero

	case "INTEREST":
		// Interest received is investment income, like a dividend:
		// negative external cash flow so it boosts the TWR numerator.
		// A negative interest row (reversal) symmetrically drags.
		intRep := conv(signedCashNative(tx))
		acc.interestNet = acc.interestNet.Add(intRep)
		return intRep.Neg(), decZero
	}

	return decZero, decZero
}
