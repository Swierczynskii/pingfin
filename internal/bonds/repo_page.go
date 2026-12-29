package bonds

import (
	"context"
	"strings"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
)

type BondLotPageFilter struct {
	Series  string
	Wrapper string
	Search  string
	Status  string
	SortKey string
}

type BondRedemptionPageFilter struct {
	Search         string
	RedemptionType string
	SortKey        string
}

func ListBondLotsPage(ctx context.Context, q *sqlcdb.Queries, f BondLotPageFilter, page, perPage int64) ([]BondLot, int64, int64, error) {
	perPage = sqlutil.ClampPerPage(perPage)
	status := strings.ToLower(strings.TrimSpace(f.Status))
	sqlStatus := status
	if status != "active" && status != "redeemed" {
		sqlStatus = ""
	}
	carg := sqlcdb.CountBondPurchasesPageParams{
		SeriesType: sqlutil.OptStrArg(strings.ToUpper(strings.TrimSpace(f.Series))),
		TaxWrapper: sqlutil.OptStrArg(strings.ToUpper(strings.TrimSpace(f.Wrapper))),
		SearchTerm: sqlutil.OptStrArg(f.Search), Status: sqlutil.OptStrArg(sqlStatus),
	}
	total, err := q.CountBondPurchasesPage(ctx, carg)
	if err != nil {
		return nil, 0, sqlutil.ClampPage(page, perPage, 0), err
	}
	page = sqlutil.ClampPage(page, perPage, total)
	sortKey := strings.ToLower(strings.TrimSpace(f.SortKey))
	var rows []sqlcdb.BondPurchase
	if sortKey == "" {
		rows, err = q.ListBondPurchasesPage(ctx, sqlcdb.ListBondPurchasesPageParams{
			SeriesType: carg.SeriesType, TaxWrapper: carg.TaxWrapper, SearchTerm: carg.SearchTerm,
			Status: carg.Status, Limit: perPage, Offset: (page - 1) * perPage,
		})
	} else {
		rows, err = q.ListBondPurchasesPageSorted(ctx, sqlcdb.ListBondPurchasesPageSortedParams{
			SeriesType: carg.SeriesType, TaxWrapper: carg.TaxWrapper, SearchTerm: carg.SearchTerm,
			Status: carg.Status, SortKey: sortKey, Limit: perPage, Offset: (page - 1) * perPage,
		})
	}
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

func ListBondRedemptionsPage(ctx context.Context, q *sqlcdb.Queries, f BondRedemptionPageFilter, page, perPage int64) ([]sqlcdb.ListBondRedemptionsPageRow, int64, int64, error) {
	perPage = sqlutil.ClampPerPage(perPage)
	search := strings.TrimSpace(f.Search)
	redTypeStr := strings.ToUpper(strings.TrimSpace(f.RedemptionType))
	sortKey := strings.ToLower(strings.TrimSpace(f.SortKey))
	if search == "" && redTypeStr == "" && sortKey == "" {
		total, err := q.CountBondRedemptionsPage(ctx)
		if err != nil {
			return nil, 0, sqlutil.ClampPage(page, perPage, 0), err
		}
		page = sqlutil.ClampPage(page, perPage, total)
		rows, err := q.ListBondRedemptionsPage(ctx, sqlcdb.ListBondRedemptionsPageParams{Limit: perPage, Offset: (page - 1) * perPage})
		return rows, total, page, err
	}
	searchTerm := sqlutil.OptStrArg(search)
	redType := sqlutil.OptStrArg(redTypeStr)
	total, err := q.CountBondRedemptionsPageFiltered(ctx, sqlcdb.CountBondRedemptionsPageFilteredParams{
		SearchTerm:     searchTerm,
		RedemptionType: redType,
	})
	if err != nil {
		return nil, 0, sqlutil.ClampPage(page, perPage, 0), err
	}
	page = sqlutil.ClampPage(page, perPage, total)
	filteredRows, err := q.ListBondRedemptionsPageFiltered(ctx, sqlcdb.ListBondRedemptionsPageFilteredParams{
		SearchTerm:     searchTerm,
		RedemptionType: redType,
		SortKey:        sortKey,
		Limit:          perPage,
		Offset:         (page - 1) * perPage,
	})
	if err != nil {
		return nil, total, page, err
	}
	out := make([]sqlcdb.ListBondRedemptionsPageRow, len(filteredRows))
	for i, r := range filteredRows {
		out[i] = sqlcdb.ListBondRedemptionsPageRow(r)
	}
	return out, total, page, nil
}

func ListCPIMonthlyPage(ctx context.Context, q *sqlcdb.Queries, search string, page, perPage int64) ([]CPIMonthlyRecord, int64, int64, error) {
	perPage = sqlutil.ClampPerPage(perPage)
	arg := sqlutil.OptStrArg(search)
	total, err := q.CountCpiMonthlyPage(ctx, arg)
	if err != nil {
		return nil, 0, sqlutil.ClampPage(page, perPage, 0), err
	}
	page = sqlutil.ClampPage(page, perPage, total)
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
