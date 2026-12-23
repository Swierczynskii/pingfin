package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"pingfin/internal/etl"
	"pingfin/internal/imports"
)

const (
	unifiedMaxUploadBytes         int64 = 32 << 20
	unifiedMaxEncodedPayloadBytes int64 = 64 << 20
	unifiedMaxFiles                     = 10
	unifiedMaxSampleRows                = 5
	unifiedMaxPreviewRows               = 2000
)

type unifiedUploadFile struct {
	Filename   string `json:"filename"`
	ContentB64 string `json:"content_b64"`
}

type unifiedInput struct {
	Files        []imports.ExtractedFile
	FilesPayload string
	ProfileID    string
	AccountID    *int64
	TaxWrapper   string
}

type unifiedAssignment struct {
	file       imports.ExtractedFile
	imp        imports.Importer
	confidence int
}

type unrecognizedCSVError struct {
	File imports.ExtractedFile
}

func (e *unrecognizedCSVError) Error() string {
	return fmt.Sprintf("unrecognized CSV file %s", e.File.Filename)
}

func encodeUnifiedFilesPayload(raw []unifiedUploadFile) (string, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func decodeUnifiedFilesPayload(payload string) ([]unifiedUploadFile, error) {
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" {
		return nil, importErr("No encoded files payload provided.")
	}
	jsonBytes := []byte(trimmed)
	if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil {
		decodedTrimmed := bytes.TrimSpace(decoded)
		if len(decodedTrimmed) > 0 && (decodedTrimmed[0] == '[' || decodedTrimmed[0] == '{') {
			jsonBytes = decodedTrimmed
		}
	}
	var files []unifiedUploadFile
	if err := json.Unmarshal(jsonBytes, &files); err != nil || len(files) == 0 {
		var wrapped struct {
			Files []unifiedUploadFile `json:"files"`
		}
		if err2 := json.Unmarshal(jsonBytes, &wrapped); err2 != nil || len(wrapped.Files) == 0 {
			return nil, importErr("Invalid encoded files payload.")
		}
		files = wrapped.Files
	}
	if len(files) > unifiedMaxFiles {
		return nil, importErr(fmt.Sprintf("Too many files uploaded (maximum %d).", unifiedMaxFiles))
	}
	return files, nil
}

func parseUnifiedInput(w http.ResponseWriter, r *http.Request) (*unifiedInput, error) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	bodyLimit := unifiedMaxEncodedPayloadBytes
	if strings.Contains(ct, "multipart/form-data") {
		bodyLimit = unifiedMaxUploadBytes + (1 << 20)
	}
	r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
	var rawFiles []unifiedUploadFile
	if strings.Contains(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			if r.MultipartForm == nil {
				if strings.Contains(err.Error(), "request body too large") {
					return nil, importErr(fmt.Sprintf("Uploaded files exceed maximum total size of %d bytes.", unifiedMaxUploadBytes))
				}
				return nil, importErr("Malformed multipart/form-data upload payload.")
			}
		}
		headers := r.MultipartForm.File["files"]
		if len(headers) == 0 {
			headers = r.MultipartForm.File["file"]
		}
		if len(headers) > unifiedMaxFiles {
			return nil, importErr(fmt.Sprintf("Too many files uploaded (maximum %d).", unifiedMaxFiles))
		}
		for i, fh := range headers {
			f, err := fh.Open()
			if err != nil {
				return nil, fmt.Errorf("read uploaded file %s: %w", fh.Filename, err)
			}
			data, readErr := io.ReadAll(f)
			_ = f.Close()
			if readErr != nil {
				if strings.Contains(readErr.Error(), "request body too large") {
					return nil, importErr(fmt.Sprintf("Uploaded files exceed maximum total size of %d bytes.", unifiedMaxUploadBytes))
				}
				return nil, fmt.Errorf("read uploaded file %s: %w", fh.Filename, readErr)
			}
			name := importDisplayFilename(fh.Filename, fmt.Sprintf("upload_%d.csv", i+1))
			rawFiles = append(rawFiles, unifiedUploadFile{
				Filename:   name,
				ContentB64: base64.StdEncoding.EncodeToString(data),
			})
		}
	} else {
		if err := r.ParseForm(); err != nil {
			if strings.Contains(err.Error(), "request body too large") {
				return nil, importErr(fmt.Sprintf("Uploaded files exceed maximum total size of %d bytes.", unifiedMaxUploadBytes))
			}
			return nil, fmt.Errorf("parse form: %w", err)
		}
	}
	if len(rawFiles) == 0 {
		payload := strings.TrimSpace(r.FormValue("files_payload"))
		if payload == "" {
			return nil, importErr("Please select at least one file to import.")
		}
		decoded, err := decodeUnifiedFilesPayload(payload)
		if err != nil {
			return nil, err
		}
		rawFiles = decoded
	}
	if len(rawFiles) == 0 {
		return nil, importErr("Please select at least one file to import.")
	}
	if len(rawFiles) > unifiedMaxFiles {
		return nil, importErr(fmt.Sprintf("Too many files uploaded (maximum %d).", unifiedMaxFiles))
	}
	files := make([]imports.ExtractedFile, 0, len(rawFiles))
	canonicalRaw := make([]unifiedUploadFile, 0, len(rawFiles))
	var totalRawBytes int64
	for i, raw := range rawFiles {
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw.ContentB64))
		if err != nil {
			return nil, importErr(fmt.Sprintf("Invalid encoded content for file %s.", raw.Filename))
		}
		totalRawBytes += int64(len(data))
		if totalRawBytes > unifiedMaxUploadBytes {
			return nil, importErr(fmt.Sprintf("Uploaded files exceed maximum total size of %d bytes.", unifiedMaxUploadBytes))
		}
		name := importDisplayFilename(raw.Filename, fmt.Sprintf("upload_%d.csv", i+1))
		file, err := imports.ExtractFile(name, data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		files = append(files, file)
		canonicalRaw = append(canonicalRaw, unifiedUploadFile{
			Filename:   name,
			ContentB64: base64.StdEncoding.EncodeToString(data),
		})
	}
	filesPayload, err := encodeUnifiedFilesPayload(canonicalRaw)
	if err != nil {
		return nil, fmt.Errorf("encode files payload: %w", err)
	}
	profileID := strings.TrimSpace(r.FormValue("profile_id"))
	var accountID *int64
	if rawID := strings.TrimSpace(r.FormValue("account_id")); rawID != "" {
		id, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || id <= 0 {
			return nil, importErr("Invalid account selection.")
		}
		accountID = &id
	}
	taxWrapper := strings.ToUpper(strings.TrimSpace(r.FormValue("tax_wrapper")))
	switch taxWrapper {
	case "", "STANDARD", "IKE", "IKZE", "OKI":
	default:
		return nil, importErr(fmt.Sprintf("Invalid tax wrapper %q.", taxWrapper))
	}
	return &unifiedInput{
		Files:        files,
		FilesPayload: filesPayload,
		ProfileID:    profileID,
		AccountID:    accountID,
		TaxWrapper:   taxWrapper,
	}, nil
}

func resolveUnifiedAssignments(reg *imports.Registry, files []imports.ExtractedFile, profileID string) ([]unifiedAssignment, bool, error) {
	if profileID != "" {
		imp := reg.ImporterByID(profileID)
		if imp == nil {
			return nil, false, importErr(fmt.Sprintf("Unknown import profile %q.", profileID))
		}
		out := make([]unifiedAssignment, 0, len(files))
		for _, file := range files {
			out = append(out, unifiedAssignment{file: file, imp: imp, confidence: 100})
		}
		return out, false, nil
	}
	out := make([]unifiedAssignment, 0, len(files))
	ids := map[string]bool{}
	slugs := map[string]bool{}
	for _, file := range files {
		imp, conf, ok := reg.BestMatch(file)
		if !ok {
			if file.Format == imports.FileFormatCSV {
				return nil, false, &unrecognizedCSVError{File: file}
			}
			return nil, false, importErr(fmt.Sprintf("No import profile matched %s.", file.Filename))
		}
		out = append(out, unifiedAssignment{file: file, imp: imp, confidence: conf})
		ids[imp.ID()] = true
		slugs[imp.SourceSlug()] = true
	}
	combined := len(ids) > 1
	if combined && len(slugs) != 1 {
		return nil, false, importErr("Files matched different importers. Choose one profile explicitly.")
	}
	return out, combined, nil
}

func unifiedMinConfidence(assignments []unifiedAssignment) int {
	best := 0
	for i, a := range assignments {
		if i == 0 || a.confidence < best {
			best = a.confidence
		}
	}
	return best
}

func unifiedCombinedRows(assignments []unifiedAssignment) ([]*imports.CanonicalRow, string, string, string, error) {
	var rows []*imports.CanonicalRow
	ids := map[string]bool{}
	names := map[string]bool{}
	var slug string
	for i, a := range assignments {
		parsed, _, err := a.imp.Parse(a.file)
		if err != nil {
			return nil, "", "", "", err
		}
		for _, row := range parsed {
			if row != nil {
				row.FileOrdinal = i + 1
			}
		}
		rows = append(rows, parsed...)
		ids[a.imp.ID()] = true
		names[a.imp.DisplayName()] = true
		if slug == "" {
			slug = a.imp.SourceSlug()
		}
	}
	joinKeys := func(m map[string]bool, sep string) string {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return strings.Join(keys, sep)
	}
	return rows, joinKeys(ids, "+"), joinKeys(names, " + "), slug, nil
}

func unifiedUnrecognizedView(file imports.ExtractedFile) *unifiedPreviewView {
	view := &unifiedPreviewView{
		UnrecognizedCSV: true,
		SampleFilename:  file.Filename,
	}
	if len(file.Tables) == 0 {
		return view
	}
	table := file.Tables[0]
	view.SampleEncoding = table.Encoding
	if table.Delimiter != 0 {
		view.SampleDelimiter = string(table.Delimiter)
	}
	if len(table.Rows) > 0 {
		headerIdx := genericHeaderRowIndex(table.Rows)
		view.SampleHeaders = append([]string(nil), table.Rows[headerIdx]...)
		end := headerIdx + 1 + unifiedMaxSampleRows
		if end > len(table.Rows) {
			end = len(table.Rows)
		}
		for _, row := range table.Rows[headerIdx+1 : end] {
			view.SampleRows = append(view.SampleRows, append([]string(nil), row...))
		}
	}
	return view
}

func (h *crudHandlers) renderUnifiedError(w http.ResponseWriter, r *http.Request, status int, titleKey string, err error) {
	h.renderUnifiedErrorWithContext(w, r, status, titleKey, err, nil)
}

func (h *crudHandlers) renderUnifiedErrorWithContext(w http.ResponseWriter, r *http.Request, status int, titleKey string, err error, data map[string]any) {
	lang := LangFromContext(r.Context())
	tr := h.s.Translator().TranslateForLang(lang)
	message := err.Error()
	if status >= http.StatusInternalServerError || looksLikeInternalError(message) {
		message = tr("import.unified_internal_error")
		if status >= http.StatusInternalServerError {
			status = http.StatusInternalServerError
		} else {
			status = http.StatusUnprocessableEntity
		}
	}
	if status == http.StatusBadRequest {
		status = http.StatusUnprocessableEntity
	}
	banner := &Banner{Level: "error", Title: tr(titleKey), Message: message, Dismissible: true}
	if data == nil {
		data = h.unifiedContext(r.Context(), "", nil, "", "", nil, nil, nil)
	}
	setBanner(data, banner, "banner")
	h.s.RenderPageOrPartial(w, r, "import_unified", "import_unified_preview", data, status)
}

func (h *crudHandlers) handleUnifiedPage(w http.ResponseWriter, r *http.Request) {
	data := h.unifiedContext(r.Context(), "", nil, "", "", nil, nil, nil)
	h.s.RenderPartial(w, r, "import_unified", data, http.StatusOK)
}

func (h *crudHandlers) handleUnifiedPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	input, err := parseUnifiedInput(w, r)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_preview_title", err)
		return
	}
	if input.ProfileID == "generic_csv" {
		var target *imports.ExtractedFile
		for i := range input.Files {
			if input.Files[i].Format == imports.FileFormatCSV {
				target = &input.Files[i]
				break
			}
		}
		if target == nil {
			h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_preview_title", importErr("Generic CSV mapping requires a CSV file."))
			return
		}
		view := unifiedUnrecognizedView(*target)
		data := h.unifiedContext(ctx, "generic_csv", input.AccountID, input.TaxWrapper, input.FilesPayload, view, nil, nil)
		h.s.RenderPageOrPartial(w, r, "import_unified", "import_unified_preview", data, http.StatusOK)
		return
	}
	reg, err := imports.RegistryWithCustomProfiles(ctx, h.mgr.ReadQueries())
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusInternalServerError, "import.err_preview_title", err)
		return
	}
	assignments, combined, err := resolveUnifiedAssignments(reg, input.Files, input.ProfileID)
	if err != nil {
		var unrecognized *unrecognizedCSVError
		if errors.As(err, &unrecognized) {
			view := unifiedUnrecognizedView(unrecognized.File)
			data := h.unifiedContext(ctx, input.ProfileID, input.AccountID, input.TaxWrapper, input.FilesPayload, view, nil, nil)
			h.s.RenderPageOrPartial(w, r, "import_unified", "import_unified_preview", data, http.StatusOK)
			return
		}
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_preview_title", err)
		return
	}
	previewOpts := imports.PreviewOptions{AccountID: input.AccountID, TaxWrapper: input.TaxWrapper}
	var preview *imports.UnifiedPreview
	selectedProfile := input.ProfileID
	confidence := unifiedMinConfidence(assignments)
	if combined {
		rows, profileID, profileName, slug, err := unifiedCombinedRows(assignments)
		if err != nil {
			h.renderUnifiedError(w, r, http.StatusUnprocessableEntity, "import.err_preview_title", err)
			return
		}
		preview, err = imports.PreviewCanonicalRows(ctx, h.mgr.ReadDB(), profileID, profileName, slug, rows, previewOpts)
		if err != nil {
			h.renderUnifiedError(w, r, http.StatusUnprocessableEntity, "import.err_preview_title", err)
			return
		}
	} else {
		files := append([]imports.ExtractedFile(nil), input.Files...)
		imp := assignments[0].imp
		preview, err = imp.Preview(ctx, h.mgr.ReadDB(), files, previewOpts)
		if err != nil {
			h.renderUnifiedError(w, r, http.StatusUnprocessableEntity, "import.err_preview_title", err)
			return
		}
		if selectedProfile == "" {
			selectedProfile = imp.ID()
		}
	}
	view := unifiedPreviewToView(preview, confidence)
	data := h.unifiedContext(ctx, selectedProfile, input.AccountID, input.TaxWrapper, input.FilesPayload, view, nil, nil)
	h.s.RenderPageOrPartial(w, r, "import_unified", "import_unified_preview", data, http.StatusOK)
}

func (h *crudHandlers) triggerPostImportPriceSync(ctx context.Context, createdInstruments int) (triggered, skippedRunning bool, softError string) {
	if createdInstruments <= 0 || h.s == nil || h.s.etlRunner == nil {
		return false, false, ""
	}
	status, err := h.s.etlStatus(ctx)
	if err != nil {
		return false, false, err.Error()
	}
	if status.IsRunning {
		return false, true, ""
	}
	if _, err := h.s.etlRunner(h.s.cfg.DBPath, etl.JobPrices, etl.TriggerUI); err != nil {
		return false, false, err.Error()
	}
	return true, false, ""
}

func (h *crudHandlers) handleUnifiedCommit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	input, err := parseUnifiedInput(w, r)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_commit_title", err)
		return
	}
	if input.ProfileID == "generic_csv" {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_commit_title", importErr("Submit the Generic CSV column mapping to commit."))
		return
	}
	reg, err := imports.RegistryWithCustomProfiles(ctx, h.mgr.ReadQueries())
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusInternalServerError, "import.err_commit_title", err)
		return
	}
	assignments, combined, err := resolveUnifiedAssignments(reg, input.Files, input.ProfileID)
	if err != nil {
		h.renderUnifiedError(w, r, http.StatusBadRequest, "import.err_commit_title", err)
		return
	}
	commitOpts := imports.CommitOptions{AccountID: input.AccountID, TaxWrapper: input.TaxWrapper}
	var result *imports.UnifiedCommitResult
	if combined {
		rows, profileID, profileName, slug, err := unifiedCombinedRows(assignments)
		if err != nil {
			h.renderUnifiedError(w, r, http.StatusUnprocessableEntity, "import.err_commit_title", err)
			return
		}
		result, err = imports.CommitCanonicalRows(ctx, h.mgr, profileID, profileName, slug, rows, commitOpts)
		if err != nil {
			h.renderUnifiedError(w, r, http.StatusUnprocessableEntity, "import.err_commit_title", err)
			return
		}
	} else {
		files := append([]imports.ExtractedFile(nil), input.Files...)
		result, err = assignments[0].imp.Commit(ctx, h.mgr, files, commitOpts)
		if err != nil {
			h.renderUnifiedError(w, r, http.StatusUnprocessableEntity, "import.err_commit_title", err)
			return
		}
	}
	view := unifiedResultToView(result)
	view.PriceSyncTriggered, view.PriceSyncSkippedRunning, view.PriceSyncError = h.triggerPostImportPriceSync(ctx, result.CreatedInstruments)
	banner := h.unifiedCommitBanner(ctx, result, view)
	data := h.unifiedContext(ctx, input.ProfileID, input.AccountID, input.TaxWrapper, "", nil, view, banner)
	h.s.RenderPageOrPartial(w, r, "import_unified", "import_unified_preview", data, http.StatusOK)
}
