package bonds

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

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

type BondRedemptionInput struct {
	LotID          int64
	RedemptionDate time.Time
	RedemptionType RedemptionType
	Quantity       int64
	PayoutNetMinor *int64
	Notes          string
}

type CPIMonthlyRecord struct {
	YearMonth string
	YoyBps    int64
	Notes     string
	CreatedAt string
	UpdatedAt string
}

func rowToRedemption(r sqlcdb.BondRedemption) (BondRedemption, error) {
	d, err := timeutil.ParseISODate(strings.TrimSpace(r.RedemptionDate))
	if err != nil {
		return BondRedemption{}, err
	}
	return BondRedemption{
		ID: r.ID, LotID: r.LotID, RedemptionDate: d,
		RedemptionType: RedemptionType(r.RedemptionType), Quantity: r.Quantity,
		PayoutNetMinor: sqlutil.Int64Ptr(r.PayoutNetMinor), Notes: r.Notes,
	}, nil
}

func rowToLot(r sqlcdb.BondPurchase, redemptions []BondRedemption) (BondLot, error) {
	d, err := timeutil.ParseISODate(strings.TrimSpace(r.PurchaseDate))
	if err != nil {
		return BondLot{}, err
	}
	if redemptions == nil {
		redemptions = []BondRedemption{}
	}
	return BondLot{
		ID: r.ID, AccountID: sqlutil.Int64Ptr(r.AccountID), EmissionCode: r.EmissionCode,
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
	return sqlutil.RowsAffected(res) > 0, nil
}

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
		AccountID: sqlutil.NullInt64(data.AccountID), EmissionCode: data.EmissionCode,
		SeriesType: string(data.SeriesType), PurchaseDate: timeutil.FormatISODate(data.PurchaseDate),
		Quantity: data.Quantity, PurchasePriceMinor: data.PurchasePriceMinor,
		TaxWrapper: string(data.TaxWrapper), FirstPeriodRateBps: data.FirstPeriodRateBps,
		MarginBps: data.MarginBps, EarlyRedemptionFeeMinor: data.EarlyRedemptionFeeMinor,
		Notes: data.Notes,
	}
}

func CreateBondPurchase(ctx context.Context, q *sqlcdb.Queries, data BondPurchaseInput) (int64, error) {
	data = normalizePurchaseInput(data)
	row, err := q.CreateBondPurchase(ctx, purchaseParams(data))
	if err != nil {
		return 0, err
	}
	return row.ID, nil
}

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

func DeleteBondPurchase(ctx context.Context, q *sqlcdb.Queries, lotID int64) (bool, error) {
	res, err := q.DeleteBondPurchase(ctx, lotID)
	return rowsAffected(res, err)
}

func CreateBondRedemption(ctx context.Context, q *sqlcdb.Queries, data BondRedemptionInput) (int64, error) {
	lotRow, err := q.GetBondPurchase(ctx, data.LotID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("bond lot %d not found", data.LotID)
	}
	if err != nil {
		return 0, err
	}
	purchaseDate, err := timeutil.ParseISODate(strings.TrimSpace(lotRow.PurchaseDate))
	if err != nil {
		return 0, err
	}
	redemptionDate := timeutil.DateOnly(data.RedemptionDate)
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
		LotID: data.LotID, RedemptionDate: timeutil.FormatISODate(redemptionDate),
		RedemptionType: string(data.RedemptionType), Quantity: data.Quantity,
		PayoutNetMinor: sqlutil.NullInt64(data.PayoutNetMinor), Notes: strings.TrimSpace(data.Notes),
	})
	if err != nil {
		return 0, err
	}
	return row.ID, nil
}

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

func UpsertBondPeriodRate(ctx context.Context, q *sqlcdb.Queries, lotID, periodNo, rateBps int64, notes string) error {
	return q.UpsertBondPeriodRate(ctx, sqlcdb.UpsertBondPeriodRateParams{
		LotID: lotID, PeriodNo: periodNo, RateBps: rateBps, Notes: strings.TrimSpace(notes),
	})
}

func DeleteBondPeriodRate(ctx context.Context, q *sqlcdb.Queries, lotID, periodNo int64) (bool, error) {
	res, err := q.DeleteBondPeriodRate(ctx, sqlcdb.DeleteBondPeriodRateParams{LotID: lotID, PeriodNo: periodNo})
	return rowsAffected(res, err)
}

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

func UpsertCPIMonthly(ctx context.Context, q *sqlcdb.Queries, yearMonth string, yoyBps int64, notes string) error {
	return q.UpsertCpiMonthly(ctx, sqlcdb.UpsertCpiMonthlyParams{
		YearMonth: strings.TrimSpace(yearMonth), YoyBps: yoyBps, Notes: strings.TrimSpace(notes),
	})
}

func DeleteCPIMonthly(ctx context.Context, q *sqlcdb.Queries, yearMonth string) (bool, error) {
	res, err := q.DeleteCpiMonthly(ctx, strings.TrimSpace(yearMonth))
	return rowsAffected(res, err)
}
