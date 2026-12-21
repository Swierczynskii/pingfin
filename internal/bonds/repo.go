package bonds

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"pingfin/internal/db/sqlcdb"
)

// BondPurchaseInput is the payload for create/update of a bond purchase lot.
type BondPurchaseInput struct {
	AccountID               *int64
	EmissionCode            string
	SeriesType              SeriesType
	PurchaseDate            time.Time
	Quantity                int64
	PurchasePriceMinor      int64
	TaxWrapper              TaxWrapper
	FirstPeriodRateBps      int64
	MarginBps               int64
	EarlyRedemptionFeeMinor int64
	Notes                   string
}

// BondRedemptionInput is the payload for recording a redemption.
type BondRedemptionInput struct {
	LotID          int64
	RedemptionDate time.Time
	RedemptionType RedemptionType
	Quantity       int64
	PayoutNetMinor *int64
	Notes          string
}

// CPIMonthlyRecord is a monthly y/y CPI record.
type CPIMonthlyRecord struct {
	YearMonth string
	YoyBps    int64
	Notes     string
	CreatedAt string
	UpdatedAt string
}

func parseDate(s string) (time.Time, error) {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}, err
	}
	return Date(t.Year(), t.Month(), t.Day()), nil
}

func formatDate(t time.Time) string {
	return dateOnly(t).Format("2006-01-02")
}

func nullInt64(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}

func nullInt64Ptr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func rowToRedemption(r sqlcdb.BondRedemption) (BondRedemption, error) {
	d, err := parseDate(r.RedemptionDate)
	if err != nil {
		return BondRedemption{}, err
	}
	return BondRedemption{
		ID: r.ID, LotID: r.LotID, RedemptionDate: d,
		RedemptionType: RedemptionType(r.RedemptionType), Quantity: r.Quantity,
		PayoutNetMinor: nullInt64Ptr(r.PayoutNetMinor), Notes: r.Notes,
	}, nil
}

func rowToLot(r sqlcdb.BondPurchase, redemptions []BondRedemption) (BondLot, error) {
	d, err := parseDate(r.PurchaseDate)
	if err != nil {
		return BondLot{}, err
	}
	if redemptions == nil {
		redemptions = []BondRedemption{}
	}
	return BondLot{
		ID: r.ID, AccountID: nullInt64Ptr(r.AccountID), EmissionCode: r.EmissionCode,
		SeriesType: SeriesType(r.SeriesType), PurchaseDate: d, Quantity: r.Quantity,
		PurchasePriceMinor: r.PurchasePriceMinor, TaxWrapper: TaxWrapper(r.TaxWrapper),
		FirstPeriodRateBps: r.FirstPeriodRateBps, MarginBps: r.MarginBps,
		EarlyRedemptionFeeMinor: r.EarlyRedemptionFeeMinor, Notes: r.Notes,
		Redemptions: redemptions,
	}, nil
}

func rowsAffected(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListBondLots returns all lots with redemptions, purchase_date DESC, id DESC.
func ListBondLots(ctx context.Context, q *sqlcdb.Queries) ([]BondLot, error) {
	redRows, err := q.ListBondRedemptions(ctx)
	if err != nil {
		return nil, err
	}
	byLot := map[int64][]BondRedemption{}
	for _, rr := range redRows {
		red, err := rowToRedemption(rr)
		if err != nil {
			return nil, err
		}
		byLot[rr.LotID] = append(byLot[rr.LotID], red)
	}
	purchaseRows, err := q.ListBondPurchases(ctx)
	if err != nil {
		return nil, err
	}
	lots := make([]BondLot, 0, len(purchaseRows))
	for _, r := range purchaseRows {
		lot, err := rowToLot(r, byLot[r.ID])
		if err != nil {
			return nil, err
		}
		lots = append(lots, lot)
	}
	return lots, nil
}

func loadLotRedemptions(ctx context.Context, q *sqlcdb.Queries, lotID int64) ([]BondRedemption, error) {
	redRows, err := q.ListBondRedemptionsByLot(ctx, lotID)
	if err != nil {
		return nil, err
	}
	reds := make([]BondRedemption, 0, len(redRows))
	for _, rr := range redRows {
		red, err := rowToRedemption(rr)
		if err != nil {
			return nil, err
		}
		reds = append(reds, red)
	}
	return reds, nil
}

func GetBondLot(ctx context.Context, q *sqlcdb.Queries, lotID int64) (*BondLot, error) {
	row, err := q.GetBondPurchase(ctx, lotID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	reds, err := loadLotRedemptions(ctx, q, lotID)
	if err != nil {
		return nil, err
	}
	lot, err := rowToLot(row, reds)
	if err != nil {
		return nil, err
	}
	return &lot, nil
}

func normalizePurchaseInput(data BondPurchaseInput) BondPurchaseInput {
	data.EmissionCode = strings.ToUpper(strings.TrimSpace(data.EmissionCode))
	data.Notes = strings.TrimSpace(data.Notes)
	if data.PurchasePriceMinor == 0 {
		data.PurchasePriceMinor = NominalMinor
	}
	if data.TaxWrapper == "" {
		data.TaxWrapper = TaxStandard
	}
	return data
}

func purchaseParams(data BondPurchaseInput) sqlcdb.CreateBondPurchaseParams {
	return sqlcdb.CreateBondPurchaseParams{
		AccountID: nullInt64(data.AccountID), EmissionCode: data.EmissionCode,
		SeriesType: string(data.SeriesType), PurchaseDate: formatDate(data.PurchaseDate),
		Quantity: data.Quantity, PurchasePriceMinor: data.PurchasePriceMinor,
		TaxWrapper: string(data.TaxWrapper), FirstPeriodRateBps: data.FirstPeriodRateBps,
		MarginBps: data.MarginBps, EarlyRedemptionFeeMinor: data.EarlyRedemptionFeeMinor,
		Notes: data.Notes,
	}
}

// CreateBondPurchase inserts a new lot and returns its id.
func CreateBondPurchase(ctx context.Context, q *sqlcdb.Queries, data BondPurchaseInput) (int64, error) {
	data = normalizePurchaseInput(data)
	row, err := q.CreateBondPurchase(ctx, purchaseParams(data))
	if err != nil {
		return 0, err
	}
	return row.ID, nil
}

// UpdateBondPurchase updates a lot; false when no row matched.
func UpdateBondPurchase(ctx context.Context, q *sqlcdb.Queries, lotID int64, data BondPurchaseInput) (bool, error) {
	data = normalizePurchaseInput(data)
	p := purchaseParams(data)
	res, err := q.UpdateBondPurchase(ctx, sqlcdb.UpdateBondPurchaseParams{
		AccountID: p.AccountID, EmissionCode: p.EmissionCode, SeriesType: p.SeriesType,
		PurchaseDate: p.PurchaseDate, Quantity: p.Quantity, PurchasePriceMinor: p.PurchasePriceMinor,
		TaxWrapper: p.TaxWrapper, FirstPeriodRateBps: p.FirstPeriodRateBps, MarginBps: p.MarginBps,
		EarlyRedemptionFeeMinor: p.EarlyRedemptionFeeMinor, Notes: p.Notes, ID: lotID,
	})
	return rowsAffected(res, err)
}

// DeleteBondPurchase deletes a lot (cascades redemptions and period overrides).
func DeleteBondPurchase(ctx context.Context, q *sqlcdb.Queries, lotID int64) (bool, error) {
	res, err := q.DeleteBondPurchase(ctx, lotID)
	return rowsAffected(res, err)
}

// CreateBondRedemption records a redemption, validating lot existence,
// date >= purchase_date, and quantity <= remaining (Python repo parity).
func CreateBondRedemption(ctx context.Context, q *sqlcdb.Queries, data BondRedemptionInput) (int64, error) {
	lotRow, err := q.GetBondPurchase(ctx, data.LotID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("bond lot %d not found", data.LotID)
	}
	if err != nil {
		return 0, err
	}
	purchaseDate, err := parseDate(lotRow.PurchaseDate)
	if err != nil {
		return 0, err
	}
	redemptionDate := dateOnly(data.RedemptionDate)
	if redemptionDate.Before(purchaseDate) {
		return 0, fmt.Errorf("redemption date cannot be earlier than purchase date")
	}
	redRows, err := q.ListBondRedemptionsByLot(ctx, data.LotID)
	if err != nil {
		return 0, err
	}
	var already int64
	for _, r := range redRows {
		already += r.Quantity
	}
	remaining := lotRow.Quantity - already
	if data.Quantity <= 0 || data.Quantity > remaining {
		return 0, fmt.Errorf("redemption quantity (%d) exceeds remaining quantity (%d)", data.Quantity, remaining)
	}
	row, err := q.CreateBondRedemption(ctx, sqlcdb.CreateBondRedemptionParams{
		LotID: data.LotID, RedemptionDate: formatDate(redemptionDate),
		RedemptionType: string(data.RedemptionType), Quantity: data.Quantity,
		PayoutNetMinor: nullInt64(data.PayoutNetMinor), Notes: strings.TrimSpace(data.Notes),
	})
	if err != nil {
		return 0, err
	}
	return row.ID, nil
}

// DeleteBondRedemption deletes a redemption, returning its lot_id (nil if absent).
func DeleteBondRedemption(ctx context.Context, q *sqlcdb.Queries, redemptionID int64) (*int64, error) {
	row, err := q.GetBondRedemption(ctx, redemptionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := q.DeleteBondRedemption(ctx, redemptionID); err != nil {
		return nil, err
	}
	lotID := row.LotID
	return &lotID, nil
}

// ListBondPeriodRates returns {lot_id: {period_no: rate_bps}}.
func ListBondPeriodRates(ctx context.Context, q *sqlcdb.Queries) (map[int64]map[int64]int64, error) {
	rows, err := q.ListBondPeriodRates(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int64]map[int64]int64{}
	for _, r := range rows {
		if out[r.LotID] == nil {
			out[r.LotID] = map[int64]int64{}
		}
		out[r.LotID][r.PeriodNo] = r.RateBps
	}
	return out, nil
}

// GetBondPeriodRatesByLot returns {period_no: rate_bps} for one lot.
// Named distinctly from the sqlc query to avoid confusion at call sites.
func GetBondPeriodRatesByLot(ctx context.Context, q *sqlcdb.Queries, lotID int64) (map[int64]int64, error) {
	rows, err := q.GetBondPeriodRates(ctx, lotID)
	if err != nil {
		return nil, err
	}
	out := map[int64]int64{}
	for _, r := range rows {
		out[r.PeriodNo] = r.RateBps
	}
	return out, nil
}

// UpsertBondPeriodRate inserts or updates a per-lot period rate override.
func UpsertBondPeriodRate(ctx context.Context, q *sqlcdb.Queries, lotID, periodNo, rateBps int64, notes string) error {
	return q.UpsertBondPeriodRate(ctx, sqlcdb.UpsertBondPeriodRateParams{
		LotID: lotID, PeriodNo: periodNo, RateBps: rateBps, Notes: strings.TrimSpace(notes),
	})
}

// DeleteBondPeriodRate deletes a per-lot period rate override.
func DeleteBondPeriodRate(ctx context.Context, q *sqlcdb.Queries, lotID, periodNo int64) (bool, error) {
	res, err := q.DeleteBondPeriodRate(ctx, sqlcdb.DeleteBondPeriodRateParams{LotID: lotID, PeriodNo: periodNo})
	return rowsAffected(res, err)
}

// ListCPIMonthly returns CPI rows newest first.
func ListCPIMonthly(ctx context.Context, q *sqlcdb.Queries) ([]CPIMonthlyRecord, error) {
	rows, err := q.ListCpiMonthlyDesc(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]CPIMonthlyRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, CPIMonthlyRecord{
			YearMonth: r.YearMonth, YoyBps: r.YoyBps, Notes: r.Notes,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

// GetCPIMap returns the effective {year_month: yoy_bps} map for valuation,
// applying MF preliminary January CPI for GUS-sourced January rows.
func GetCPIMap(ctx context.Context, q *sqlcdb.Queries) (map[string]int64, error) {
	rows, err := q.ListCpiMonthlyAsc(ctx)
	if err != nil {
		return nil, err
	}
	converted := make([]CPIMonthlyRow, 0, len(rows))
	for _, r := range rows {
		converted = append(converted, CPIMonthlyRow{YearMonth: r.YearMonth, YoyBps: r.YoyBps, Notes: r.Notes})
	}
	return BuildBondCPIMap(converted), nil
}

// UpsertCPIMonthly inserts or updates a CPI row.
func UpsertCPIMonthly(ctx context.Context, q *sqlcdb.Queries, yearMonth string, yoyBps int64, notes string) error {
	return q.UpsertCpiMonthly(ctx, sqlcdb.UpsertCpiMonthlyParams{
		YearMonth: strings.TrimSpace(yearMonth), YoyBps: yoyBps, Notes: strings.TrimSpace(notes),
	})
}

// DeleteCPIMonthly deletes a CPI row; false when absent.
func DeleteCPIMonthly(ctx context.Context, q *sqlcdb.Queries, yearMonth string) (bool, error) {
	res, err := q.DeleteCpiMonthly(ctx, strings.TrimSpace(yearMonth))
	return rowsAffected(res, err)
}

// --- pin-pxcg: paged CRUD listings (SQL LIMIT/OFFSET + COUNT) ---

// BondLotPageFilter filters ListBondLotsPage. Status is "" (all),
// "active", or "redeemed" at SQL level; derived statuses (matured,
// cpi_missing) are filtered by the web layer over these rows.
type BondLotPageFilter struct {
	Series  string
	Wrapper string
	Search  string
	Status  string
}

func optArg(s string) interface{} {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return s
}

func clampPerPage(perPage int64) int64 {
	if perPage < 1 {
		return 10
	}
	if perPage > 100 {
		return 100
	}
	return perPage
}

func clampPage(page, perPage, total int64) int64 {
	if page < 1 || total <= 0 {
		return 1
	}
	last := (total + perPage - 1) / perPage
	if page > last {
		return last
	}
	return page
}

func ListBondLotsPage(ctx context.Context, q *sqlcdb.Queries, f BondLotPageFilter, page, perPage int64) ([]BondLot, int64, int64, error) {
	perPage = clampPerPage(perPage)
	status := strings.ToLower(strings.TrimSpace(f.Status))
	sqlStatus := status
	if status != "active" && status != "redeemed" {
		sqlStatus = ""
	}
	carg := sqlcdb.CountBondPurchasesPageParams{
		SeriesType: optArg(strings.ToUpper(strings.TrimSpace(f.Series))),
		TaxWrapper: optArg(strings.ToUpper(strings.TrimSpace(f.Wrapper))),
		SearchTerm: optArg(f.Search), Status: optArg(sqlStatus),
	}
	total, err := q.CountBondPurchasesPage(ctx, carg)
	if err != nil {
		return nil, 0, clampPage(page, perPage, 0), err
	}
	page = clampPage(page, perPage, total)
	rows, err := q.ListBondPurchasesPage(ctx, sqlcdb.ListBondPurchasesPageParams{
		SeriesType: carg.SeriesType, TaxWrapper: carg.TaxWrapper, SearchTerm: carg.SearchTerm,
		Status: carg.Status, Limit: perPage, Offset: (page - 1) * perPage,
	})
	if err != nil {
		return nil, 0, page, err
	}
	lots := make([]BondLot, 0, len(rows))
	for _, r := range rows {
		reds, err := loadLotRedemptions(ctx, q, r.ID)
		if err != nil {
			return nil, 0, page, err
		}
		lot, err := rowToLot(r, reds)
		if err != nil {
			return nil, 0, page, err
		}
		lots = append(lots, lot)
	}
	return lots, total, page, nil
}

func ListBondRedemptionsPage(ctx context.Context, q *sqlcdb.Queries, page, perPage int64) ([]sqlcdb.ListBondRedemptionsPageRow, int64, int64, error) {
	perPage = clampPerPage(perPage)
	total, err := q.CountBondRedemptionsPage(ctx)
	if err != nil {
		return nil, 0, clampPage(page, perPage, 0), err
	}
	page = clampPage(page, perPage, total)
	rows, err := q.ListBondRedemptionsPage(ctx, sqlcdb.ListBondRedemptionsPageParams{Limit: perPage, Offset: (page - 1) * perPage})
	return rows, total, page, err
}

func ListCPIMonthlyPage(ctx context.Context, q *sqlcdb.Queries, search string, page, perPage int64) ([]CPIMonthlyRecord, int64, int64, error) {
	perPage = clampPerPage(perPage)
	arg := optArg(search)
	total, err := q.CountCpiMonthlyPage(ctx, arg)
	if err != nil {
		return nil, 0, clampPage(page, perPage, 0), err
	}
	page = clampPage(page, perPage, total)
	rows, err := q.ListCpiMonthlyPage(ctx, sqlcdb.ListCpiMonthlyPageParams{SearchTerm: arg, Limit: perPage, Offset: (page - 1) * perPage})
	if err != nil {
		return nil, 0, page, err
	}
	out := make([]CPIMonthlyRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, CPIMonthlyRecord{YearMonth: r.YearMonth, YoyBps: r.YoyBps, Notes: r.Notes, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
	}
	return out, total, page, nil
}
