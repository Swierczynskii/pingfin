package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/importspec"
	"pingfin/internal/sqlutil"
)

const MaxCustomImportProfilesJSONBytes = 256 << 10

func validateCustomImportProfilesPayload(payload []byte) error {
	if len(payload) > MaxCustomImportProfilesJSONBytes {
		return fmt.Errorf("custom import profiles payload exceeds %d bytes", MaxCustomImportProfilesJSONBytes)
	}
	trimmed := strings.TrimSpace(string(payload))
	if trimmed == "" || !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") {
		return fmt.Errorf("custom import profiles payload must be a JSON array")
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(payload, &arr); err != nil {
		return fmt.Errorf("invalid custom import profiles JSON: %w", err)
	}
	for i, raw := range arr {
		item := strings.TrimSpace(string(raw))
		if item == "" || !strings.HasPrefix(item, "{") || !strings.HasSuffix(item, "}") {
			return fmt.Errorf("custom import profile %d must be a JSON object", i)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return fmt.Errorf("custom import profile %d must be a JSON object", i)
		}
		var id string
		if err := json.Unmarshal(obj["id"], &id); err != nil || strings.TrimSpace(id) == "" || len(id) > 64 {
			return fmt.Errorf("custom import profile %d must have a valid id", i)
		}
		for _, field := range []struct {
			key string
			max int
		}{
			{"name", 120}, {"source_slug", 32}, {"broker_name", 120}, {"format", 16},
		} {
			var val string
			if err := json.Unmarshal(obj[field.key], &val); err != nil || strings.TrimSpace(val) == "" || len(val) > field.max {
				return fmt.Errorf("custom import profile %d has invalid %s", i, field.key)
			}
		}
		for _, key := range []string{"detect", "columns"} {
			item := strings.TrimSpace(string(obj[key]))
			if item == "" || !strings.HasPrefix(item, "{") || !strings.HasSuffix(item, "}") {
				return fmt.Errorf("custom import profile %d has invalid %s", i, key)
			}
		}
		var layouts []string
		if err := json.Unmarshal(obj["date_layouts"], &layouts); err != nil || len(layouts) == 0 {
			return fmt.Errorf("custom import profile %d has invalid date_layouts", i)
		}
	}
	var profiles []importspec.BrokerProfile
	if err := json.Unmarshal(payload, &profiles); err != nil {
		return fmt.Errorf("decode custom import profiles: %w", err)
	}
	seen := map[string]bool{}
	for _, profile := range profiles {
		if err := importspec.ValidateBrokerProfile(profile); err != nil {
			return fmt.Errorf("invalid custom import profile %q: %w", profile.ID, err)
		}
		if seen[profile.ID] {
			return fmt.Errorf("duplicate custom import profile id %q", profile.ID)
		}
		seen[profile.ID] = true
	}
	return nil
}

func GetCustomImportProfilesJSON(ctx context.Context, q *sqlcdb.Queries) ([]byte, error) {
	row, err := q.GetAppSetting(ctx, KeyCustomImportProfiles)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || sqlutil.IsNoSuchTable(err) {
			return []byte("[]"), nil
		}
		return nil, fmt.Errorf("get custom_import_profiles: %w", err)
	}
	value := strings.TrimSpace(row.Value)
	if value == "" {
		return []byte("[]"), nil
	}
	return []byte(value), nil
}

func SaveCustomImportProfilesJSONQueries(ctx context.Context, q *sqlcdb.Queries, payload []byte) error {
	if err := validateCustomImportProfilesPayload(payload); err != nil {
		return err
	}
	if err := upsertSetting(ctx, q, KeyCustomImportProfiles, string(payload), false, utcNowISO()); err != nil {
		return fmt.Errorf("save custom_import_profiles: %w", err)
	}
	return nil
}

func SaveCustomImportProfilesJSON(ctx context.Context, mgr *DBManager, payload []byte) error {
	if err := validateCustomImportProfilesPayload(payload); err != nil {
		return err
	}
	return mgr.WithQueries(func(q *sqlcdb.Queries) error {
		return SaveCustomImportProfilesJSONQueries(ctx, q, payload)
	})
}
