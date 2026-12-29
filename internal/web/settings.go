package web

import (
	"cmp"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"pingfin/internal/benchmarks"
	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
)

type settingsOption struct {
	Value string
	Label string
}

type settingsBenchmarkOption struct {
	Key      string
	Label    string
	Ticker   string
	Currency string
	Checked  bool
}

type settingsFormValues struct {
	UILanguage                string
	ReportingCurrency         string
	IKZELimitMode             string
	IKECustomLimit            string
	IKZECustomLimit           string
	LiveQuotesEnabled         bool
	LiveQuotesIntervalMinutes int
	MarketHoursOnly           bool
	EnabledBenchmarks         []string
}

var currencyOptionKeys = [][2]string{
	{db.CurrencyPLN, "settings.currency_pln"},
	{db.CurrencyUSD, "settings.currency_usd"},
	{db.CurrencyEUR, "settings.currency_eur"},
	{db.CurrencyGBP, "settings.currency_gbp"},
}

var languageOptionKeys = [][2]string{
	{db.UILanguageEN, "settings.lang_en"},
	{db.UILanguagePL, "settings.lang_pl"},
}

var ikzeModeOptionKeys = [][2]string{
	{db.IKZELimitModeStandard, "settings.ikze_mode_standard"},
	{db.IKZELimitModeJDG, "settings.ikze_mode_jdg"},
}

func buildSettingsContext(s *Server, lang string, form settingsFormValues, banner *Banner, fieldErrors map[string]string, includeOOB bool, yfinanceAvailable bool) map[string]any {
	tr := s.Translator()
	makeOpts := func(keys [][2]string) []settingsOption {
		out := make([]settingsOption, 0, len(keys))
		for _, kv := range keys {
			out = append(out, settingsOption{Value: kv[0], Label: tr.Translate(lang, kv[1])})
		}
		return out
	}
	intervalValues := append([]int{}, db.ValidLiveQuotesIntervals...)
	if form.LiveQuotesIntervalMinutes > 0 && !slices.Contains(intervalValues, form.LiveQuotesIntervalMinutes) {
		intervalValues = append(intervalValues, form.LiveQuotesIntervalMinutes)
		slices.Sort(intervalValues)
	}
	intervalOptions := make([]settingsOption, 0, len(intervalValues))
	for _, minutes := range intervalValues {
		intervalOptions = append(intervalOptions, settingsOption{
			Value: strconv.Itoa(minutes),
			Label: tr.Translate(lang, "settings.live_quotes_interval_option", "minutes", minutes),
		})
	}
	selectedBenchmarks := make(map[string]bool, len(form.EnabledBenchmarks))
	for _, k := range form.EnabledBenchmarks {
		selectedBenchmarks[k] = true
	}
	allBenchmarks := benchmarks.All()
	benchmarkOptions := make([]settingsBenchmarkOption, 0, len(allBenchmarks))
	for _, def := range allBenchmarks {
		label := def.FallbackEN
		if def.LabelKey != "" {
			if translated := tr.Translate(lang, def.LabelKey); translated != "" && translated != def.LabelKey {
				label = translated
			}
		}
		benchmarkOptions = append(benchmarkOptions, settingsBenchmarkOption{
			Key:      def.Key,
			Label:    label,
			Ticker:   def.Ticker,
			Currency: def.Currency,
			Checked:  selectedBenchmarks[def.Key],
		})
	}
	data := map[string]any{
		"Title":                     tr.Translate(lang, "settings.page_title"),
		"ActiveNav":                 "settings",
		"ActiveSettingsTab":         "general",
		"LanguageOptions":           makeOpts(languageOptionKeys),
		"CurrencyOptions":           makeOpts(currencyOptionKeys),
		"IKZEModeOptions":           makeOpts(ikzeModeOptionKeys),
		"LiveQuotesIntervalOptions": intervalOptions,
		"BenchmarkOptions":          benchmarkOptions,
		"FormValues":                form,
		"FieldErrors":               fieldErrors,
		"IncludeOobBanner":          includeOOB,
		"Lang":                      lang,
		"YFinanceAvailable":         yfinanceAvailable,
	}
	if fieldErrors == nil {
		data["FieldErrors"] = map[string]string{}
	}
	setBanner(data, banner, "")
	return data
}

func formFromSettings(cur db.MarketDataSettings) settingsFormValues {
	return settingsFormValues{
		UILanguage:                cur.UILanguage,
		ReportingCurrency:         cur.ReportingCurrency,
		IKZELimitMode:             cur.IKZELimitMode,
		IKECustomLimit:            cur.IKECustomLimit,
		IKZECustomLimit:           cur.IKZECustomLimit,
		LiveQuotesEnabled:         cur.LiveQuotesEnabled,
		LiveQuotesIntervalMinutes: cur.LiveQuotesIntervalMinutes,
		MarketHoursOnly:           cur.MarketHoursOnly,
		EnabledBenchmarks:         append([]string(nil), cur.EnabledBenchmarks...),
	}
}

func ensureSettingsTable(r *http.Request, mgr *db.DBManager) error {
	if mgr == nil {
		return nil
	}
	var exists bool
	err := mgr.WithQueries(func(q *sqlcdb.Queries) error {
		_, err := q.GetAppSetting(r.Context(), db.KeyUILanguage)
		if err == nil || err == sql.ErrNoRows {
			exists = true
			return nil
		}
		if sqlutil.IsNoSuchTable(err) {
			exists = false
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err = db.ApplySchemaWithOptions(r.Context(), mgr.DB(), db.EmbeddedSchema(), db.ApplySchemaOptions{Backup: false})
	return err
}

func parseCheckbox(raw string, present bool) bool {
	if !present {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func firstFormValue(r *http.Request, name string) (string, bool) {
	vals, ok := r.PostForm[name]
	if !ok || len(vals) == 0 {
		return "", false
	}
	return vals[0], true
}

func lastFormValue(r *http.Request, name string) (string, bool) {
	vals, ok := r.PostForm[name]
	if !ok || len(vals) == 0 {
		return "", false
	}
	return vals[len(vals)-1], true
}

func handleGetSettings(s *Server, mgr *db.DBManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := LangFromContext(r.Context())
		current := loadSettingsSafeCtx(r, mgr)
		data := buildSettingsContext(s, lang, formFromSettings(current), nil, nil, false, s.YFinanceAvailable())
		s.RenderPageOrPartial(w, r, "settings", "", data, http.StatusOK)
	}
}

func loadSettingsSafeCtx(r *http.Request, mgr *db.DBManager) db.MarketDataSettings {
	if mgr == nil {
		return db.DefaultMarketDataSettings()
	}
	var current db.MarketDataSettings
	err := mgr.WithReadQueries(func(q *sqlcdb.Queries) error {
		var err error
		current, err = db.LoadMarketDataSettings(r.Context(), q)
		return err
	})
	if err != nil {
		return db.DefaultMarketDataSettings()
	}
	return current
}

func handlePostMarketData(s *Server, mgr *db.DBManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		isHtmx := IsHtmxRequest(r)
		lang := LangFromContext(r.Context())
		if err := r.ParseForm(); err != nil {
			writeJSONDetail(w, http.StatusBadRequest, err.Error())
			return
		}
		current := loadSettingsSafeCtx(r, mgr)

		rawLangPresent := false
		rawLang := current.UILanguage
		if v, ok := firstFormValue(r, "ui_language"); ok {
			rawLangPresent = true
			rawLang = strings.ToLower(strings.TrimSpace(v))
		}
		rawCurrency, _ := firstFormValue(r, "reporting_currency")
		rawCurrency = strings.ToUpper(strings.TrimSpace(rawCurrency))
		rawIKZEMode := current.IKZELimitMode
		if v, ok := firstFormValue(r, "ikze_limit_mode"); ok {
			rawIKZEMode = strings.ToLower(strings.TrimSpace(v))
		}
		rawIKECustom := current.IKECustomLimit
		if v, ok := firstFormValue(r, "ike_custom_limit"); ok {
			rawIKECustom = strings.TrimSpace(v)
		}
		rawIKZECustom := current.IKZECustomLimit
		if v, ok := firstFormValue(r, "ikze_custom_limit"); ok {
			rawIKZECustom = strings.TrimSpace(v)
		}
		rawLiveQuotesEnabled := current.LiveQuotesEnabled
		if v, ok := lastFormValue(r, "live_quotes_enabled"); ok {
			rawLiveQuotesEnabled = parseCheckbox(v, true)
		}
		rawMarketHoursOnly := current.MarketHoursOnly
		if v, ok := lastFormValue(r, "market_hours_only"); ok {
			rawMarketHoursOnly = parseCheckbox(v, true)
		}
		rawLiveQuotesInterval := current.LiveQuotesIntervalMinutes
		rawLiveQuotesIntervalInvalid := false
		if v, ok := firstFormValue(r, "live_quotes_interval_minutes"); ok {
			parsed, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || parsed < 1 || parsed > 1440 {
				rawLiveQuotesIntervalInvalid = true
			} else {
				rawLiveQuotesInterval = parsed
			}
		}
		_, benchmarksMarkerPresent := r.PostForm["enabled_benchmarks_present"]
		rawSubmittedBenchmarks, benchmarksFieldPresent := r.PostForm["enabled_benchmarks"]
		benchmarksSubmitted := benchmarksMarkerPresent || benchmarksFieldPresent
		rawEnabledBenchmarks := append([]string(nil), current.EnabledBenchmarks...)
		var invalidBenchmarks []string
		if benchmarksSubmitted {
			valid, invalid := benchmarks.NormalizeKeys(rawSubmittedBenchmarks)
			rawEnabledBenchmarks = valid
			invalidBenchmarks = invalid
		}

		fieldErrors := map[string]string{}
		if rawLangPresent {
			if rawLang != db.UILanguageEN && rawLang != db.UILanguagePL {
				fieldErrors["ui_language"] = fmt.Sprintf("Input should be 'en' or 'pl' (got %q)", rawLang)
			}
		}
		if !slices.Contains(db.ValidReportingCurrencies, rawCurrency) {
			fieldErrors["reporting_currency"] = fmt.Sprintf("Input should be one of: %s (got %q)", strings.Join(db.ValidReportingCurrencies, ", "), rawCurrency)
		}
		if !slices.Contains(db.ValidIKZELimitModes, rawIKZEMode) {
			fieldErrors["ikze_limit_mode"] = fmt.Sprintf("Input should be one of: %s (got %q)", strings.Join(db.ValidIKZELimitModes, ", "), rawIKZEMode)
		}
		validateCustomLimitField := func(field, value string) string {
			if value == "" {
				return ""
			}
			parsed, err := db.ParseDecimalValue(value, field, 2, false, true, nil)
			if err != nil {
				fieldErrors[field] = "Enter a non-negative PLN amount with at most 2 decimal places."
				return value
			}
			return parsed.StringFixed(2)
		}
		rawIKECustom = validateCustomLimitField("ike_custom_limit", rawIKECustom)
		rawIKZECustom = validateCustomLimitField("ikze_custom_limit", rawIKZECustom)
		if rawLiveQuotesIntervalInvalid {
			fieldErrors["live_quotes_interval_minutes"] = "Interval must be between 1 and 1440 minutes."
		}
		if len(invalidBenchmarks) > 0 {
			fieldErrors["enabled_benchmarks"] = fmt.Sprintf("Unknown benchmark selection: %s", strings.Join(invalidBenchmarks, ", "))
		}

		renderValidationError := func(errs map[string]string) {
			banner := Banner{
				Level:       "error",
				Title:       s.Translator().Translate(lang, "settings.banner_error_title"),
				Message:     s.Translator().Translate(lang, "settings.banner_error_msg"),
				Dismissible: true,
			}
			form := settingsFormValues{
				UILanguage:                cmp.Or(rawLang, current.UILanguage),
				ReportingCurrency:         cmp.Or(rawCurrency, current.ReportingCurrency),
				IKZELimitMode:             cmp.Or(rawIKZEMode, current.IKZELimitMode),
				IKECustomLimit:            rawIKECustom,
				IKZECustomLimit:           rawIKZECustom,
				LiveQuotesEnabled:         rawLiveQuotesEnabled,
				LiveQuotesIntervalMinutes: rawLiveQuotesInterval,
				MarketHoursOnly:           rawMarketHoursOnly,
				EnabledBenchmarks:         rawEnabledBenchmarks,
			}
			data := buildSettingsContext(s, lang, form, &banner, errs, isHtmx, s.YFinanceAvailable())
			s.RenderPageOrPartial(w, r, "settings", "settings_form", data, http.StatusUnprocessableEntity)
		}

		if len(fieldErrors) > 0 {
			renderValidationError(fieldErrors)
			return
		}

		update := db.MarketDataSettingsUpdate{
			MarketDataProvider:        db.DefaultMarketDataProvider,
			ReportingCurrency:         rawCurrency,
			UILanguage:                rawLang,
			IKZELimitMode:             rawIKZEMode,
			IKECustomLimit:            rawIKECustom,
			IKZECustomLimit:           rawIKZECustom,
			LiveQuotesEnabled:         rawLiveQuotesEnabled,
			LiveQuotesIntervalMinutes: rawLiveQuotesInterval,
			MarketHoursOnly:           rawMarketHoursOnly,
		}
		if benchmarksSubmitted {
			update.EnabledBenchmarks = rawEnabledBenchmarks
		}
		if err := ensureSettingsTable(r, mgr); err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		var saved db.MarketDataSettings
		saveErr := mgr.WithQueries(func(q *sqlcdb.Queries) error {
			var err error
			saved, err = db.SaveMarketDataSettings(r.Context(), q, update)
			return err
		})
		if saveErr != nil {
			msg := saveErr.Error()
			field := "reporting_currency"
			switch {
			case strings.Contains(msg, "ui_language"):
				field = "ui_language"
			case strings.Contains(msg, "ikze_limit_mode"):
				field = "ikze_limit_mode"
			case strings.Contains(msg, "ike_custom_limit"):
				field = "ike_custom_limit"
			case strings.Contains(msg, "ikze_custom_limit"):
				field = "ikze_custom_limit"
			case strings.Contains(msg, "enabled_benchmarks"):
				field = "enabled_benchmarks"
			}
			renderValidationError(map[string]string{field: msg})
			return
		}

		mgr.NotifyWrite()
		mgr.SetCachedUILanguage(saved.UILanguage)
		languageChanged := saved.UILanguage != current.UILanguage
		activeLang := saved.UILanguage
		banner := Banner{Level: "success", Title: s.Translator().Translate(activeLang, "settings.banner_saved_title"), Message: s.Translator().Translate(activeLang, "settings.banner_saved_msg"), Dismissible: true}
		data := buildSettingsContext(s, activeLang, formFromSettings(saved), &banner, nil, isHtmx, s.YFinanceAvailable())
		if isHtmx && languageChanged {
			w.Header().Set("HX-Refresh", "true")
		}
		s.RenderPageOrPartial(w, r, "settings", "settings_form", data, http.StatusOK)
	}
}
