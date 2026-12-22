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

func unifiedGenericMappingFromProfile(mapping imports.GenericCSVMapping, profile imports.BrokerProfile, savePreset bool) unifiedGenericMappingView {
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
		defaultCurrency = profile.DefaultCurrency
	}
	sourceSlug := mapping.SourceSlug
	if strings.TrimSpace(sourceSlug) == "" {
		sourceSlug = profile.SourceSlug
	}
	brokerName := mapping.BrokerName
	if strings.TrimSpace(brokerName) == "" {
		brokerName = profile.BrokerName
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
		PresetID:        profile.ID,
		PresetName:      mapping.PresetName,
		BrokerName:      brokerName,
		SourceSlug:      sourceSlug,
		SavePreset:      savePreset,
	}
}

func (h *crudHandlers) handleUnifiedGenericPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	input, err := parseUnifiedInput(w, r)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_generic_preview_title", err)
		return
	}
	mapping := genericMappingFromRequest(r)
	profile, err := imports.BuildGenericCSVProfile(mapping)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_generic_mapping_title", err)
		return
	}
	imp, err := imports.NewDeclarativeImporter(profile)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_generic_mapping_title", err)
		return
	}
	preview, err := imp.Preview(ctx, h.mgr.ReadDB(), input.Files, imports.PreviewOptions{
		AccountID:  input.AccountID,
		TaxWrapper: input.TaxWrapper,
	})
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusUnprocessableEntity, "import.err_generic_preview_title", err)
		return
	}
	view := unifiedPreviewToView(preview, 100)
	data := h.unifiedContext(ctx, profile.ID, input.AccountID, input.TaxWrapper, input.FilesPayload, view, nil, nil)
	data["generic_mapping"] = unifiedGenericMappingFromProfile(mapping, profile, genericSavePresetRequested(r))
	for _, file := range input.Files {
		if file.Format == imports.FileFormatCSV && len(file.Tables) > 0 && len(file.Tables[0].Rows) > 0 {
			data["generic_columns"] = genericColumnOptions(file.Tables[0].Rows[0])
			break
		}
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
	mapping := genericMappingFromRequest(r)
	profile, err := imports.BuildGenericCSVProfile(mapping)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_generic_mapping_title", err)
		return
	}
	imp, err := imports.NewDeclarativeImporter(profile)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_generic_mapping_title", err)
		return
	}
	result, err := imp.Commit(ctx, h.mgr, input.Files, imports.CommitOptions{
		AccountID:  input.AccountID,
		TaxWrapper: input.TaxWrapper,
	})
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusUnprocessableEntity, "import.err_generic_commit_title", err)
		return
	}
	if genericSavePresetRequested(r) {
		if err := imports.SaveCustomProfile(ctx, h.mgr, profile); err != nil {
			h.renderUnifiedError(w, r, http.StatusInternalServerError, "import.err_preset_save_title", err)
			return
		}
	}
	view := unifiedResultToView(result)
	view.PriceSyncTriggered, view.PriceSyncSkippedRunning, view.PriceSyncError = h.triggerPostImportPriceSync(ctx, result.CreatedInstruments)
	banner := h.unifiedCommitBanner(ctx, result, view)
	data := h.unifiedContext(ctx, profile.ID, input.AccountID, input.TaxWrapper, "", nil, view, banner)
	h.s.RenderPageOrPartial(w, r, "import_unified", "import_unified_preview", data, http.StatusOK)
}

func (h *crudHandlers) handleGenericProfileSave(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	ctx := r.Context()
	tr := h.s.Translator().TranslateForLang(LangFromContext(ctx))
	mapping := genericMappingFromRequest(r)
	if mapping.PresetID == "" && mapping.PresetName == "" && mapping.BrokerName == "" {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_preset_save_title", importErr("Preset name is required."))
		return
	}
	profile, err := imports.BuildGenericCSVProfile(mapping)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_preset_save_title", err)
		return
	}
	if err := imports.SaveCustomProfile(ctx, h.mgr, profile); err != nil {
		h.renderUnifiedError(w, r, http.StatusInternalServerError, "import.err_preset_save_title", err)
		return
	}
	if IsHtmxRequest(r) {
		data := h.unifiedContext(ctx, profile.ID, nil, "", "", nil, nil, &Banner{Level: "success", Title: tr("import.unified_preset_saved_title"), Message: profile.Name, Dismissible: true})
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
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_preset_delete_title", importErr("Preset ID is required."))
		return
	}
	if err := imports.DeleteCustomProfile(ctx, h.mgr, profileID); err != nil {
		h.renderUnifiedError(w, r, http.StatusInternalServerError, "import.err_preset_delete_title", err)
		return
	}
	if IsHtmxRequest(r) {
		data := h.unifiedContext(ctx, "", nil, "", "", nil, nil, &Banner{Level: "info", Title: tr("import.unified_preset_deleted_title"), Message: profileID, Dismissible: true})
		h.s.RenderPartial(w, r, "unified_presets", data, http.StatusOK)
		return
	}
	http.Redirect(w, r, "/import", http.StatusSeeOther)
}
