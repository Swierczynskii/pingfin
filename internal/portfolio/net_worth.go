package portfolio

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
)

type AssetCategory string

const (
	CategoryInvestments AssetCategory = "INVESTMENTS"
	CategoryBonds       AssetCategory = "BONDS"
	CategoryCash        AssetCategory = "CASH"
)

type categoryMeta struct {
	label      string
	href       string
	colorToken string
}

var categoryMetaByID = map[AssetCategory]categoryMeta{
	CategoryInvestments: {"Investments", "/investments", "--color-series-indigo"},
	CategoryBonds:       {"Treasury Bonds", "/bonds", "--color-series-plum"},
	CategoryCash:        {"Cash & Deposits", "/cash-balances", "--color-series-ochre"},
}

var categoryOrder = []AssetCategory{CategoryInvestments, CategoryBonds, CategoryCash}

type NetWorthCategoryBreakdown struct {
	Category   AssetCategory   `json:"category"`
	Label      string          `json:"label"`
	Value      decimal.Decimal `json:"value"`
	WeightPct  decimal.Decimal `json:"weight_pct"`
	Count      int             `json:"count"`
	Href       string          `json:"href"`
	ColorToken string          `json:"color_token"`
}

type TreemapTile struct {
	ID            string           `json:"id"`
	Label         string           `json:"label"`
	Subtitle      string           `json:"subtitle"`
	Category      AssetCategory    `json:"category"`
	CategoryLabel string           `json:"category_label"`
	Value         decimal.Decimal  `json:"value"`
	WeightPct     decimal.Decimal  `json:"weight_pct"`
	Href          string           `json:"href"`
	ColorToken    string           `json:"color_token"`
	PaletteIndex  int              `json:"palette_index"`
	Change1MPct   *decimal.Decimal `json:"change_1m_pct"`
	HeatmapTier   string           `json:"heatmap_tier"`
	X             float64          `json:"x"`
	Y             float64          `json:"y"`
	Width         float64          `json:"width"`
	Height        float64          `json:"height"`
	GroupedCount  int              `json:"grouped_count"`
	LotCount      int              `json:"lot_count"`
}

type DonutSlice struct {
	ID            string          `json:"id"`
	Label         string          `json:"label"`
	Subtitle      string          `json:"subtitle"`
	Category      AssetCategory   `json:"category"`
	CategoryLabel string          `json:"category_label"`
	Value         decimal.Decimal `json:"value"`
	WeightPct     decimal.Decimal `json:"weight_pct"`
	Href          string          `json:"href"`
	ColorToken    string          `json:"color_token"`
	PathD         string          `json:"path_d"`
	StartAngleDeg float64         `json:"start_angle_deg"`
	EndAngleDeg   float64         `json:"end_angle_deg"`
	GroupedCount  int             `json:"grouped_count"`
	LotCount      int             `json:"lot_count"`
}

type AllocationSlice struct {
	ID            string          `json:"id"`
	Label         string          `json:"label"`
	Value         decimal.Decimal `json:"value"`
	WeightPct     decimal.Decimal `json:"weight_pct"`
	Href          string          `json:"href"`
	ColorToken    string          `json:"color_token"`
	PathD         string          `json:"path_d"`
	StartAngleDeg float64         `json:"start_angle_deg"`
	EndAngleDeg   float64         `json:"end_angle_deg"`
}

type FreshnessInfo struct {
	LatestMarketPriceDate *time.Time `json:"latest_market_price_date"`
	LatestFXRateDate      *time.Time `json:"latest_fx_rate_date"`
	LatestETLFinishedAt   *string    `json:"latest_etl_finished_at"`
	LatestETLStatus       *string    `json:"latest_etl_status"`
	LatestETLJobType      *string    `json:"latest_etl_job_type"`
	MissingCPILotsCount   int        `json:"missing_cpi_lots_count"`
	MissingFXCurrencies   []string   `json:"missing_fx_currencies"`
}

type NetWorthHistoryPoint struct {
	Date        time.Time        `json:"date"`
	Total       decimal.Decimal  `json:"total"`
	Cash        decimal.Decimal  `json:"cash"`
	Investments decimal.Decimal  `json:"investments"`
	Bonds       decimal.Decimal  `json:"bonds"`
	CostBasis   decimal.Decimal  `json:"cost_basis"`
	TwrPct      *decimal.Decimal `json:"twr_pct,omitempty"`
}

type NetWorthSnapshot struct {
	AsOfDate           time.Time                   `json:"as_of_date"`
	ReportingCurrency  ReportingCurrency           `json:"reporting_currency"`
	TotalNetWorth      decimal.Decimal             `json:"total_net_worth"`
	CashTotal          decimal.Decimal             `json:"cash_total"`
	InvestmentsTotal   decimal.Decimal             `json:"investments_total"`
	BondsTotal         decimal.Decimal             `json:"bonds_total"`
	DeltaAmount        *decimal.Decimal            `json:"delta_amount"`
	DeltaPct           *decimal.Decimal            `json:"delta_pct"`
	DeltaReferenceDate *time.Time                  `json:"delta_reference_date"`
	TWR                *decimal.Decimal            `json:"twr"`
	CAGR               *decimal.Decimal            `json:"cagr"`
	Categories         []NetWorthCategoryBreakdown `json:"categories"`
	PillarBreakdown    []AllocationSlice           `json:"pillar_breakdown"`
	CurrencyBreakdown  []AllocationSlice           `json:"currency_breakdown"`
	WrapperBreakdown   []AllocationSlice           `json:"wrapper_breakdown"`
	TreemapTiles       []TreemapTile               `json:"treemap_tiles"`
	DonutSlices        []DonutSlice                `json:"donut_slices"`
	Freshness          FreshnessInfo               `json:"freshness"`
	HasData            bool                        `json:"has_data"`
	DBAvailable        bool                        `json:"db_available"`
}

type NetWorthOptions struct {
	ReportingCurrency string
	AsOfDate          *time.Time
	Now               func() time.Time
}

func LoadCPIMonthlyMap(ctx context.Context, q *sqlcdb.Queries) (map[string]int64, error) {
	if q == nil {
		return map[string]int64{}, nil
	}
	rows, err := q.ListCpiMonthlyAsc(ctx)
	if err != nil {
		return nil, fmt.Errorf("list cpi monthly: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.YearMonth] = r.YoyBps
	}
	return out, nil
}

func ComputeNetWorthHistory(ctx context.Context, q *sqlcdb.Queries, opts NetWorthOptions) ([]NetWorthHistoryPoint, error) {
	if q == nil {
		return []NetWorthHistoryPoint{}, nil
	}
	now := resolveNow(opts.Now)
	asOf := normalizeAsOfAt(opts.AsOfDate, now)
	currency := normalizeReportingCurrency(opts.ReportingCurrency)
	d, err := loadReportData(ctx, q, asOf, now, nil, "ALL")
	if err != nil {
		return nil, err
	}
	data, err := loadNetWorthDataShared(ctx, q, asOf, currency, d)
	if err != nil {
		return nil, err
	}
	_, invPoints, err := computeReportFromData(ctx, q, d, ReportOptions{ReportingCurrency: string(currency), AsOfDate: opts.AsOfDate, Now: opts.Now})
	if err != nil {
		return nil, err
	}
	return data.buildHistoryWith(invPoints), nil
}

func ComputeNetWorthSnapshot(ctx context.Context, q *sqlcdb.Queries, opts NetWorthOptions) (*NetWorthSnapshot, error) {
	snap, _, err := ComputeNetWorthSnapshotAndHistory(ctx, q, opts)
	return snap, err
}

func ComputeNetWorthSnapshotAndHistory(ctx context.Context, q *sqlcdb.Queries, opts NetWorthOptions) (*NetWorthSnapshot, []NetWorthHistoryPoint, error) {
	snap, hist, _, _, err := ComputeNetWorthSnapshotAndHistoryReport(ctx, q, opts, nil, nil)
	return snap, hist, err
}
