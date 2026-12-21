// Package bonds implements the exact grosz valuation engine for Polish
// retail treasury bonds (EDO, TOS, OTS), ported from
// the Python prototype's bonds/engine.py (ADR 7). All money math uses
// shopspring/decimal via internal/money (DivisionPrecision 28); never float64.
package bonds

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
)

// SeriesType is the bond series: EDO (10Y CPI+margin), TOS (3Y fixed),
// OTS (3M fixed).
type SeriesType string

const (
	SeriesEDO SeriesType = "EDO"
	SeriesTOS SeriesType = "TOS"
	SeriesOTS SeriesType = "OTS"
)

// TaxWrapper is the account tax wrapper.
type TaxWrapper string

const (
	TaxStandard TaxWrapper = "STANDARD"
	TaxIKE      TaxWrapper = "IKE"
	TaxIKZE     TaxWrapper = "IKZE"
	TaxOKI      TaxWrapper = "OKI"
)

// RedemptionType distinguishes early redemption from maturity payout.
type RedemptionType string

const (
	RedemptionEarly    RedemptionType = "EARLY"
	RedemptionMaturity RedemptionType = "MATURITY"
)

// RateSource identifies how a period rate was resolved.
type RateSource string

const (
	RateFixed    RateSource = "FIXED"
	RateCPI      RateSource = "CPI"
	RateOverride RateSource = "OVERRIDE"
	RateMissing  RateSource = "MISSING"
)

// PeriodStatus is the lifecycle status of an interest period.
type PeriodStatus string

const (
	StatusCompleted  PeriodStatus = "COMPLETED"
	StatusInProgress PeriodStatus = "IN_PROGRESS"
	StatusFuture     PeriodStatus = "FUTURE"
	StatusMissingCPI PeriodStatus = "MISSING_CPI"
)

const (
	// NominalMinor is 100.00 PLN in grosze.
	NominalMinor int64 = 10_000
)

// EarlyFeeCutoffDate is when the fee schedule increased.
var EarlyFeeCutoffDate = Date(2024, 9, 1)

// MFPreliminaryJanCPIBps holds official GUS preliminary January YoY CPI
// readings (announced in February, before March basket reweighting). Keys are
// "YYYY-01", values are bps. March-start EDO periods use these for
// GUS-sourced January rows; manual overrides are preserved verbatim.
var MFPreliminaryJanCPIBps = map[string]int64{
	"2020-01": 440,
	"2021-01": 270,
	"2022-01": 920,
	"2023-01": 1720,
	"2024-01": 390,
	"2025-01": 530,
	"2026-01": 220,
}

var decOne = decimal.NewFromInt(1)

// BondRedemption is a partial or full redemption/sale event on a bond lot.
type BondRedemption struct {
	ID             int64          `json:"id,omitempty"`
	LotID          int64          `json:"lot_id,omitempty"`
	RedemptionDate time.Time      `json:"redemption_date"`
	RedemptionType RedemptionType `json:"redemption_type"`
	Quantity       int64          `json:"quantity"`
	PayoutNetMinor *int64         `json:"payout_net_minor"`
	Notes          string         `json:"notes"`
}

// BondLot is a purchased Polish retail treasury bond lot.
type BondLot struct {
	ID                      int64            `json:"id,omitempty"`
	AccountID               *int64           `json:"account_id"`
	EmissionCode            string           `json:"emission_code"`
	SeriesType              SeriesType       `json:"series_type"`
	PurchaseDate            time.Time        `json:"purchase_date"`
	Quantity                int64            `json:"quantity"`
	PurchasePriceMinor      int64            `json:"purchase_price_minor"`
	TaxWrapper              TaxWrapper       `json:"tax_wrapper"`
	FirstPeriodRateBps      int64            `json:"first_period_rate_bps"`
	MarginBps               int64            `json:"margin_bps"`
	EarlyRedemptionFeeMinor int64            `json:"early_redemption_fee_minor"`
	Notes                   string           `json:"notes"`
	Redemptions             []BondRedemption `json:"redemptions"`
}

// MissingCPIPeriod identifies an EDO period whose required CPI month is missing.
type MissingCPIPeriod struct {
	PeriodNo          int64     `json:"period_no"`
	PeriodStart       time.Time `json:"period_start"`
	RequiredYearMonth string    `json:"required_year_month"`
}

// PeriodBreakdown is a per-period interest schedule row.
type PeriodBreakdown struct {
	PeriodNo             int64        `json:"period_no"`
	StartDate            time.Time    `json:"start_date"`
	EndDate              time.Time    `json:"end_date"`
	PeriodDays           int64        `json:"period_days"`
	ElapsedDays          int64        `json:"elapsed_days"`
	RateBps              *int64       `json:"rate_bps"`
	RateSource           RateSource   `json:"rate_source"`
	RequiredCPIYearMonth *string      `json:"required_cpi_year_month"`
	CPIYoyBps            *int64       `json:"cpi_yoy_bps"`
	StartingBaseMinor    int64        `json:"starting_base_minor"`
	AccruedInterestMinor int64        `json:"accrued_interest_minor"`
	EndingBaseMinor      int64        `json:"ending_base_minor"`
	Status               PeriodStatus `json:"status"`
}

// BondValuation is the complete grosz-exact valuation for a lot on a date.
type BondValuation struct {
	ValuationDate                    time.Time          `json:"valuation_date"`
	EffectiveValuationDate           time.Time          `json:"effective_valuation_date"`
	MaturityDate                     time.Time          `json:"maturity_date"`
	IsMatured                        bool               `json:"is_matured"`
	InitialQuantity                  int64              `json:"initial_quantity"`
	RedeemedQuantity                 int64              `json:"redeemed_quantity"`
	RemainingQuantity                int64              `json:"remaining_quantity"`
	CostBasisMinor                   int64              `json:"cost_basis_minor"`
	NominalValueMinor                int64              `json:"nominal_value_minor"`
	CurrentPeriodAccruedPerBondMinor int64              `json:"current_period_accrued_per_bond_minor"`
	UnpaidInterestPerBondMinor       int64              `json:"unpaid_interest_per_bond_minor"`
	GrossAccruedInterestMinor        int64              `json:"gross_accrued_interest_minor"`
	GrossValueMinor                  int64              `json:"gross_value_minor"`
	EffectiveFeePerBondMinor         int64              `json:"effective_fee_per_bond_minor"`
	EffectiveFeeMinor                int64              `json:"effective_fee_minor"`
	ForfeitedInterestMinor           int64              `json:"forfeited_interest_minor"`
	RolloverDiscountMinor            int64              `json:"rollover_discount_minor"`
	TaxBaseMinor                     int64              `json:"tax_base_minor"`
	BelkaTaxMinor                    int64              `json:"belka_tax_minor"`
	EarlyRedemptionNetValueMinor     int64              `json:"early_redemption_net_value_minor"`
	NetProfitMinor                   int64              `json:"net_profit_minor"`
	GrossProfitMinor                 int64              `json:"gross_profit_minor"`
	ProjectedMaturityNetValueMinor   *int64             `json:"projected_maturity_net_value_minor"`
	HasMissingCPI                    bool               `json:"has_missing_cpi"`
	MissingCPIPeriods                []MissingCPIPeriod `json:"missing_cpi_periods"`
	Periods                          []PeriodBreakdown  `json:"periods"`
}

// BondSeriesPoint is a single day in a lot's valuation time series.
type BondSeriesPoint struct {
	Date                         time.Time `json:"date"`
	RemainingQuantity            int64     `json:"remaining_quantity"`
	CostBasisMinor               int64     `json:"cost_basis_minor"`
	GrossValueMinor              int64     `json:"gross_value_minor"`
	EarlyRedemptionNetValueMinor int64     `json:"early_redemption_net_value_minor"`
	NetProfitMinor               int64     `json:"net_profit_minor"`
	GrossProfitMinor             int64     `json:"gross_profit_minor"`
}

// CPIMonthlyRow is one raw cpi_monthly row used to build the bond CPI map.
type CPIMonthlyRow struct {
	YearMonth string
	YoyBps    int64
	Notes     string
}

// Date returns a UTC-midnight date.
func Date(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func dateOnly(d time.Time) time.Time {
	if d.Location() == time.UTC && d.Hour() == 0 && d.Minute() == 0 && d.Second() == 0 && d.Nanosecond() == 0 {
		return d
	}
	return Date(d.Year(), d.Month(), d.Day())
}

func isLeap(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}

var daysInMonthTable = [12]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

func daysInMonth(year int, month time.Month) int {
	if month == time.February && isLeap(year) {
		return 29
	}
	return daysInMonthTable[int(month)-1]
}

// AddMonths adds calendar months, clamping day to the target month's last day.
func AddMonths(d time.Time, months int) time.Time {
	d = dateOnly(d)
	total := d.Year()*12 + int(d.Month()-1) + months
	year := total / 12
	monthZero := total % 12
	if monthZero < 0 {
		monthZero += 12
		year--
	}
	month := time.Month(monthZero + 1)
	day := d.Day()
	if last := daysInMonth(year, month); day > last {
		day = last
	}
	return Date(year, month, day)
}

// AddYears adds calendar years, clamping Feb 29 to Feb 28 in non-leap years.
func AddYears(d time.Time, years int) time.Time {
	d = dateOnly(d)
	month := d.Month()
	day := d.Day()
	year := d.Year() + years
	if last := daysInMonth(year, month); day > last {
		day = last
	}
	return Date(year, month, day)
}

// MaturityDateFor returns the maturity date anchored to purchaseDate.
func MaturityDateFor(series SeriesType, purchaseDate time.Time) time.Time {
	switch series {
	case SeriesOTS:
		return AddMonths(purchaseDate, 3)
	case SeriesTOS:
		return AddYears(purchaseDate, 3)
	default:
		return AddYears(purchaseDate, 10)
	}
}

// DefaultEarlyRedemptionFeeMinor returns the official MF fee per bond (grosze).
func DefaultEarlyRedemptionFeeMinor(series SeriesType, purchaseDate time.Time) int64 {
	if series == SeriesOTS {
		return 0
	}
	isNew := !dateOnly(purchaseDate).Before(EarlyFeeCutoffDate)
	if series == SeriesTOS {
		if isNew {
			return 100
		}
		return 70
	}
	if isNew {
		return 300
	}
	return 200
}

// RequiredCPIYearMonth returns the YYYY-MM CPI month required for an EDO
// period starting on periodStart: 2 calendar months before its month.
func RequiredCPIYearMonth(periodStart time.Time) string {
	year := periodStart.Year()
	month := int(periodStart.Month()) - 2
	if month <= 0 {
		month += 12
		year--
	}
	if year < 0 || year > 9999 {
		return fmt.Sprintf("%04d-%02d", year, month)
	}
	var b [7]byte
	b[0] = byte('0' + (year/1000)%10)
	b[1] = byte('0' + (year/100)%10)
	b[2] = byte('0' + (year/10)%10)
	b[3] = byte('0' + year%10)
	b[4] = '-'
	b[5] = byte('0' + month/10)
	b[6] = byte('0' + month%10)
	return string(b[:])
}

func BuildBondCPIMap(rows []CPIMonthlyRow) map[string]int64 {
	result := make(map[string]int64, len(rows))
	for _, r := range rows {
		ym := strings.TrimSpace(r.YearMonth)
		isGUS := strings.HasPrefix(strings.ToUpper(strings.TrimSpace(r.Notes)), "GUS")
		if isGUS && strings.HasSuffix(ym, "-01") {
			if v, ok := MFPreliminaryJanCPIBps[ym]; ok {
				result[ym] = v
				continue
			}
		}
		result[ym] = r.YoyBps
	}
	return result
}

// RoundHalfUpMinor rounds a Decimal already in grosze with ROUND_HALF_UP.
func RoundHalfUpMinor(amountMinor decimal.Decimal) int64 {
	return money.RoundHalfUp(amountMinor, 0).IntPart()
}

// ComputeBelkaTaxMinor computes lot-level 19% Belka tax, ROUND_CEILING to
// full grosze (19/100 is exact); 0% for IKE/IKZE or non-positive base.
func ComputeBelkaTaxMinor(taxBaseMinor int64, wrapper TaxWrapper) int64 {
	if wrapper == TaxIKE || wrapper == TaxIKZE || taxBaseMinor <= 0 {
		return 0
	}
	return (taxBaseMinor*19 + 99) / 100
}

func purchasePriceMinor(lot BondLot) int64 {
	if lot.PurchasePriceMinor == 0 {
		return NominalMinor
	}
	return lot.PurchasePriceMinor
}

func taxWrapper(lot BondLot) TaxWrapper {
	if lot.TaxWrapper == "" {
		return TaxStandard
	}
	return lot.TaxWrapper
}

func bpsDecimal(bps int64) decimal.Decimal {
	// Exact: bps/10000 is a terminating decimal, so shifting the exponent
	// is numerically identical to dividing by 10000 (without a big.Int Div).
	return decimal.NewFromInt(bps).Shift(-4)
}

// otsYearFraction is Actual/Actual (ISDA): common days/365 + leap days/366.
func otsYearFraction(start, end time.Time) decimal.Decimal {
	if !end.After(start) {
		return decimal.Zero
	}
	var commonDays, leapDays int64
	for year := start.Year(); year <= end.Year(); year++ {
		segStart := maxTime(start, Date(year, 1, 1))
		segEnd := minTime(end, Date(year+1, 1, 1))
		days := int64(segEnd.Sub(segStart).Hours() / 24)
		if days < 0 {
			days = 0
		}
		if isLeap(year) {
			leapDays += days
		} else {
			commonDays += days
		}
	}
	return decimal.NewFromInt(commonDays).Div(decimal.NewFromInt(365)).
		Add(decimal.NewFromInt(leapDays).Div(decimal.NewFromInt(366)))
}

// resolvePeriodRate returns (rateBps, source, requiredYM, cpiYoy); rateBps nil = missing.
func resolvePeriodRate(lot BondLot, periodNo int64, periodStart time.Time, cpiMonthly map[string]int64, overrides map[int64]int64) (*int64, RateSource, *string, *int64) {
	if v, ok := overrides[periodNo]; ok {
		var reqYM *string
		var cpiYoy *int64
		if lot.SeriesType == SeriesEDO && periodNo >= 2 {
			s := RequiredCPIYearMonth(periodStart)
			reqYM = &s
			if c, ok := cpiMonthly[s]; ok {
				cc := c
				cpiYoy = &cc
			}
		}
		vv := v
		return &vv, RateOverride, reqYM, cpiYoy
	}
	if lot.SeriesType == SeriesOTS || lot.SeriesType == SeriesTOS || periodNo == 1 {
		v := lot.FirstPeriodRateBps
		return &v, RateFixed, nil, nil
	}
	reqYM := RequiredCPIYearMonth(periodStart)
	cpiYoy, ok := cpiMonthly[reqYM]
	if !ok {
		y := reqYM
		return nil, RateMissing, &y, nil
	}
	floored := cpiYoy
	if floored < 0 {
		floored = 0
	}
	r := floored + lot.MarginBps
	c := cpiYoy
	y := reqYM
	return &r, RateCPI, &y, &c
}

func remainingQuantityOn(lot BondLot, asOf time.Time, quantityOverride *int64) (redeemed, remaining int64) {
	if quantityOverride != nil {
		if *quantityOverride < 0 {
			return 0, 0
		}
		return 0, *quantityOverride
	}
	if asOf.Before(dateOnly(lot.PurchaseDate)) {
		return 0, 0
	}
	for _, r := range lot.Redemptions {
		if !dateOnly(r.RedemptionDate).After(asOf) {
			redeemed += r.Quantity
		}
	}
	remaining = lot.Quantity - redeemed
	if remaining < 0 {
		remaining = 0
	}
	return redeemed, remaining
}

type netFigures struct {
	costBasis    int64
	nominal      int64
	grossAccrued int64
	grossValue   int64
	feePerBond   int64
	effectiveFee int64
	forfeited    int64
	rollover     int64
	taxBase      int64
}

func computeNetForQuantity(lot BondLot, quantity, unpaidPerBond int64, isMatured bool) netFigures {
	price := purchasePriceMinor(lot)
	costBasis := quantity * price
	nominal := quantity * NominalMinor
	grossAccrued := quantity * unpaidPerBond
	grossValue := nominal + grossAccrued
	discountPerBond := NominalMinor - price
	rollover := quantity * discountPerBond

	if lot.SeriesType == SeriesOTS && !isMatured {
		return netFigures{
			costBasis: costBasis, nominal: nominal, grossAccrued: grossAccrued,
			grossValue: grossValue, forfeited: grossAccrued,
		}
	}
	var feePerBond int64
	if !isMatured {
		feePerBond = min(lot.EarlyRedemptionFeeMinor, unpaidPerBond)
	}
	effFee := quantity * feePerBond
	taxBase := quantity * (unpaidPerBond - feePerBond + discountPerBond)
	return netFigures{
		costBasis: costBasis, nominal: nominal, grossAccrued: grossAccrued,
		grossValue: grossValue, feePerBond: feePerBond, effectiveFee: effFee,
		rollover: rollover, taxBase: taxBase,
	}
}

func computeBelkaAndEarlyNet(series SeriesType, wrapper TaxWrapper, figures netFigures, isMatured bool) (int64, int64) {
	if series == SeriesOTS && !isMatured {
		return 0, figures.nominal
	}
	belka := ComputeBelkaTaxMinor(figures.taxBase, wrapper)
	earlyNet := figures.nominal + (figures.grossAccrued - figures.effectiveFee) - belka
	return belka, earlyNet
}

// ValuateOptions carries optional inputs for ValuateBondLotWithOptions.
type ValuateOptions struct {
	CPIMonthly                map[string]int64
	PeriodRateOverrides       map[int64]int64
	QuantityOverride          *int64
	IncludeMaturityProjection bool
	// OmitPeriodBreakdown skips constructing PeriodBreakdown rows (the
	// overview lists only totals; only the lot detail page needs them).
	// All other valuation figures are computed identically.
	OmitPeriodBreakdown bool
}

// ValuateBondLot valuates a lot on valuationDate (projected maturity included).
func ValuateBondLot(lot BondLot, valuationDate time.Time, cpiMonthly map[string]int64, periodRateOverrides map[int64]int64) BondValuation {
	return valuateBondLot(lot, valuationDate, ValuateOptions{
		CPIMonthly: cpiMonthly, PeriodRateOverrides: periodRateOverrides,
		IncludeMaturityProjection: true,
	})
}

// ValuateBondLotWithOptions is ValuateBondLot with full options control.
func ValuateBondLotWithOptions(lot BondLot, valuationDate time.Time, opts ValuateOptions) BondValuation {
	return valuateBondLot(lot, valuationDate, opts)
}

// BondLightValuation is the subset of BondValuation needed by portfolio
// aggregations (net-worth history/snapshot), in exact grosze.
type BondLightValuation struct {
	RemainingQuantity            int64
	CostBasisMinor               int64
	EarlyRedemptionNetValueMinor int64
	HasMissingCPI                bool
	IsMatured                    bool
}

type lightPeriod struct {
	start     time.Time
	end       time.Time
	rateDec   decimal.Decimal
	startBase decimal.Decimal
	// dailyRate is startBase*rateDec, precomputed in NewBondLotEvaluator
	// so Valuate saves one decimal.Mul per call. (Despite the name it is
	// the full-period interest amount before the elapsed/days scaling;
	// decimal.Mul is exact/associative here, so parity is preserved.)
	dailyRate decimal.Decimal
	daysDec   decimal.Decimal
}

// BondLotEvaluator precomputes a lot's period schedule (period dates,
// resolved rates, and compounded per-bond bases) once, so valuating the
// lot at many dates — as net-worth history does — avoids re-resolving CPI
// rates and re-compounding completed periods on every date. The light
// valuation is numerically identical to ValuateBondLotWithOptions with
// IncludeMaturityProjection=false: it performs the same decimal
// operations for the in-progress period and the same integer net/tax
// figures, just starting from the precomputed period bases.
type BondLotEvaluator struct {
	lot             BondLot
	purchase        time.Time
	matDate         time.Time
	quantityOver    *int64
	redemptionDates []time.Time
	redemptionQtys  []int64
	wrapper         TaxWrapper

	periods         []lightPeriod // EDO/TOS periods before any missing-CPI period
	hasMissingFrom  bool
	frozenStart     time.Time
	frozenBase      decimal.Decimal
	finalBase       decimal.Decimal // base after last period, or frozenBase when truncated
	otsNominalTimes decimal.Decimal // OTS: NominalMinor * rateDec, precomputed
}

// NewBondLotEvaluator builds an evaluator for lot under opts (CPI map and
// period-rate overrides are captured by value-semantics copy at build time
// via the resolved schedule; later mutation of opts maps does not affect it).
func NewBondLotEvaluator(lot BondLot, opts ValuateOptions) *BondLotEvaluator {
	cpiMap := opts.CPIMonthly
	if cpiMap == nil {
		cpiMap = map[string]int64{}
	}
	overrides := opts.PeriodRateOverrides
	if overrides == nil {
		overrides = map[int64]int64{}
	}
	e := &BondLotEvaluator{
		lot:      lot,
		purchase: dateOnly(lot.PurchaseDate),
		wrapper:  taxWrapper(lot),
	}
	e.matDate = MaturityDateFor(lot.SeriesType, e.purchase)
	if opts.QuantityOverride != nil {
		v := *opts.QuantityOverride
		e.quantityOver = &v
	}
	if len(lot.Redemptions) > 0 {
		e.redemptionDates = make([]time.Time, 0, len(lot.Redemptions))
		e.redemptionQtys = make([]int64, 0, len(lot.Redemptions))
	}
	for _, r := range lot.Redemptions {
		e.redemptionDates = append(e.redemptionDates, dateOnly(r.RedemptionDate))
		e.redemptionQtys = append(e.redemptionQtys, r.Quantity)
	}
	if lot.SeriesType == SeriesOTS {
		rateBps, _, _, _ := resolvePeriodRate(lot, 1, e.purchase, cpiMap, overrides)
		e.otsNominalTimes = decimal.NewFromInt(NominalMinor).Mul(bpsDecimal(derefOr(rateBps, 0)))
		return e
	}
	numPeriods := int64(10)
	if lot.SeriesType == SeriesTOS {
		numPeriods = 3
	}
	e.periods = make([]lightPeriod, 0, numPeriods)
	baseExact := decimal.NewFromInt(NominalMinor)
	for periodNo := int64(1); periodNo <= numPeriods; periodNo++ {
		pStart := AddYears(e.purchase, int(periodNo-1))
		pEnd := AddYears(e.purchase, int(periodNo))
		rateBps, _, _, _ := resolvePeriodRate(lot, periodNo, pStart, cpiMap, overrides)
		if rateBps == nil {
			e.hasMissingFrom = true
			e.frozenStart = pStart
			e.frozenBase = baseExact
			break
		}
		rateDec := bpsDecimal(*rateBps)
		pDays := daysBetween(pStart, pEnd)
		e.periods = append(e.periods, lightPeriod{
			start: pStart, end: pEnd,
			rateDec: rateDec, startBase: baseExact,
			dailyRate: baseExact.Mul(rateDec),
			daysDec:   decimal.NewFromInt(pDays),
		})
		baseExact = baseExact.Mul(decOne.Add(rateDec))
	}
	if e.hasMissingFrom {
		e.finalBase = e.frozenBase
	} else {
		e.finalBase = baseExact
	}
	return e
}

func (e *BondLotEvaluator) remainingOn(asOf time.Time) int64 {
	if e.quantityOver != nil {
		if *e.quantityOver < 0 {
			return 0
		}
		return *e.quantityOver
	}
	if asOf.Before(e.purchase) {
		return 0
	}
	var redeemed int64
	for i, d := range e.redemptionDates {
		if !d.After(asOf) {
			redeemed += e.redemptionQtys[i]
		}
	}
	remaining := e.lot.Quantity - redeemed
	if remaining < 0 {
		return 0
	}
	return remaining
}

// Valuate returns the light valuation at valuationDate. It is safe to call
// repeatedly; the evaluator holds no per-call mutable state.
func (e *BondLotEvaluator) Valuate(valuationDate time.Time) BondLightValuation {
	valuationDate = dateOnly(valuationDate)
	remaining := e.remainingOn(valuationDate)
	cappedDate := minTime(maxTime(valuationDate, e.purchase), e.matDate)

	var unpaidPerBond int64
	hasMissing := false
	frozen := false
	if e.lot.SeriesType == SeriesOTS {
		unpaidPerBond = RoundHalfUpMinor(e.otsNominalTimes.Mul(otsYearFraction(e.purchase, cappedDate)))
	} else if e.hasMissingFrom && cappedDate.After(e.frozenStart) {
		frozen = true
		hasMissing = true
		unpaidPerBond = RoundHalfUpMinor(e.frozenBase) - NominalMinor
	} else {
		finalPerBond := e.finalBase
		for _, p := range e.periods {
			if !cappedDate.Before(p.end) {
				continue // completed: base already compounded in schedule
			}
			if !cappedDate.After(p.start) {
				finalPerBond = p.startBase
			} else {
				elapsed := daysBetween(p.start, cappedDate)
				accruedExact := p.dailyRate.Mul(decimal.NewFromInt(elapsed)).Div(p.daysDec)
				finalPerBond = p.startBase.Add(accruedExact)
			}
			break
		}
		unpaidPerBond = RoundHalfUpMinor(finalPerBond) - NominalMinor
	}
	isMatured := !frozen && !valuationDate.Before(e.matDate)
	figures := computeNetForQuantity(e.lot, remaining, unpaidPerBond, isMatured)
	_, earlyNet := computeBelkaAndEarlyNet(e.lot.SeriesType, e.wrapper, figures, isMatured)
	return BondLightValuation{
		RemainingQuantity:            remaining,
		CostBasisMinor:               figures.costBasis,
		EarlyRedemptionNetValueMinor: earlyNet,
		HasMissingCPI:                hasMissing,
		IsMatured:                    isMatured,
	}
}

func valuateBondLot(lot BondLot, valuationDate time.Time, opts ValuateOptions) BondValuation {
	cpiMap := opts.CPIMonthly
	if cpiMap == nil {
		cpiMap = map[string]int64{}
	}
	overrides := opts.PeriodRateOverrides
	if overrides == nil {
		overrides = map[int64]int64{}
	}
	purchase := dateOnly(lot.PurchaseDate)
	valuationDate = dateOnly(valuationDate)
	matDate := MaturityDateFor(lot.SeriesType, purchase)
	redeemedQty, remainingQty := remainingQuantityOn(lot, valuationDate, opts.QuantityOverride)
	cappedDate := minTime(maxTime(valuationDate, purchase), matDate)

	periodsOut := []PeriodBreakdown{}
	addPeriod := func(p PeriodBreakdown) {
		if !opts.OmitPeriodBreakdown {
			periodsOut = append(periodsOut, p)
		}
	}
	missingCPI := []MissingCPIPeriod{}
	var currentPeriodAccrued int64
	var unpaidPerBond int64
	effectiveValDate := cappedDate
	frozen := false

	if lot.SeriesType == SeriesOTS {
		periodDays := daysBetween(purchase, matDate)
		rateBps, rateSource, reqYM, cpiYoy := resolvePeriodRate(lot, 1, purchase, cpiMap, overrides)
		rate := derefOr(rateBps, 0)
		elapsed := daysBetween(purchase, cappedDate)
		yearFrac := otsYearFraction(purchase, cappedDate)
		accrued := RoundHalfUpMinor(decimal.NewFromInt(NominalMinor).Mul(bpsDecimal(rate)).Mul(yearFrac))
		currentPeriodAccrued = accrued
		unpaidPerBond = accrued
		status := StatusInProgress
		if valuationDate.Before(purchase) {
			status = StatusFuture
		} else if !cappedDate.Before(matDate) {
			status = StatusCompleted
		}
		addPeriod(PeriodBreakdown{
			PeriodNo: 1, StartDate: purchase, EndDate: matDate,
			PeriodDays: periodDays, ElapsedDays: elapsed,
			RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
			StartingBaseMinor: NominalMinor, AccruedInterestMinor: accrued,
			EndingBaseMinor: NominalMinor + accrued, Status: status,
		})
	} else {
		numPeriods := int64(10)
		if lot.SeriesType == SeriesTOS {
			numPeriods = 3
		}
		baseExact := decimal.NewFromInt(NominalMinor)
		var inProgressEndExact *decimal.Decimal

		for periodNo := int64(1); periodNo <= numPeriods; periodNo++ {
			pStart := AddYears(purchase, int(periodNo-1))
			pEnd := AddYears(purchase, int(periodNo))
			pDays := daysBetween(pStart, pEnd)
			rateBps, rateSource, reqYM, cpiYoy := resolvePeriodRate(lot, periodNo, pStart, cpiMap, overrides)
			startBaseRounded := RoundHalfUpMinor(baseExact)

			if frozen {
				status := StatusFuture
				if rateBps == nil {
					status = StatusMissingCPI
				}
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: 0,
					RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: 0,
					EndingBaseMinor: startBaseRounded, Status: status,
				})
				if cappedDate.After(pStart) && rateBps == nil && reqYM != nil {
					missingCPI = append(missingCPI, MissingCPIPeriod{PeriodNo: periodNo, PeriodStart: pStart, RequiredYearMonth: *reqYM})
				}
				continue
			}

			if !cappedDate.After(pStart) {
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: 0,
					RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: 0,
					EndingBaseMinor: startBaseRounded, Status: StatusFuture,
				})
				continue
			}

			if rateBps == nil {
				frozen = true
				effectiveValDate = pStart
				if reqYM != nil {
					missingCPI = append(missingCPI, MissingCPIPeriod{PeriodNo: periodNo, PeriodStart: pStart, RequiredYearMonth: *reqYM})
				}
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: 0,
					RateBps: nil, RateSource: RateMissing, RequiredCPIYearMonth: reqYM, CPIYoyBps: nil,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: 0,
					EndingBaseMinor: startBaseRounded, Status: StatusMissingCPI,
				})
				continue
			}

			rateDec := bpsDecimal(*rateBps)
			if !cappedDate.Before(pEnd) {
				endBaseExact := baseExact.Mul(decOne.Add(rateDec))
				endBaseRounded := RoundHalfUpMinor(endBaseExact)
				interest := endBaseRounded - startBaseRounded
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: pDays,
					RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: interest,
					EndingBaseMinor: endBaseRounded, Status: StatusCompleted,
				})
				baseExact = endBaseExact
				currentPeriodAccrued = interest
			} else {
				elapsed := daysBetween(pStart, cappedDate)
				accruedExact := baseExact.Mul(rateDec).Mul(decimal.NewFromInt(elapsed)).Div(decimal.NewFromInt(pDays))
				endBaseExact := baseExact.Add(accruedExact)
				endBaseRounded := RoundHalfUpMinor(endBaseExact)
				interest := endBaseRounded - startBaseRounded
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: elapsed,
					RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: interest,
					EndingBaseMinor: endBaseRounded, Status: StatusInProgress,
				})
				e := endBaseExact
				inProgressEndExact = &e
				currentPeriodAccrued = interest
			}
		}

		finalPerBond := baseExact
		if inProgressEndExact != nil {
			finalPerBond = *inProgressEndExact
		}
		unpaidPerBond = RoundHalfUpMinor(finalPerBond) - NominalMinor
	}

	isMatured := !frozen && !valuationDate.Before(matDate)
	figures := computeNetForQuantity(lot, remainingQty, unpaidPerBond, isMatured)
	belka, earlyNet := computeBelkaAndEarlyNet(lot.SeriesType, taxWrapper(lot), figures, isMatured)

	var projected *int64
	if opts.IncludeMaturityProjection {
		if remainingQty == 0 {
			z := int64(0)
			projected = &z
		} else if isMatured {
			v := earlyNet
			projected = &v
		} else {
			matVal := valuateBondLot(lot, matDate, ValuateOptions{
				CPIMonthly: cpiMap, PeriodRateOverrides: overrides,
				QuantityOverride: &remainingQty, IncludeMaturityProjection: false,
			})
			if !matVal.HasMissingCPI {
				v := matVal.EarlyRedemptionNetValueMinor
				projected = &v
			}
		}
	}

	return BondValuation{
		ValuationDate: valuationDate, EffectiveValuationDate: effectiveValDate,
		MaturityDate: matDate, IsMatured: isMatured,
		InitialQuantity: lot.Quantity, RedeemedQuantity: redeemedQty, RemainingQuantity: remainingQty,
		CostBasisMinor: figures.costBasis, NominalValueMinor: figures.nominal,
		CurrentPeriodAccruedPerBondMinor: currentPeriodAccrued,
		UnpaidInterestPerBondMinor:       unpaidPerBond,
		GrossAccruedInterestMinor:        figures.grossAccrued,
		GrossValueMinor:                  figures.grossValue,
		EffectiveFeePerBondMinor:         figures.feePerBond,
		EffectiveFeeMinor:                figures.effectiveFee,
		ForfeitedInterestMinor:           figures.forfeited,
		RolloverDiscountMinor:            figures.rollover,
		TaxBaseMinor:                     figures.taxBase,
		BelkaTaxMinor:                    belka,
		EarlyRedemptionNetValueMinor:     earlyNet,
		NetProfitMinor:                   earlyNet - figures.costBasis,
		GrossProfitMinor:                 figures.grossValue - figures.costBasis,
		ProjectedMaturityNetValueMinor:   projected,
		HasMissingCPI:                    len(missingCPI) > 0,
		MissingCPIPeriods:                missingCPI,
		Periods:                          periodsOut,
	}
}

// bondSeriesRange clamps [startDate, endDate] to [purchase, maturity].
func bondSeriesRange(lot BondLot, startDate, endDate time.Time) (purchase, matDate, seriesStart, seriesEnd time.Time, ok bool) {
	purchase = dateOnly(lot.PurchaseDate)
	matDate = MaturityDateFor(lot.SeriesType, purchase)
	seriesStart = purchase
	if !startDate.IsZero() {
		seriesStart = maxTime(dateOnly(startDate), purchase)
	}
	seriesEnd = matDate
	if !endDate.IsZero() {
		seriesEnd = minTime(dateOnly(endDate), matDate)
	}
	return purchase, matDate, seriesStart, seriesEnd, !seriesEnd.Before(seriesStart)
}

// redemptionWalker yields the remaining quantity for monotonically
// increasing dates without rescanning (and re-dateOnly-ing) the lot's
// redemptions every day. Events are a date-sorted copy, so the result
// is identical to remainingQuantityOn for dates >= purchase.
type redemptionWalker struct {
	events   []redemptionEvent
	idx      int
	redeemed int64 // cumulative redeemed quantity consumed so far
}

type redemptionEvent struct {
	date time.Time
	cum  int64 // cumulative redeemed quantity up to and including this event
}

func newRedemptionWalker(lot BondLot) redemptionWalker {
	if len(lot.Redemptions) == 0 {
		return redemptionWalker{}
	}
	events := make([]redemptionEvent, len(lot.Redemptions))
	for i, r := range lot.Redemptions {
		events[i] = redemptionEvent{date: dateOnly(r.RedemptionDate), cum: r.Quantity}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].date.Before(events[j].date) })
	var cum int64
	for i := range events {
		cum += events[i].cum
		events[i].cum = cum
	}
	return redemptionWalker{events: events}
}

func (w *redemptionWalker) remainingAt(lot BondLot, asOf time.Time) int64 {
	for w.idx < len(w.events) && !w.events[w.idx].date.After(asOf) {
		w.redeemed = w.events[w.idx].cum
		w.idx++
	}
	remaining := lot.Quantity - w.redeemed
	if remaining < 0 {
		return 0
	}
	return remaining
}

// GenerateBondSeries generates a daily valuation series. Zero start/end mean
// purchase date / maturity date respectively.
func GenerateBondSeries(lot BondLot, startDate, endDate time.Time, cpiMonthly map[string]int64, periodRateOverrides map[int64]int64) []BondSeriesPoint {
	_, _, seriesStart, seriesEnd, ok := bondSeriesRange(lot, startDate, endDate)
	if !ok {
		return []BondSeriesPoint{}
	}
	points := make([]BondSeriesPoint, 0, daysBetween(seriesStart, seriesEnd)+1)
	forEachBondSeriesPoint(lot, startDate, endDate, cpiMonthly, periodRateOverrides, func(pt BondSeriesPoint) {
		points = append(points, pt)
	})
	return points
}

// forEachBondSeriesPoint emits the same daily points as GenerateBondSeries
// without materializing the slice, so portfolio aggregation can accumulate
// on the fly. Per-period values that only depend on the schedule
// (base*rate, rounded bases, period length) are precomputed once; the
// per-day decimal operations keep the exact operand order of the original
// loop, preserving numerical parity.
func forEachBondSeriesPoint(lot BondLot, startDate, endDate time.Time, cpiMonthly map[string]int64, periodRateOverrides map[int64]int64, emit func(BondSeriesPoint)) {
	if cpiMonthly == nil {
		cpiMonthly = map[string]int64{}
	}
	if periodRateOverrides == nil {
		periodRateOverrides = map[int64]int64{}
	}
	purchase, matDate, seriesStart, seriesEnd, ok := bondSeriesRange(lot, startDate, endDate)
	if !ok {
		return
	}
	walker := newRedemptionWalker(lot)
	wrapper := taxWrapper(lot)

	if lot.SeriesType == SeriesOTS {
		rateBps, _, _, _ := resolvePeriodRate(lot, 1, purchase, cpiMonthly, periodRateOverrides)
		nominalTimesRate := decimal.NewFromInt(NominalMinor).Mul(bpsDecimal(derefOr(rateBps, 0)))
		for current := seriesStart; !current.After(seriesEnd); current = current.AddDate(0, 0, 1) {
			remQty := walker.remainingAt(lot, current)
			unpaid := RoundHalfUpMinor(nominalTimesRate.Mul(otsYearFraction(purchase, current)))
			isMat := !current.Before(matDate)
			f := computeNetForQuantity(lot, remQty, unpaid, isMat)
			_, netVal := computeBelkaAndEarlyNet(SeriesOTS, wrapper, f, isMat)
			emit(BondSeriesPoint{
				Date: current, RemainingQuantity: remQty, CostBasisMinor: f.costBasis,
				GrossValueMinor: f.grossValue, EarlyRedemptionNetValueMinor: netVal,
				NetProfitMinor: netVal - f.costBasis, GrossProfitMinor: f.grossValue - f.costBasis,
			})
		}
		return
	}

	numPeriods := 10
	if lot.SeriesType == SeriesTOS {
		numPeriods = 3
	}
	type sched struct {
		start, end       time.Time
		baseExact        decimal.Decimal
		baseRoundedMinor int64
		dailyRate        decimal.Decimal // baseExact * rate
		daysDec          decimal.Decimal
		nextRoundedMinor int64 // RoundHalfUpMinor(baseExact * (1+rate))
		hasRate          bool
	}
	schedule := make([]sched, 0, numPeriods)
	baseExact := decimal.NewFromInt(NominalMinor)
	for periodNo := 1; periodNo <= numPeriods; periodNo++ {
		pStart := AddYears(purchase, periodNo-1)
		pEnd := AddYears(purchase, periodNo)
		pDays := daysBetween(pStart, pEnd)
		rateBps, _, _, _ := resolvePeriodRate(lot, int64(periodNo), pStart, cpiMonthly, periodRateOverrides)
		if rateBps == nil {
			schedule = append(schedule, sched{
				start: pStart, end: pEnd, baseExact: baseExact,
				baseRoundedMinor: RoundHalfUpMinor(baseExact),
				daysDec:          decimal.NewFromInt(pDays),
			})
			break
		}
		rd := bpsDecimal(*rateBps)
		nextBase := baseExact.Mul(decOne.Add(rd))
		schedule = append(schedule, sched{
			start: pStart, end: pEnd, baseExact: baseExact,
			baseRoundedMinor: RoundHalfUpMinor(baseExact),
			dailyRate:        baseExact.Mul(rd),
			daysDec:          decimal.NewFromInt(pDays),
			nextRoundedMinor: RoundHalfUpMinor(nextBase),
			hasRate:          true,
		})
		baseExact = nextBase
	}
	allKnown := len(schedule) == numPeriods && schedule[len(schedule)-1].hasRate
	finalRoundedMinor := RoundHalfUpMinor(baseExact)

	periodIdx := 0
	for current := seriesStart; !current.After(seriesEnd); current = current.AddDate(0, 0, 1) {
		remQty := walker.remainingAt(lot, current)
		for periodIdx+1 < len(schedule) && !current.Before(schedule[periodIdx].end) {
			periodIdx++
		}
		p := schedule[periodIdx]
		var unpaid int64
		isMat := false
		if !p.hasRate {
			unpaid = p.baseRoundedMinor - NominalMinor
		} else if !current.Before(p.end) && allKnown && periodIdx == numPeriods-1 {
			unpaid = finalRoundedMinor - NominalMinor
			isMat = true
		} else if !current.Before(p.end) {
			unpaid = p.nextRoundedMinor - NominalMinor
		} else if elapsed := daysBetween(p.start, current); elapsed <= 0 {
			unpaid = p.baseRoundedMinor - NominalMinor
		} else {
			accruedExact := p.dailyRate.Mul(decimal.NewFromInt(elapsed)).Div(p.daysDec)
			unpaid = RoundHalfUpMinor(p.baseExact.Add(accruedExact)) - NominalMinor
		}
		f := computeNetForQuantity(lot, remQty, unpaid, isMat)
		netVal := f.nominal + (f.grossAccrued - f.effectiveFee) - ComputeBelkaTaxMinor(f.taxBase, wrapper)
		emit(BondSeriesPoint{
			Date: current, RemainingQuantity: remQty, CostBasisMinor: f.costBasis,
			GrossValueMinor: f.grossValue, EarlyRedemptionNetValueMinor: netVal,
			NetProfitMinor: netVal - f.costBasis, GrossProfitMinor: f.grossValue - f.costBasis,
		})
	}
}

// GeneratePortfolioBondSeries aggregates daily series across lots up to endDate.
// Accumulation is indexed by day offset from the earliest eligible purchase
// (pre-sized slices) and lot points are streamed via forEachBondSeriesPoint,
// avoiding the per-date map + pointer accumulators and the materialized
// per-lot series slices of the previous implementation. Output is identical:
// dates are emitted in ascending order for every day at least one lot
// contributed to (including the post-maturity carry-forward below).
func GeneratePortfolioBondSeries(lots []BondLot, endDate time.Time, cpiMonthly map[string]int64, periodRateOverridesByLot map[int64]map[int64]int64) []BondSeriesPoint {
	endDate = dateOnly(endDate)
	eligible := make([]BondLot, 0, len(lots))
	earliest := endDate
	for _, lot := range lots {
		purchase := dateOnly(lot.PurchaseDate)
		if !purchase.After(endDate) {
			eligible = append(eligible, lot)
			if purchase.Before(earliest) {
				earliest = purchase
			}
		}
	}
	if len(eligible) == 0 {
		return []BondSeriesPoint{}
	}
	if cpiMonthly == nil {
		cpiMonthly = map[string]int64{}
	}
	if periodRateOverridesByLot == nil {
		periodRateOverridesByLot = map[int64]map[int64]int64{}
	}

	type acc struct{ qty, cost, gross, net int64 }
	nDays := int(daysBetween(earliest, endDate)) + 1
	totals := make([]acc, nDays)
	present := make([]bool, nDays)
	add := func(d time.Time, qty, cost, gross, net int64) {
		off := int(daysBetween(earliest, d))
		if off < 0 || off >= nDays {
			return
		}
		if !present[off] {
			totals[off] = acc{qty, cost, gross, net}
			present[off] = true
			return
		}
		a := &totals[off]
		a.qty += qty
		a.cost += cost
		a.gross += gross
		a.net += net
	}

	for _, lot := range eligible {
		var lotOverrides map[int64]int64
		if lot.ID != 0 {
			lotOverrides = periodRateOverridesByLot[lot.ID]
		}
		var lastPt BondSeriesPoint
		hasLast := false
		forEachBondSeriesPoint(lot, lot.PurchaseDate, endDate, cpiMonthly, lotOverrides, func(pt BondSeriesPoint) {
			lastPt = pt
			hasLast = true
			add(pt.Date, pt.RemainingQuantity, pt.CostBasisMinor, pt.GrossValueMinor, pt.EarlyRedemptionNetValueMinor)
		})
		if hasLast && lastPt.Date.Before(endDate) {
			hasPost := false
			for _, r := range lot.Redemptions {
				if dateOnly(r.RedemptionDate).After(lastPt.Date) {
					hasPost = true
					break
				}
			}
			cachedQty := lastPt.RemainingQuantity
			cached := acc{lastPt.RemainingQuantity, lastPt.CostBasisMinor, lastPt.GrossValueMinor, lastPt.EarlyRedemptionNetValueMinor}
			for current := lastPt.Date.AddDate(0, 0, 1); !current.After(endDate); current = current.AddDate(0, 0, 1) {
				if hasPost {
					_, curQty := remainingQuantityOn(lot, current, nil)
					if curQty != cachedQty {
						val := ValuateBondLotWithOptions(lot, current, ValuateOptions{
							CPIMonthly: cpiMonthly, PeriodRateOverrides: lotOverrides,
						})
						cachedQty = val.RemainingQuantity
						cached = acc{val.RemainingQuantity, val.CostBasisMinor, val.GrossValueMinor, val.EarlyRedemptionNetValueMinor}
					}
				}
				if cachedQty > 0 {
					add(current, cached.qty, cached.cost, cached.gross, cached.net)
				}
			}
		}
	}

	result := make([]BondSeriesPoint, 0, nDays)
	for off := 0; off < nDays; off++ {
		if !present[off] {
			continue
		}
		a := totals[off]
		result = append(result, BondSeriesPoint{
			Date: earliest.AddDate(0, 0, off), RemainingQuantity: a.qty, CostBasisMinor: a.cost,
			GrossValueMinor: a.gross, EarlyRedemptionNetValueMinor: a.net,
			NetProfitMinor: a.net - a.cost, GrossProfitMinor: a.gross - a.cost,
		})
	}
	return result
}

func daysBetween(start, end time.Time) int64 {
	return int64(dateOnly(end).Sub(dateOnly(start)).Hours() / 24)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func derefOr(p *int64, def int64) int64 {
	if p == nil {
		return def
	}
	return *p
}
