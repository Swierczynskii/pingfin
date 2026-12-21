package locales

import (
	"embed"
	"encoding/json"
	"fmt"
)

//go:embed en.json pl.json
var FS embed.FS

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
