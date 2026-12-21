-- name: GetAppSetting :one
SELECT "key", "value", is_secret, updated_at
FROM app_settings
WHERE "key" = ?;

-- name: ListMarketDataSettings :many
SELECT "key", "value", is_secret, updated_at
FROM app_settings
WHERE "key" IN ('market_data_provider', 'stooq_enabled', 'stooq_base_url',
               'stooq_api_key', 'reporting_currency', 'ui_language',
               'ikze_limit_mode', 'ike_custom_limit_pln', 'ikze_custom_limit_pln',
               'live_quotes_enabled', 'live_quotes_interval_minutes', 'market_hours_only');

-- name: UpsertAppSetting :exec
INSERT INTO app_settings ("key", "value", is_secret, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT ("key") DO UPDATE SET
    "value" = excluded."value",
    is_secret = excluded.is_secret,
    updated_at = excluded.updated_at;

-- name: DeleteAppSetting :exec
DELETE FROM app_settings WHERE "key" = ?;
