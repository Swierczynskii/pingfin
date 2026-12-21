// Package locales embeds the script-exported UI translations
// (internal/web/locales/{en,pl}.json, generated from
// the Python prototype's web/i18n.py by the (now retired) golden exporter — see ADR 8).
package locales

import (
	"embed"
	"encoding/json"
	"fmt"
)

// FS holds en.json and pl.json.
//
//go:embed en.json pl.json
var FS embed.FS

// Load returns the translation map for lang ("en" or "pl").
func Load(lang string) (map[string]string, error) {
	data, err := FS.ReadFile(lang + ".json")
	if err != nil {
		return nil, fmt.Errorf("locales: %w", err)
	}
	var out map[string]string
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("locales: parse %s.json: %w", lang, err)
	}
	return out, nil
}
