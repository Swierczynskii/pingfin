package web

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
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

func registerImportRoutes(s *Server, h *crudHandlers) {
	redirectToImport := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/import", http.StatusMovedPermanently)
	}
	s.HandleFunc("GET /import/bossa", redirectToImport)
	s.HandleFunc("GET /import/bossa/{$}", redirectToImport)
	s.HandleFunc("GET /import/xtb", redirectToImport)
	s.HandleFunc("GET /import/xtb/{$}", redirectToImport)
	s.HandleFunc("GET /import", h.handleUnifiedPage)
	s.HandleFunc("POST /import/preview", h.handleUnifiedPreview)
	s.HandleFunc("POST /import/commit", h.handleUnifiedCommit)
	s.HandleFunc("POST /import/generic/preview", h.handleUnifiedGenericPreview)
	s.HandleFunc("POST /import/generic/commit", h.handleUnifiedGenericCommit)
	s.HandleFunc("POST /import/profiles", h.handleGenericProfileSave)
	s.HandleFunc("POST /import/profiles/{id}/delete", h.handleGenericProfileDelete)
}
