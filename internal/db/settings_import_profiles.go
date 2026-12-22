package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/sqlutil"
)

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

func SaveCustomImportProfilesJSON(ctx context.Context, mgr *DBManager, payload []byte) error {
	trimmed := strings.TrimSpace(string(payload))
	if trimmed == "" || !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") {
		return fmt.Errorf("custom import profiles payload must be a JSON array")
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(payload, &arr); err != nil {
		return fmt.Errorf("invalid custom import profiles JSON: %w", err)
	}
	err := mgr.WithQueries(func(q *sqlcdb.Queries) error {
		return upsertSetting(ctx, q, KeyCustomImportProfiles, string(payload), false, utcNowISO())
	})
	if err != nil {
		return fmt.Errorf("save custom_import_profiles: %w", err)
	}
	return nil
}
