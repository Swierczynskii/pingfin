package web

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	bondsPkg "pingfin/internal/bonds"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

func bondsValidationErrorf(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

func bondsParseDecimal(raw, fieldName string) (decimal.Decimal, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	cleaned = strings.ReplaceAll(cleaned, ",", ".")
	if cleaned == "" {
		return decimal.Zero, bondsValidationErrorf("%s is required.", fieldName)
	}
	v, err := decimal.NewFromString(cleaned)
	if err != nil {
		return decimal.Zero, bondsValidationErrorf("Invalid numeric value for %s: '%s'.", fieldName, raw)
	}
	return v, nil
}

func bondsParseScaled100(raw, fieldName string) (int64, error) {
	v, err := bondsParseDecimal(raw, fieldName)
	if err != nil {
		return 0, err
	}
	return money.DecimalToScaledInt(v, money.ScaleMinor), nil
}

func bondsFilterMatch(row bondRowView, series, wrapper, search string) bool {
	if series != "" && string(row.Lot.SeriesType) != series {
		return false
	}
	if wrapper != "" && string(row.Lot.TaxWrapper) != wrapper {
		return false
	}
	if search != "" && !strings.Contains(strings.ToLower(row.Lot.EmissionCode), strings.ToLower(search)) {
		return false
	}
	return true
}

func bondsSortRowViews(rows []bondRowView, sortCol, sortDir string) {
	if sortCol == "" {
		return
	}
	desc := sortDir == "desc"
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i].Lot, rows[j].Lot
		var cmp int
		switch sortCol {
		case "emission":
			cmp = strings.Compare(strings.ToLower(a.EmissionCode), strings.ToLower(b.EmissionCode))
		case "series":
			cmp = strings.Compare(string(a.SeriesType), string(b.SeriesType))
		case "wrapper":
			cmp = strings.Compare(string(a.TaxWrapper), string(b.TaxWrapper))
		case "date":
			cmp = strings.Compare(rows[i].PurchaseDateFmt, rows[j].PurchaseDateFmt)
		case "qty":
			if a.Quantity < b.Quantity {
				cmp = -1
			} else if a.Quantity > b.Quantity {
				cmp = 1
			}
		}
		if cmp == 0 {
			return a.ID > b.ID
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
}

func bondsLotFormValues(lot bondsPkg.BondLot) formValues {
	return formValues{
		"emission_code":        lot.EmissionCode,
		"series_type":          string(lot.SeriesType),
		"purchase_date":        lot.PurchaseDate.Format(timeutil.DateLayout),
		"quantity":             strconv.FormatInt(lot.Quantity, 10),
		"purchase_price":       money.ScaledIntToDecimal(lot.PurchasePriceMinor, money.ScaleMinor).StringFixed(2),
		"tax_wrapper":          string(lot.TaxWrapper),
		"first_period_rate":    money.ScaledIntToDecimal(lot.FirstPeriodRateBps, money.ScaleBps).StringFixed(2),
		"margin":               money.ScaledIntToDecimal(lot.MarginBps, money.ScaleBps).StringFixed(2),
		"early_redemption_fee": money.ScaledIntToDecimal(lot.EarlyRedemptionFeeMinor, money.ScaleMinor).StringFixed(2),
		"notes":                lot.Notes,
	}
}

func (h *bondsHandlers) crudContext(ctx context.Context, r *http.Request, asOf time.Time, opts bondsCRUDOpts) map[string]any {
	notice := opts.notice
	collected, collectErr := bondsCollectRows(ctx, h.readQueries(), asOf)
	if collectErr != nil && notice == nil {
		notice = &Banner{
			Level:       "warning",
			Title:       h.t(ctx, "crud.notice_schema_missing_title"),
			Message:     h.t(ctx, "crud.notice_schema_missing_msg"),
			Dismissible: false,
		}
	}
	activeRows := make([]bondRowView, 0, len(collected.rows))
	selLot := ""
	if opts.redemptionValues != nil {
		selLot = opts.redemptionValues.Get("lot_id")
	}
	byID := map[int64]bondRowView{}
	for i := range collected.rows {
		if selLot != "" && strconv.FormatInt(collected.rows[i].Lot.ID, 10) == selLot {
			collected.rows[i].LotSelected = true
		}
		byID[collected.rows[i].Lot.ID] = collected.rows[i]
		if collected.rows[i].Valuation.RemainingQuantity > 0 {
			activeRows = append(activeRows, collected.rows[i])
		}
	}
	vals := bondsCRUDVals(r)
	series := strings.ToUpper(strings.TrimSpace(vals["series"]))
	if series != "" && !bondsValidSeries[series] {
		series = ""
	}
	wrapper := strings.ToUpper(strings.TrimSpace(vals["wrapper"]))
	if wrapper != "" && !bondsValidWrappers[wrapper] {
		wrapper = ""
	}
	status := strings.ToLower(strings.TrimSpace(vals["status"]))
	switch status {
	case "active", "redeemed", "matured", "cpi_missing":
	default:
		status = ""
	}
	search := strings.TrimSpace(vals["search"])
	redSearch := strings.TrimSpace(vals["redemption_search"])
	redType := strings.ToUpper(strings.TrimSpace(vals["redemption_type"]))
	if redType != "" && !bondsValidRedemptionTypes[redType] {
		redType = ""
	}
	allowedLotSort := []string{"emission", "series", "wrapper", "date", "qty"}
	lotSortCol, lotSortDir, lotSortKey := crudNormalizeSort(vals, "sort", "dir", allowedLotSort)
	allowedRedSort := []string{"emission", "date", "type", "qty", "payout"}
	redSortCol, redSortDir, redSortKey := crudNormalizeSort(vals, "redemption_sort", "redemption_dir", allowedRedSort)
	page, perPage := crudPageParams(vals, "page", "per_page")
	cpiPage, cpiPerPage := crudPageParams(vals, "cpi_page", "cpi_per_page")
	redPage, redPerPage := crudPageParams(vals, "redemption_page", "redemption_per_page")
	allFilters := map[string]string{
		"as_of":  asOf.Format(timeutil.DateLayout),
		"series": series, "wrapper": wrapper, "status": status, "search": search,
		"sort": lotSortCol, "dir": lotSortDir,
		"cpi_search":        vals["cpi_search"],
		"redemption_search": redSearch, "redemption_type": redType,
		"redemption_sort": redSortCol, "redemption_dir": redSortDir,
		"page": vals["page"], "per_page": vals["per_page"],
		"cpi_page": vals["cpi_page"], "cpi_per_page": vals["cpi_per_page"],
		"redemption_page": vals["redemption_page"], "redemption_per_page": vals["redemption_per_page"],
	}
	displayRows := []bondRowView{}
	var lotsTotal int64
	lotsPage := page
	if status == "matured" || status == "cpi_missing" {
		filtered := []bondRowView{}
		for _, row := range collected.rows {
			if !bondsFilterMatch(row, series, wrapper, search) {
				continue
			}
			isMat := status == "matured" && row.Valuation.RemainingQuantity > 0 && !row.Valuation.HasMissingCPI && row.Valuation.IsMatured
			isCPI := status == "cpi_missing" && row.Valuation.RemainingQuantity > 0 && row.Valuation.HasMissingCPI
			if isMat || isCPI {
				filtered = append(filtered, row)
			}
		}
		bondsSortRowViews(filtered, lotSortCol, lotSortDir)
		lotsTotal = int64(len(filtered))
		lotsPage = sqlutil.ClampPage(page, perPage, lotsTotal)
		start := (lotsPage - 1) * perPage
		if start < lotsTotal {
			end := start + perPage
			if end > lotsTotal {
				end = lotsTotal
			}
			displayRows = filtered[start:end]
		}
	} else if collectErr == nil {
		lots, total, effPage, err := bondsPkg.ListBondLotsPage(ctx, h.readQueries(),
			bondsPkg.BondLotPageFilter{Series: series, Wrapper: wrapper, Search: search, Status: status, SortKey: lotSortKey}, page, perPage)
		if err == nil {
			lotsTotal, lotsPage = total, effPage
			for _, lot := range lots {
				if row, ok := byID[lot.ID]; ok {
					displayRows = append(displayRows, row)
				}
			}
		} else {
			lotsTotal, lotsPage = 0, 1
		}
	}
	cpiRecords := []bondsPkg.CPIMonthlyRecord{}
	var cpiTotal int64
	cpiEffPage := cpiPage
	if collectErr == nil {
		recs, total, eff, err := bondsPkg.ListCPIMonthlyPage(ctx, h.readQueries(), vals["cpi_search"], cpiPage, cpiPerPage)
		if err == nil {
			cpiRecords, cpiTotal, cpiEffPage = recs, total, eff
		}
	}
	displayRedemptions := []bondRedemptionRowView{}
	var redTotal int64
	redEffPage := redPage
	if collectErr == nil {
		rowsPg, total, eff, err := bondsPkg.ListBondRedemptionsPage(ctx, h.readQueries(),
			bondsPkg.BondRedemptionPageFilter{Search: redSearch, RedemptionType: redType, SortKey: redSortKey},
			redPage, redPerPage)
		if err == nil {
			redTotal, redEffPage = total, eff
			for _, rr := range rowsPg {
				payout := "-"
				if rr.PayoutNetMinor.Valid {
					payout = bondsFormatPln(rr.PayoutNetMinor.Int64)
				}
				displayRedemptions = append(displayRedemptions, bondRedemptionRowView{
					LotID: rr.LotID, EmissionCode: rr.EmissionCode, SeriesType: bondsPkg.SeriesType(rr.SeriesType),
					Redemption: bondsPkg.BondRedemption{
						ID: rr.ID, LotID: rr.LotID, RedemptionDate: bondsPkg.Date(1970, 1, 1),
						RedemptionType: bondsPkg.RedemptionType(rr.RedemptionType), Quantity: rr.Quantity,
						PayoutNetMinor: sqlutil.Int64Ptr(rr.PayoutNetMinor), Notes: rr.Notes,
					},
					PayoutFmt: payout, DateFmt: rr.RedemptionDate,
				})
				if t, perr := time.Parse(timeutil.DateLayout, rr.RedemptionDate); perr == nil {
					displayRedemptions[len(displayRedemptions)-1].Redemption.RedemptionDate = t
				}
			}
		}
	}
	purchaseValues := opts.purchaseValues
	if purchaseValues == nil {
		purchaseValues = formValues{}
	}
	redemptionValues := opts.redemptionValues
	if redemptionValues == nil {
		redemptionValues = formValues{}
	}
	cpiValues := opts.cpiValues
	if cpiValues == nil {
		cpiValues = formValues{}
	}
	formErrors := opts.formErrors
	if formErrors == nil {
		formErrors = []string{}
	}
	fieldErrors := opts.fieldErrors
	if fieldErrors == nil {
		fieldErrors = map[string][]string{}
	}
	openCPI := opts.openCPI
	if !openCPI && (strings.TrimSpace(vals["cpi_search"]) != "" || cpiEffPage > 1) {
		openCPI = true
	}
	openPurchase := opts.openPurchase || opts.editLotID > 0
	lotsPag := crudBuildPagination("/transactions/bonds", "page", "per_page", allFilters, lotsPage, perPage, lotsTotal)
	lotsPag.ActiveFilterCount = crudCountActiveFilters(vals, "series", "wrapper", "status", "search")
	cpiPag := crudBuildPagination("/transactions/bonds", "cpi_page", "cpi_per_page", allFilters, cpiEffPage, cpiPerPage, cpiTotal)
	cpiPag.ActiveFilterCount = crudCountActiveFilters(vals, "cpi_search")
	redPag := crudBuildPagination("/transactions/bonds", "redemption_page", "redemption_per_page", allFilters, redEffPage, redPerPage, redTotal)
	redPag.ActiveFilterCount = crudCountActiveFilters(vals, "redemption_search", "redemption_type")
	data := map[string]any{
		"Title":                  "PingFin | Bonds",
		"ActiveNav":              "transactions",
		"active_section":         "bonds",
		"use_htmx_tabs":          true,
		"as_of":                  asOf.Format(timeutil.DateLayout),
		"rows":                   displayRows,
		"active_rows":            activeRows,
		"redemptions":            displayRedemptions,
		"cpi_records":            bondsCPIViews(cpiRecords),
		"missing_cpi_months":     collected.missingCPIMonths,
		"form_errors":            formErrors,
		"errors":                 fieldErrors,
		"edit_id":                opts.editLotID,
		"form_values":            purchaseValues,
		"redemption_form_values": redemptionValues,
		"cpi_form_values":        cpiValues,
		"open_purchase_form":     openPurchase,
		"open_redemption_form":   opts.openRedemption,
		"open_cpi_panel":         openCPI,
		"pagination":             lotsPag,
		"cpi_pagination":         cpiPag,
		"redemption_pagination":  redPag,
		"sort_cols":              crudBuildSortColumns("/transactions/bonds", "page", "per_page", "sort", "dir", allFilters, perPage, lotSortCol, lotSortDir, allowedLotSort),
		"redemption_sort_cols":   crudBuildSortColumns("/transactions/bonds", "redemption_page", "redemption_per_page", "redemption_sort", "redemption_dir", allFilters, redPerPage, redSortCol, redSortDir, allowedRedSort),
		"filter_values":          vals,
	}
	setBanner(data, notice, "notice")
	return data
}

func bondsParsePurchaseFormWithErrors(form formValues) (bondsPkg.BondPurchaseInput, map[string][]string, error) {
	var out bondsPkg.BondPurchaseInput
	errs := map[string][]string{}
	addErr := func(field, msg string) {
		errs[field] = append(errs[field], msg)
	}
	emissionCode := strings.ToUpper(strings.TrimSpace(form.Get("emission_code")))
	if emissionCode == "" {
		addErr("emission_code", "Emission code is required (e.g. EDO0334, TOS1027, OTS0725).")
	}
	seriesRaw := strings.ToUpper(strings.TrimSpace(form.Get("series_type")))
	if !bondsValidSeries[seriesRaw] {
		addErr("series_type", "Series type must be one of EDO, TOS, or OTS.")
	}
	purchaseDate, err := time.Parse(timeutil.DateLayout, strings.TrimSpace(form.Get("purchase_date")))
	if err != nil {
		addErr("purchase_date", "Purchase date must be a valid YYYY-MM-DD date.")
	} else {
		purchaseDate = bondsPkg.Date(purchaseDate.Year(), purchaseDate.Month(), purchaseDate.Day())
	}
	quantity, err := strconv.ParseInt(strings.TrimSpace(form.Get("quantity")), 10, 64)
	if err != nil {
		addErr("quantity", "Quantity must be a positive integer.")
	} else if quantity <= 0 {
		addErr("quantity", "Quantity must be greater than 0.")
	}
	priceRaw := strings.TrimSpace(form.Get("purchase_price"))
	purchasePriceMinor := int64(bondsPkg.NominalMinor)
	if priceRaw != "" {
		if v, perr := bondsParseScaled100(form.Get("purchase_price"), "Purchase price"); perr != nil {
			addErr("purchase_price", perr.Error())
		} else {
			purchasePriceMinor = v
		}
	}
	if len(errs["purchase_price"]) == 0 && purchasePriceMinor <= 0 {
		addErr("purchase_price", "Purchase price must be greater than 0.")
	}
	wrapperRaw := strings.ToUpper(strings.TrimSpace(form.Get("tax_wrapper")))
	if wrapperRaw == "" {
		wrapperRaw = "STANDARD"
	}
	if !bondsValidWrappers[wrapperRaw] {
		addErr("tax_wrapper", "Tax wrapper must be STANDARD, IKE, IKZE, or OKI.")
	}
	firstRateBps, err := bondsParseScaled100(form.Get("first_period_rate"), "First period rate (%)")
	if err != nil {
		addErr("first_period_rate", err.Error())
	} else if firstRateBps < 0 {
		addErr("first_period_rate", "First period rate cannot be negative.")
	}
	marginRaw := strings.TrimSpace(form.Get("margin"))
	var marginBps int64
	if seriesRaw == "EDO" && marginRaw != "" {
		if v, perr := bondsParseScaled100(form.Get("margin"), "Margin (%)"); perr != nil {
			addErr("margin", perr.Error())
		} else {
			marginBps = v
		}
	}
	if len(errs["margin"]) == 0 && marginBps < 0 {
		addErr("margin", "Margin cannot be negative.")
	}
	feeRaw := strings.TrimSpace(form.Get("early_redemption_fee"))
	var feeMinor int64
	if feeRaw == "" {
		if bondsValidSeries[seriesRaw] {
			feeMinor = bondsPkg.DefaultEarlyRedemptionFeeMinor(bondsPkg.SeriesType(seriesRaw), purchaseDate)
		}
	} else if v, perr := bondsParseScaled100(form.Get("early_redemption_fee"), "Early redemption fee"); perr != nil {
		addErr("early_redemption_fee", perr.Error())
	} else {
		feeMinor = v
	}
	if len(errs["early_redemption_fee"]) == 0 && feeMinor < 0 {
		addErr("early_redemption_fee", "Early redemption fee cannot be negative.")
	}
	if len(errs) > 0 {
		order := []string{"emission_code", "series_type", "purchase_date", "quantity", "purchase_price", "tax_wrapper", "first_period_rate", "margin", "early_redemption_fee"}
		for _, k := range order {
			if msgs := errs[k]; len(msgs) > 0 {
				return out, errs, bondsValidationErrorf("%s", msgs[0])
			}
		}
	}
	return bondsPkg.BondPurchaseInput{
		EmissionCode: emissionCode, SeriesType: bondsPkg.SeriesType(seriesRaw), PurchaseDate: purchaseDate,
		Quantity: quantity, PurchasePriceMinor: purchasePriceMinor, TaxWrapper: bondsPkg.TaxWrapper(wrapperRaw),
		FirstPeriodRateBps: firstRateBps, MarginBps: marginBps, EarlyRedemptionFeeMinor: feeMinor,
		Notes: strings.TrimSpace(form.Get("notes")),
	}, nil, nil
}

func (h *bondsHandlers) createRedemptionFromForm(ctx context.Context, lot bondsPkg.BondLot, form formValues) (int64, bondsPkg.RedemptionType, error) {
	redemptionDate, err := time.Parse(timeutil.DateLayout, strings.TrimSpace(form.Get("redemption_date")))
	if err != nil {
		return 0, "", bondsValidationErrorf("Redemption date must be a valid YYYY-MM-DD date.")
	}
	redemptionDate = bondsPkg.Date(redemptionDate.Year(), redemptionDate.Month(), redemptionDate.Day())
	rtypeRaw := strings.ToUpper(strings.TrimSpace(form.Get("redemption_type")))
	if rtypeRaw == "" {
		rtypeRaw = "EARLY"
	}
	if !bondsValidRedemptionTypes[rtypeRaw] {
		return 0, "", bondsValidationErrorf("Redemption type must be EARLY or MATURITY.")
	}
	quantity, err := strconv.ParseInt(strings.TrimSpace(form.Get("quantity")), 10, 64)
	if err != nil {
		return 0, "", bondsValidationErrorf("Redemption quantity must be a positive integer.")
	}
	redemptionType := bondsPkg.RedemptionType(rtypeRaw)
	payoutRaw := strings.TrimSpace(form.Get("payout_net"))
	var payoutNetMinor *int64
	if payoutRaw != "" {
		v, err := bondsParseScaled100(form.Get("payout_net"), "Net payout")
		if err != nil {
			return 0, "", err
		}
		if v < 0 {
			return 0, "", bondsValidationErrorf("Net payout cannot be negative.")
		}
		payoutNetMinor = &v
	} else {
		cpiMap, err := bondsPkg.GetCPIMap(ctx, h.queries())
		if err != nil {
			return 0, "", err
		}
		overrides, err := bondsPkg.GetBondPeriodRatesByLot(ctx, h.queries(), lot.ID)
		if err != nil {
			return 0, "", err
		}
		qtyOverride := quantity
		val := bondsPkg.ValuateBondLotWithOptions(lot, redemptionDate, bondsPkg.ValuateOptions{
			CPIMonthly: cpiMap, PeriodRateOverrides: overrides, QuantityOverride: &qtyOverride,
			IncludeMaturityProjection: false,
		})
		v := val.EarlyRedemptionNetValueMinor
		payoutNetMinor = &v
	}
	if _, err := bondsPkg.CreateBondRedemption(ctx, h.queries(), bondsPkg.BondRedemptionInput{
		LotID: lot.ID, RedemptionDate: redemptionDate, RedemptionType: redemptionType,
		Quantity: quantity, PayoutNetMinor: payoutNetMinor, Notes: strings.TrimSpace(form.Get("notes")),
	}); err != nil {
		return 0, "", err
	}
	return quantity, redemptionType, nil
}
