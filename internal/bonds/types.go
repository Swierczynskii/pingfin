package bonds

import (
	"time"
)

type SeriesType string

const (
	SeriesEDO SeriesType = "EDO"
	SeriesTOS SeriesType = "TOS"
	SeriesOTS SeriesType = "OTS"
)

type TaxWrapper string

const (
	TaxStandard TaxWrapper = "STANDARD"
	TaxIKE      TaxWrapper = "IKE"
	TaxIKZE     TaxWrapper = "IKZE"
	TaxOKI      TaxWrapper = "OKI"
)

type RedemptionType string

const (
	RedemptionEarly    RedemptionType = "EARLY"
	RedemptionMaturity RedemptionType = "MATURITY"
)

type RateSource string

const (
	RateFixed    RateSource = "FIXED"
	RateCPI      RateSource = "CPI"
	RateOverride RateSource = "OVERRIDE"
	RateMissing  RateSource = "MISSING"
)

type PeriodStatus string

const (
	StatusCompleted  PeriodStatus = "COMPLETED"
	StatusInProgress PeriodStatus = "IN_PROGRESS"
	StatusFuture     PeriodStatus = "FUTURE"
	StatusMissingCPI PeriodStatus = "MISSING_CPI"
)

const (
	NominalMinor int64 = 10_000
)

var EarlyFeeCutoffDate = Date(2024, 9, 1)

var MFPreliminaryJanCPIBps = map[string]int64{
	"2020-01": 440,
	"2021-01": 270,
	"2022-01": 920,
	"2023-01": 1720,
	"2024-01": 390,
	"2025-01": 530,
	"2026-01": 220,
}

type BondRedemption struct {
	ID             int64          `json:"id,omitempty"`
	LotID          int64          `json:"lot_id,omitempty"`
	RedemptionDate time.Time      `json:"redemption_date"`
	RedemptionType RedemptionType `json:"redemption_type"`
	Quantity       int64          `json:"quantity"`
	PayoutNetMinor *int64         `json:"payout_net_minor"`
	Notes          string         `json:"notes"`
}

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

type MissingCPIPeriod struct {
	PeriodNo          int64     `json:"period_no"`
	PeriodStart       time.Time `json:"period_start"`
	RequiredYearMonth string    `json:"required_year_month"`
}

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

type BondSeriesPoint struct {
	Date                         time.Time `json:"date"`
	RemainingQuantity            int64     `json:"remaining_quantity"`
	CostBasisMinor               int64     `json:"cost_basis_minor"`
	GrossValueMinor              int64     `json:"gross_value_minor"`
	EarlyRedemptionNetValueMinor int64     `json:"early_redemption_net_value_minor"`
	NetProfitMinor               int64     `json:"net_profit_minor"`
	GrossProfitMinor             int64     `json:"gross_profit_minor"`
}

type CPIMonthlyRow struct {
	YearMonth string
	YoyBps    int64
	Notes     string
}

type ValuateOptions struct {
	CPIMonthly                map[string]int64
	PeriodRateOverrides       map[int64]int64
	QuantityOverride          *int64
	IncludeMaturityProjection bool
	OmitPeriodBreakdown       bool
}

type BondLightValuation struct {
	RemainingQuantity            int64
	CostBasisMinor               int64
	EarlyRedemptionNetValueMinor int64
	HasMissingCPI                bool
	IsMatured                    bool
}
