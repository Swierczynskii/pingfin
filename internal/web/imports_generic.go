package web

import (
	"fmt"
	"net/http"
	"strings"

	"pingfin/internal/imports"
)

type unifiedGenericMappingView struct {
	Active          bool
	DateCol         string
	DateLayout      string
	DecimalLocale   string
	ActionCol       string
	DefaultTxType   string
	TickerCol       string
	ISINCol         string
	NameCol         string
	QuantityCol     string
	UnitPriceCol    string
	GrossAmountCol  string
	FeeCol          string
	TaxCol          string
	NetAmountCol    string
	CurrencyCol     string
	DefaultCurrency string
	NotesCol        string
	ExternalIDCol   string
	PresetID        string
	PresetName      string
	BrokerName      string
	SourceSlug      string
	SavePreset      bool
}

type unifiedColumnOption struct {
	Value string
	Label string
}

func genericHeaderRowIndex(rows [][]string) int {
	limit := len(rows)
	if limit > 15 {
		limit = 15
	}
	best := -1
	bestCount := 1
	for i := 0; i < limit; i++ {
		count := 0
		for _, cell := range rows[i] {
			if strings.TrimSpace(cell) != "" {
				count++
			}
		}
		if count > bestCount {
			bestCount = count
			best = i
		}
	}
	if best < 0 {
		return 0
	}
	return best
}

func selectGenericTargetFiles(files []imports.ExtractedFile, targetName string) ([]imports.ExtractedFile, error) {
	targetName = strings.TrimSpace(targetName)
	if targetName == "" {
		for _, file := range files {
			if file.Format == imports.FileFormatCSV {
				return []imports.ExtractedFile{file}, nil
			}
		}
		return nil, importErr("Generic CSV mapping requires a CSV file.")
	}
	for _, file := range files {
		if file.Format == imports.FileFormatCSV && file.Filename == targetName {
			return []imports.ExtractedFile{file}, nil
		}
	}
	return nil, importErr(fmt.Sprintf("Generic CSV mapping could not find CSV file %s.", targetName))
}

func genericColumnOptions(headers []string) []unifiedColumnOption {
	normalized := make([]string, len(headers))
	counts := map[string]int{}
	for i, header := range headers {
		norm := imports.NormalizeImportHeader(header)
		normalized[i] = norm
		if norm == "" {
			continue
		}
		counts[norm]++
	}
	seen := map[string]int{}
	out := make([]unifiedColumnOption, 0, len(headers))
	for i, header := range headers {
		trimmed := strings.TrimSpace(header)
		norm := normalized[i]
		if norm == "" {
			continue
		}
		idx := seen[norm]
		seen[norm] = idx + 1
		needsOccurrence := counts[norm] > 1 || strings.Contains(norm, "#")
		if !needsOccurrence {
			out = append(out, unifiedColumnOption{Value: trimmed, Label: trimmed})
			continue
		}
		label := trimmed
		if counts[norm] > 1 {
			label = fmt.Sprintf("%s (#%d)", trimmed, idx+1)
		}
		out = append(out, unifiedColumnOption{
			Value: fmt.Sprintf("%s#%d", norm, idx),
			Label: label,
		})
	}
	return out
}

func genericFormValue(r *http.Request, key string) string {
	return strings.TrimSpace(r.FormValue(key))
}

func genericSavePresetRequested(r *http.Request) bool {
	switch strings.ToLower(genericFormValue(r, "save_preset")) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

func genericMappingFromRequest(r *http.Request) imports.GenericCSVMapping {
	return imports.GenericCSVMapping{
		PresetID:        genericFormValue(r, "preset_id"),
		PresetName:      genericFormValue(r, "preset_name"),
		BrokerName:      genericFormValue(r, "broker_name"),
		SourceSlug:      genericFormValue(r, "source_slug"),
		DefaultCurrency: genericFormValue(r, "default_currency"),
		DateLayout:      genericFormValue(r, "date_layout"),
		DecimalLocale:   genericFormValue(r, "decimal_locale"),
		DateCol:         genericFormValue(r, "date_col"),
		ActionCol:       genericFormValue(r, "action_col"),
		DefaultTxType:   genericFormValue(r, "default_tx_type"),
		TickerCol:       genericFormValue(r, "ticker_col"),
		ISINCol:         genericFormValue(r, "isin_col"),
		NameCol:         genericFormValue(r, "name_col"),
		QuantityCol:     genericFormValue(r, "quantity_col"),
		UnitPriceCol:    genericFormValue(r, "unit_price_col"),
		GrossAmountCol:  genericFormValue(r, "gross_amount_col"),
		FeeCol:          genericFormValue(r, "fee_col"),
		TaxCol:          genericFormValue(r, "tax_col"),
		NetAmountCol:    genericFormValue(r, "net_amount_col"),
		CurrencyCol:     genericFormValue(r, "currency_col"),
		NotesCol:        genericFormValue(r, "notes_col"),
		ExternalIDCol:   genericFormValue(r, "external_id_col"),
	}
}

func unifiedGenericMappingFromMapping(mapping imports.GenericCSVMapping, savePreset bool) unifiedGenericMappingView {
	dateLayout := mapping.DateLayout
	if strings.TrimSpace(dateLayout) == "" {
		dateLayout = "auto"
	}
	decimalLocale := mapping.DecimalLocale
	if strings.TrimSpace(decimalLocale) == "" {
		decimalLocale = "auto"
	}
	defaultCurrency := mapping.DefaultCurrency
	if strings.TrimSpace(defaultCurrency) == "" {
		defaultCurrency = "PLN"
	}
	return unifiedGenericMappingView{
		Active:          true,
		DateCol:         mapping.DateCol,
		DateLayout:      dateLayout,
		DecimalLocale:   decimalLocale,
		ActionCol:       mapping.ActionCol,
		DefaultTxType:   mapping.DefaultTxType,
		TickerCol:       mapping.TickerCol,
		ISINCol:         mapping.ISINCol,
		NameCol:         mapping.NameCol,
		QuantityCol:     mapping.QuantityCol,
		UnitPriceCol:    mapping.UnitPriceCol,
		GrossAmountCol:  mapping.GrossAmountCol,
		FeeCol:          mapping.FeeCol,
		TaxCol:          mapping.TaxCol,
		NetAmountCol:    mapping.NetAmountCol,
		CurrencyCol:     mapping.CurrencyCol,
		DefaultCurrency: defaultCurrency,
		NotesCol:        mapping.NotesCol,
		ExternalIDCol:   mapping.ExternalIDCol,
		PresetID:        mapping.PresetID,
		PresetName:      mapping.PresetName,
		BrokerName:      mapping.BrokerName,
		SourceSlug:      mapping.SourceSlug,
		SavePreset:      savePreset,
	}
}

func unifiedGenericMappingFromProfile(mapping imports.GenericCSVMapping, profile imports.BrokerProfile, savePreset bool) unifiedGenericMappingView {
	view := unifiedGenericMappingFromMapping(mapping, savePreset)
	if strings.TrimSpace(mapping.DefaultCurrency) == "" {
		view.DefaultCurrency = profile.DefaultCurrency
	}
	if strings.TrimSpace(mapping.SourceSlug) == "" {
		view.SourceSlug = profile.SourceSlug
	}
	if strings.TrimSpace(mapping.BrokerName) == "" {
		view.BrokerName = profile.BrokerName
	}
	view.PresetID = profile.ID
	return view
}

func (h *crudHandlers) renderUnifiedGenericError(w http.ResponseWriter, r *http.Request, status int, titleKey string, err error, input *unifiedInput, target imports.ExtractedFile, mapping imports.GenericCSVMapping, savePreset bool) {
	view := unifiedUnrecognizedView(target)
	data := h.unifiedContext(r, "generic_csv", input.AccountID, input.TaxWrapper, input.FilesPayload, view, nil, nil)
	data["generic_mapping"] = unifiedGenericMappingFromMapping(mapping, savePreset)
	if len(target.Tables) > 0 && len(target.Tables[0].Rows) > 0 {
		rows := target.Tables[0].Rows
		data["generic_columns"] = genericColumnOptions(rows[genericHeaderRowIndex(rows)])
	}
	h.renderUnifiedErrorWithContext(w, r, status, titleKey, err, data)
}

func (h *crudHandlers) handleUnifiedGenericPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	input, err := parseUnifiedInput(w, r)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_generic_preview_title", err)
		return
	}
	targetFiles, err := selectGenericTargetFiles(input.Files, genericFormValue(r, "target_file"))
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_generic_preview_title", err)
		return
	}
	target := targetFiles[0]
	mapping := genericMappingFromRequest(r)
	savePreset := genericSavePresetRequested(r)
	profile, err := imports.BuildGenericCSVProfile(mapping)
	if err != nil {
		h.renderUnifiedGenericError(w, r, http.StatusBadRequest, "import.err_generic_mapping_title", err, input, target, mapping, savePreset)
		return
	}
	imp, err := imports.NewDeclarativeImporter(profile)
	if err != nil {
		h.renderUnifiedGenericError(w, r, http.StatusBadRequest, "import.err_generic_mapping_title", err, input, target, mapping, savePreset)
		return
	}
	preview, err := imp.Preview(ctx, h.mgr.ReadDB(), targetFiles, imports.PreviewOptions{
		AccountID:  input.AccountID,
		TaxWrapper: input.TaxWrapper,
	})
	if err != nil {
		h.renderUnifiedGenericError(w, r, http.StatusUnprocessableEntity, "import.err_generic_preview_title", err, input, target, mapping, savePreset)
		return
	}
	view := unifiedPreviewToView(preview, 100)
	view.SampleFilename = target.Filename
	data := h.unifiedContext(r, profile.ID, input.AccountID, input.TaxWrapper, input.FilesPayload, view, nil, nil)
	data["generic_mapping"] = unifiedGenericMappingFromProfile(mapping, profile, savePreset)
	if len(target.Tables) > 0 && len(target.Tables[0].Rows) > 0 {
		rows := target.Tables[0].Rows
		data["generic_columns"] = genericColumnOptions(rows[genericHeaderRowIndex(rows)])
	}
	h.s.RenderPageOrPartial(w, r, "import_unified", "import_unified_preview", data, http.StatusOK)
}

func (h *crudHandlers) handleUnifiedGenericCommit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	input, err := parseUnifiedInput(w, r)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_generic_commit_title", err)
		return
	}
	targetFiles, err := selectGenericTargetFiles(input.Files, genericFormValue(r, "target_file"))
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_generic_commit_title", err)
		return
	}
	target := targetFiles[0]
	mapping := genericMappingFromRequest(r)
	savePreset := genericSavePresetRequested(r)
	profile, err := imports.BuildGenericCSVProfile(mapping)
	if err != nil {
		h.renderUnifiedGenericError(w, r, http.StatusBadRequest, "import.err_generic_mapping_title", err, input, target, mapping, savePreset)
		return
	}
	imp, err := imports.NewDeclarativeImporter(profile)
	if err != nil {
		h.renderUnifiedGenericError(w, r, http.StatusBadRequest, "import.err_generic_mapping_title", err, input, target, mapping, savePreset)
		return
	}
	commitOpts := imports.CommitOptions{
		AccountID:  input.AccountID,
		TaxWrapper: input.TaxWrapper,
	}
	if savePreset {
		commitOpts.CustomProfile = &profile
	}
	result, err := imp.Commit(ctx, h.mgr, targetFiles, commitOpts)
	if err != nil {
		h.renderUnifiedGenericError(w, r, http.StatusUnprocessableEntity, "import.err_generic_commit_title", err, input, target, mapping, savePreset)
		return
	}
	view := unifiedResultToView(result)
	view.PriceSyncTriggered, view.PriceSyncSkippedRunning, view.PriceSyncError = h.triggerPostImportPriceSync(ctx, result.CreatedInstruments)
	banner := h.unifiedCommitBanner(ctx, result, view)
	data := h.unifiedContext(r, profile.ID, input.AccountID, input.TaxWrapper, "", nil, view, banner)
	h.s.RenderPageOrPartial(w, r, "import_unified", "import_unified_preview", data, http.StatusOK)
}

func (h *crudHandlers) renderUnifiedPresetError(w http.ResponseWriter, r *http.Request, status int, titleKey string, err error) {
	banner, status := h.unifiedErrorBanner(r, status, titleKey, err)
	data := h.unifiedContext(r, "", nil, "", "", nil, nil, nil)
	applyUnifiedBanner(data, banner, r)
	if IsHtmxRequest(r) {
		h.s.RenderPartial(w, r, "unified_presets", data, status)
		return
	}
	h.s.RenderPageOrPartial(w, r, "import_unified", "import_unified_preview", data, status)
}

func (h *crudHandlers) handleGenericProfileSave(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	ctx := r.Context()
	tr := h.s.Translator().TranslateForLang(LangFromContext(ctx))
	mapping := genericMappingFromRequest(r)
	if mapping.PresetID == "" && mapping.PresetName == "" && mapping.BrokerName == "" {
		h.renderUnifiedPresetError(w, r, http.StatusBadRequest, "import.err_preset_save_title", importErr("Preset name is required."))
		return
	}
	profile, err := imports.BuildGenericCSVProfile(mapping)
	if err != nil {
		h.renderUnifiedPresetError(w, r, http.StatusBadRequest, "import.err_preset_save_title", err)
		return
	}
	if err := imports.SaveCustomProfile(ctx, h.mgr, profile); err != nil {
		h.renderUnifiedPresetError(w, r, http.StatusInternalServerError, "import.err_preset_save_title", err)
		return
	}
	if IsHtmxRequest(r) {
		data := h.unifiedContext(r, profile.ID, nil, "", "", nil, nil, &Banner{Level: "success", Title: tr("import.unified_preset_saved_title"), Message: profile.Name, Dismissible: true})
		h.s.RenderPartial(w, r, "unified_presets", data, http.StatusOK)
		return
	}
	http.Redirect(w, r, "/import", http.StatusSeeOther)
}

func (h *crudHandlers) handleGenericProfileDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tr := h.s.Translator().TranslateForLang(LangFromContext(ctx))
	profileID := strings.TrimSpace(r.PathValue("id"))
	if profileID == "" {
		h.renderUnifiedPresetError(w, r, http.StatusBadRequest, "import.err_preset_delete_title", importErr("Preset ID is required."))
		return
	}
	if err := imports.DeleteCustomProfile(ctx, h.mgr, profileID); err != nil {
		h.renderUnifiedPresetError(w, r, http.StatusInternalServerError, "import.err_preset_delete_title", err)
		return
	}
	if IsHtmxRequest(r) {
		data := h.unifiedContext(r, "", nil, "", "", nil, nil, &Banner{Level: "info", Title: tr("import.unified_preset_deleted_title"), Message: profileID, Dismissible: true})
		h.s.RenderPartial(w, r, "unified_presets", data, http.StatusOK)
		return
	}
	http.Redirect(w, r, "/import", http.StatusSeeOther)
}
