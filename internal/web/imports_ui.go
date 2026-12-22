package web

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
)

const (
	bossaMaxUploadBytes = 8 << 20
	xtbMaxUploadBytes   = 16 << 20
)

func importErr(msg string) error { return errors.New(msg) }

func importDisplayFilename(name, fallback string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	if name == "" {
		return fallback
	}
	base := filepath.Base(name)
	if base == "." || base == "/" || base == "" {
		return fallback
	}
	return base
}

func decodeB64Strict(raw, errMsg string) ([]byte, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return nil, importErr("No CSV payload provided.")
	}
	out, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, fmt.Errorf("%s", errMsg)
	}
	return out, nil
}

func registerImportRoutes(s *Server, h *crudHandlers) {
	bossaPage := func(w http.ResponseWriter, r *http.Request) {
		s.RenderPartial(w, r, "import_bossa", bossaContext(nil, nil, "", "bossa.csv", nil), http.StatusOK)
	}
	s.HandleFunc("GET /import", h.handleUnifiedPage)
	s.HandleFunc("POST /import/preview", h.handleUnifiedPreview)
	s.HandleFunc("POST /import/commit", h.handleUnifiedCommit)
	s.HandleFunc("POST /import/generic/preview", h.handleUnifiedGenericPreview)
	s.HandleFunc("POST /import/generic/commit", h.handleUnifiedGenericCommit)
	s.HandleFunc("POST /import/profiles", h.handleGenericProfileSave)
	s.HandleFunc("POST /import/profiles/{id}/delete", h.handleGenericProfileDelete)
	s.HandleFunc("GET /import/bossa", bossaPage)
	s.HandleFunc("POST /import/bossa/preview", h.handleBossaPreview)
	s.HandleFunc("POST /import/bossa/commit", h.handleBossaCommit)
	s.HandleFunc("GET /import/xtb", func(w http.ResponseWriter, r *http.Request) {
		s.RenderPartial(w, r, "import_xtb", xtbContext(nil, nil, nil, ""), http.StatusOK)
	})
	s.HandleFunc("POST /import/xtb/preview", h.handleXTBPreview)
	s.HandleFunc("POST /import/xtb/commit", h.handleXTBCommit)
}
