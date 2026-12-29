package web

import (
	"fmt"
	"net/http"
	"strings"

	"pingfin/internal/benchmarks"
	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

type settingsBenchmarkSection struct {
	EnabledBenchmarks []db.BenchmarkConfig
	Presets           []settingsBenchmarkPreset
	CapReached        bool
	FieldError        string
}

type settingsBenchmarkPreset struct {
	Key      string
	Label    string
	Ticker   string
	Symbol   string
	Currency string
}

func buildBenchmarkSection(tr *Translator, lang string, enabled []db.BenchmarkConfig, fieldError string) settingsBenchmarkSection {
	if enabled == nil {
		enabled = []db.BenchmarkConfig{}
	}
	presets := make([]settingsBenchmarkPreset, 0, len(benchmarks.All()))
	for _, def := range benchmarks.All() {
		label := def.FallbackEN
		if def.LabelKey != "" {
			if translated := tr.Translate(lang, def.LabelKey); translated != "" && translated != def.LabelKey {
				label = translated
			}
		}
		presets = append(presets, settingsBenchmarkPreset{
			Key:      def.Key,
			Label:    label,
			Ticker:   def.Ticker,
			Symbol:   def.YFinanceSymbol,
			Currency: def.Currency,
		})
	}
	return settingsBenchmarkSection{
		EnabledBenchmarks: enabled,
		Presets:           presets,
		CapReached:        len(enabled) >= db.MaxBenchmarks,
		FieldError:        fieldError,
	}
}

func findCatalogPresetBySymbol(symbol string) (benchmarks.Definition, bool) {
	trimmed := strings.TrimSpace(symbol)
	if trimmed == "" {
		return benchmarks.Definition{}, false
	}
	for _, def := range benchmarks.All() {
		if strings.EqualFold(def.YFinanceSymbol, trimmed) {
			return def, true
		}
	}
	return benchmarks.Definition{}, false
}

func benchmarkUpdateFromCurrent(current db.MarketDataSettings, enabled []db.BenchmarkConfig) db.MarketDataSettingsUpdate {
	return db.MarketDataSettingsUpdate{
		MarketDataProvider:        current.MarketDataProvider,
		ReportingCurrency:         current.ReportingCurrency,
		UILanguage:                current.UILanguage,
		IKZELimitMode:             current.IKZELimitMode,
		IKECustomLimit:            current.IKECustomLimit,
		IKZECustomLimit:           current.IKZECustomLimit,
		LiveQuotesEnabled:         current.LiveQuotesEnabled,
		LiveQuotesIntervalMinutes: current.LiveQuotesIntervalMinutes,
		MarketHoursOnly:           current.MarketHoursOnly,
		EnabledBenchmarks:         enabled,
	}
}

func saveBenchmarksAndRender(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request, isHtmx bool, lang string, enabled []db.BenchmarkConfig) {
	current := loadSettingsSafeCtx(r, mgr)
	update := benchmarkUpdateFromCurrent(current, enabled)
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
		writeJSONDetail(w, http.StatusUnprocessableEntity, saveErr.Error())
		return
	}
	mgr.NotifyWrite()
	banner := Banner{Level: "success", Title: s.Translator().Translate(lang, "settings.banner_saved_title"), Message: s.Translator().Translate(lang, "settings.banner_saved_msg"), Dismissible: true}
	data := buildSettingsContext(s, lang, formFromSettings(saved), &banner, nil, isHtmx, s.YFinanceAvailable())
	s.RenderPageOrPartial(w, r, "settings", "settings_benchmarks", data, http.StatusOK)
}

func handlePostBenchmarksAdd(s *Server, mgr *db.DBManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		isHtmx := IsHtmxRequest(r)
		lang := LangFromContext(r.Context())
		if err := r.ParseForm(); err != nil {
			writeJSONDetail(w, http.StatusBadRequest, err.Error())
			return
		}
		current := loadSettingsSafeCtx(r, mgr)

		symbol := strings.TrimSpace(r.PostForm.Get("symbol"))
		label := strings.TrimSpace(r.PostForm.Get("label"))
		preset, isPreset := findCatalogPresetBySymbol(symbol)

		fieldError := ""
		enabled := append([]db.BenchmarkConfig(nil), current.EnabledBenchmarks...)
		if symbol == "" {
			fieldError = "Symbol is required."
		} else if !db.BenchmarkSymbolValid(symbol) {
			fieldError = fmt.Sprintf("Invalid benchmark symbol %q.", symbol)
		} else {
			for _, existing := range enabled {
				if strings.EqualFold(existing.Symbol, symbol) || (isPreset && strings.EqualFold(existing.Key, preset.Key)) {
					fieldError = fmt.Sprintf("Benchmark %q is already configured.", symbol)
					break
				}
			}
		}
		if fieldError == "" && len(enabled) >= db.MaxBenchmarks {
			fieldError = fmt.Sprintf("Maximum of %d benchmarks reached.", db.MaxBenchmarks)
		}
		if fieldError == "" {
			var cfg db.BenchmarkConfig
			if isPreset {
				presetLabel := label
				if presetLabel == "" {
					presetLabel = preset.FallbackEN
				} else if preset.LabelKey != "" {
					if translated := s.Translator().Translate(lang, preset.LabelKey); translated == presetLabel {
						presetLabel = preset.FallbackEN
					}
				}
				cfg = db.BenchmarkConfig{
					Key:      preset.Key,
					Symbol:   preset.YFinanceSymbol,
					Label:    presetLabel,
					Currency: preset.Currency,
				}
			} else {
				cfg = db.BenchmarkConfig{
					Key:      strings.ToLower(symbol),
					Symbol:   symbol,
					Label:    label,
					Currency: "",
				}
				if cfg.Label == "" {
					cfg.Label = symbol
				}
			}
			enabled = append(enabled, cfg)
		}

		if fieldError != "" {
			writeHTMXBenchmarkError(w, r, s, lang, current, fieldError, isHtmx)
			return
		}
		saveBenchmarksAndRender(s, mgr, w, r, isHtmx, lang, enabled)
	}
}

func handlePostBenchmarksDelete(s *Server, mgr *db.DBManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		isHtmx := IsHtmxRequest(r)
		lang := LangFromContext(r.Context())
		if err := r.ParseForm(); err != nil {
			writeJSONDetail(w, http.StatusBadRequest, err.Error())
			return
		}
		current := loadSettingsSafeCtx(r, mgr)
		key := strings.TrimSpace(r.PostForm.Get("key"))

		enabled := make([]db.BenchmarkConfig, 0, len(current.EnabledBenchmarks))
		for _, cfg := range current.EnabledBenchmarks {
			if cfg.Key == key {
				continue
			}
			enabled = append(enabled, cfg)
		}
		if len(enabled) == len(current.EnabledBenchmarks) {
			writeHTMXBenchmarkError(w, r, s, lang, current, "Benchmark not found.", isHtmx)
			return
		}
		if err := ensureSettingsTable(r, mgr); err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		update := benchmarkUpdateFromCurrent(current, enabled)
		var saved db.MarketDataSettings
		err := mgr.WithWriteTx(r.Context(), func(q *sqlcdb.Queries) error {
			var txErr error
			saved, txErr = db.SaveMarketDataSettings(r.Context(), q, update)
			if txErr != nil {
				return txErr
			}
			return q.DeleteBenchmarkPrices(r.Context(), key)
		})
		if err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		mgr.NotifyWrite()
		banner := Banner{Level: "success", Title: s.Translator().Translate(lang, "settings.banner_saved_title"), Message: s.Translator().Translate(lang, "settings.banner_saved_msg"), Dismissible: true}
		data := buildSettingsContext(s, lang, formFromSettings(saved), &banner, nil, isHtmx, s.YFinanceAvailable())
		s.RenderPageOrPartial(w, r, "settings", "settings_benchmarks", data, http.StatusOK)
	}
}

func writeHTMXBenchmarkError(w http.ResponseWriter, r *http.Request, s *Server, lang string, current db.MarketDataSettings, fieldError string, isHtmx bool) {
	banner := Banner{Level: "error", Title: s.Translator().Translate(lang, "settings.banner_error_title"), Message: s.Translator().Translate(lang, "settings.banner_error_msg"), Dismissible: true}
	data := buildSettingsContext(s, lang, formFromSettings(current), &banner, map[string]string{"benchmarks": fieldError}, isHtmx, s.YFinanceAvailable())
	if isHtmx {
		setHTMXStatusBannerHeaders(w)
	}
	s.RenderPageOrPartial(w, r, "settings", "settings_benchmarks", data, http.StatusUnprocessableEntity)
}
