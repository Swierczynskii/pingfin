package web

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"

	bondsPkg "pingfin/internal/bonds"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

func bondsScaled100ToFloat(v int64) float64 {
	f, _ := money.ScaledIntToDecimal(v, money.ScaleMinor).Float64()
	return f
}

func bondsEarliestBondDate(lots []bondsPkg.BondLot, asOf time.Time) string {
	var earliest time.Time
	for _, lot := range lots {
		d := lot.PurchaseDate
		if d.IsZero() || d.After(asOf) {
			continue
		}
		if earliest.IsZero() || d.Before(earliest) {
			earliest = d
		}
	}
	if earliest.IsZero() {
		return ""
	}
	return earliest.Format(timeutil.DateLayout)
}

type bondsPortfolioSeriesPoint struct {
	Time       string  `json:"time"`
	NetValue   float64 `json:"net_value"`
	GrossValue float64 `json:"gross_value"`
	CostBasis  float64 `json:"cost_basis"`
	NetProfit  float64 `json:"net_profit"`
}

type bondsCPISeriesPoint struct {
	Time      string  `json:"time"`
	YearMonth string  `json:"year_month"`
	Value     float64 `json:"value"`
}

type bondsNBPRateSeriesPoint struct {
	Time  string  `json:"time"`
	Value float64 `json:"value"`
}

type bondsPortfolioSeriesResponse struct {
	AsOf          string                      `json:"as_of"`
	FirstBondDate string                      `json:"first_bond_date"`
	Series        []bondsPortfolioSeriesPoint `json:"series"`
	CPISeries     []bondsCPISeriesPoint       `json:"cpi_series"`
	NBPRateSeries []bondsNBPRateSeriesPoint   `json:"nbp_rate_series"`
}

type bondsPointValue struct {
	Time  string  `json:"time"`
	Value float64 `json:"value"`
}

type bondsSeriesResponse struct {
	LotID        int64             `json:"lot_id"`
	EmissionCode string            `json:"emission_code"`
	SeriesType   string            `json:"series_type"`
	AsOf         string            `json:"as_of"`
	NetValue     []bondsPointValue `json:"net_value"`
	GrossValue   []bondsPointValue `json:"gross_value"`
	CostBasis    []bondsPointValue `json:"cost_basis"`
	NetProfit    []bondsPointValue `json:"net_profit"`
}

func (h *bondsHandlers) handlePortfolioSeries(w http.ResponseWriter, r *http.Request) {
	asOf, ok := parseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	ctx := r.Context()
	asOfStr := asOf.Format(timeutil.DateLayout)
	cacheKey := ""
	if h.s != nil && h.s.analytics != nil {
		if version := analyticsVersion(ctx, h.mgr); version != "" {
			cacheKey = version + "|bonds-series|" + asOfStr
			if cached, hit := h.s.analytics.bondSeries.get(cacheKey); hit {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(cached)
				return
			}
		}
	}
	lots, err := bondsPkg.ListBondLots(ctx, h.readQueries())
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	cpiRecords, err := bondsPkg.ListCPIMonthly(ctx, h.readQueries())
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	cpiMap := bondsCPIMapFromRecords(cpiRecords)
	allOverrides, err := bondsPkg.ListBondPeriodRates(ctx, h.readQueries())
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	points := bondsPkg.GeneratePortfolioBondSeries(lots, asOf, cpiMap, allOverrides)
	series := make([]bondsPortfolioSeriesPoint, 0, len(points))
	for _, pt := range points {
		series = append(series, bondsPortfolioSeriesPoint{
			Time: pt.Date.Format(timeutil.DateLayout), NetValue: bondsScaled100ToFloat(pt.EarlyRedemptionNetValueMinor),
			GrossValue: bondsScaled100ToFloat(pt.GrossValueMinor), CostBasis: bondsScaled100ToFloat(pt.CostBasisMinor),
			NetProfit: bondsScaled100ToFloat(pt.NetProfitMinor),
		})
	}
	asOfYM := asOf.Format("2006-01")
	sorted := append([]bondsPkg.CPIMonthlyRecord(nil), cpiRecords...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].YearMonth < sorted[j].YearMonth })
	cpiSeries := make([]bondsCPISeriesPoint, 0, len(sorted))
	for _, rec := range sorted {
		if rec.YearMonth <= asOfYM {
			cpiSeries = append(cpiSeries, bondsCPISeriesPoint{
				Time: rec.YearMonth + "-01", YearMonth: rec.YearMonth, Value: bondsScaled100ToFloat(rec.YoyBps),
			})
		}
	}
	nbpRates, err := h.readQueries().ListNBPReferenceRatesAsc(ctx)
	if err != nil && !sqlutil.IsNoSuchTable(err) {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	nbpRateSeries := make([]bondsNBPRateSeriesPoint, 0, len(nbpRates))
	for _, rec := range nbpRates {
		if rec.EffectiveDate <= asOfStr {
			nbpRateSeries = append(nbpRateSeries, bondsNBPRateSeriesPoint{
				Time: rec.EffectiveDate, Value: bondsScaled100ToFloat(rec.RateBps),
			})
		}
	}
	resp := bondsPortfolioSeriesResponse{
		AsOf: asOfStr, FirstBondDate: bondsEarliestBondDate(lots, asOf),
		Series: series, CPISeries: cpiSeries, NBPRateSeries: nbpRateSeries,
	}
	if cacheKey != "" {
		if encoded, err := json.Marshal(resp); err == nil {
			encoded = append(encoded, '\n')
			h.s.analytics.bondSeries.put(cacheKey, encoded)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(encoded)
			return
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *bondsHandlers) handleLotSeries(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	asOf, ok := parseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	ctx := r.Context()
	lot, err := bondsPkg.GetBondLot(ctx, h.readQueries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if lot == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	cpiMap, err := bondsPkg.GetCPIMap(ctx, h.readQueries())
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	overrides, err := bondsPkg.GetBondPeriodRatesByLot(ctx, h.readQueries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	points := bondsPkg.GenerateBondSeries(*lot, lot.PurchaseDate, asOf, cpiMap, overrides)
	resp := bondsSeriesResponse{
		LotID: lot.ID, EmissionCode: lot.EmissionCode, SeriesType: string(lot.SeriesType),
		AsOf:     asOf.Format(timeutil.DateLayout),
		NetValue: make([]bondsPointValue, 0, len(points)), GrossValue: make([]bondsPointValue, 0, len(points)),
		CostBasis: make([]bondsPointValue, 0, len(points)), NetProfit: make([]bondsPointValue, 0, len(points)),
	}
	for _, pt := range points {
		t := pt.Date.Format(timeutil.DateLayout)
		resp.NetValue = append(resp.NetValue, bondsPointValue{Time: t, Value: bondsScaled100ToFloat(pt.EarlyRedemptionNetValueMinor)})
		resp.GrossValue = append(resp.GrossValue, bondsPointValue{Time: t, Value: bondsScaled100ToFloat(pt.GrossValueMinor)})
		resp.CostBasis = append(resp.CostBasis, bondsPointValue{Time: t, Value: bondsScaled100ToFloat(pt.CostBasisMinor)})
		resp.NetProfit = append(resp.NetProfit, bondsPointValue{Time: t, Value: bondsScaled100ToFloat(pt.NetProfitMinor)})
	}
	writeJSON(w, http.StatusOK, resp)
}
