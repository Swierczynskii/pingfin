package locales

import "testing"

func TestLoadEnPlKeyParity(t *testing.T) {
	t.Parallel()
	en, err := Load("en")
	if err != nil {
		t.Fatalf("Load(en): %v", err)
	}
	pl, err := Load("pl")
	if err != nil {
		t.Fatalf("Load(pl): %v", err)
	}
	if len(en) == 0 || len(en) != len(pl) {
		t.Fatalf("key count mismatch: en=%d pl=%d", len(en), len(pl))
	}
	for key := range en {
		if _, ok := pl[key]; !ok {
			t.Fatalf("key %q missing in pl.json", key)
		}
	}
	if _, err := Load("de"); err == nil {
		t.Fatal("expected error for unsupported language")
	}
}

func TestLiveQuotesLocaleKeys(t *testing.T) {
	t.Parallel()
	en, err := Load("en")
	if err != nil {
		t.Fatal(err)
	}
	pl, err := Load("pl")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"settings.live_quotes_title",
		"settings.live_quotes_note",
		"settings.live_quotes_enabled_label",
		"settings.live_quotes_enabled_hint",
		"settings.live_quotes_interval_label",
		"settings.live_quotes_interval_hint",
		"settings.live_quotes_interval_option",
		"settings.live_quotes_market_hours_label",
		"settings.live_quotes_market_hours_hint",
	} {
		if en[key] == "" {
			t.Errorf("en missing %q", key)
		}
		if pl[key] == "" {
			t.Errorf("pl missing %q", key)
		}
		if en[key] == pl[key] {
			t.Errorf("%q is untranslated in pl: %q", key, pl[key])
		}
	}
}

func TestQuoteFreshnessLocaleKeys(t *testing.T) {
	t.Parallel()
	en, err := Load("en")
	if err != nil {
		t.Fatal(err)
	}
	pl, err := Load("pl")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"quotes.eod",
		"quotes.live",
		"quotes.quoted_at",
		"quotes.refresh",
		"quotes.updated_hours_ago",
		"quotes.updated_just_now",
		"quotes.updated_minutes_ago",
	} {
		if en[key] == "" {
			t.Errorf("en missing %q", key)
		}
		if pl[key] == "" {
			t.Errorf("pl missing %q", key)
		}
		if en[key] == pl[key] {
			t.Errorf("%q is untranslated in pl: %q", key, pl[key])
		}
	}
}

func TestTableToolsLocaleKeys(t *testing.T) {
	t.Parallel()
	en, err := Load("en")
	if err != nil {
		t.Fatalf("Load(en): %v", err)
	}
	pl, err := Load("pl")
	if err != nil {
		t.Fatalf("Load(pl): %v", err)
	}
	for _, key := range []string{
		"common.sort_column",
		"common.table_search_aria",
		"common.table_search_empty",
		"common.table_search_placeholder",
	} {
		if en[key] == "" {
			t.Errorf("en missing %q", key)
		}
		if pl[key] == "" {
			t.Errorf("pl missing %q", key)
		}
		if en[key] == pl[key] {
			t.Errorf("%q is untranslated in pl: %q", key, pl[key])
		}
	}
}

func TestContributionLimitsLocaleKeys(t *testing.T) {
	t.Parallel()
	en, err := Load("en")
	if err != nil {
		t.Fatalf("Load(en): %v", err)
	}
	pl, err := Load("pl")
	if err != nil {
		t.Fatalf("Load(pl): %v", err)
	}
	for _, key := range []string{
		"investments.limits_aria",
		"investments.limits_mode_jdg",
		"investments.limits_mode_standard",
		"investments.limits_note",
		"investments.limits_over",
		"investments.limits_remaining",
		"investments.limits_title",
		"settings.custom_limit_hint",
		"settings.custom_limit_placeholder",
		"settings.ike_custom_limit_label",
		"settings.ikze_custom_limit_label",
		"settings.ikze_mode_hint",
		"settings.ikze_mode_jdg",
		"settings.ikze_mode_label",
		"settings.ikze_mode_standard",
		"settings.limits_note",
		"settings.limits_title",
	} {
		if en[key] == "" {
			t.Errorf("en missing %q", key)
		}
		if pl[key] == "" {
			t.Errorf("pl missing %q", key)
		}
	}
	for _, key := range []string{
		"investments.limits_aria",
		"investments.limits_note",
		"investments.limits_over",
		"investments.limits_remaining",
		"investments.limits_title",
		"settings.custom_limit_hint",
		"settings.ike_custom_limit_label",
		"settings.ikze_custom_limit_label",
		"settings.ikze_mode_hint",
		"settings.ikze_mode_jdg",
		"settings.ikze_mode_label",
		"settings.ikze_mode_standard",
		"settings.limits_note",
		"settings.limits_title",
	} {
		if en[key] == pl[key] {
			t.Errorf("%q is untranslated in pl: %q", key, pl[key])
		}
	}
}
func TestRebalanceLocaleKeys(t *testing.T) {
	t.Parallel()
	en, err := Load("en")
	if err != nil {
		t.Fatalf("Load(en): %v", err)
	}
	pl, err := Load("pl")
	if err != nil {
		t.Fatalf("Load(pl): %v", err)
	}
	for _, key := range []string{
		"dashboard.rebalance_calculate",
		"dashboard.rebalance_col_current_pct",
		"dashboard.rebalance_col_drift",
		"dashboard.rebalance_col_pillar",
		"dashboard.rebalance_col_suggested",
		"dashboard.rebalance_col_target_pct",
		"dashboard.rebalance_error_invalid",
		"dashboard.rebalance_error_negative",
		"dashboard.rebalance_error_new_cash",
		"dashboard.rebalance_error_sum",
		"dashboard.rebalance_new_cash_hint",
		"dashboard.rebalance_new_cash_label",
		"dashboard.rebalance_note",
		"dashboard.rebalance_pp",
		"dashboard.rebalance_saved",
		"dashboard.rebalance_save_targets",
		"dashboard.rebalance_title",
		"dashboard.rebalance_total_value",
	} {
		if en[key] == "" {
			t.Errorf("en missing %q", key)
		}
		if pl[key] == "" {
			t.Errorf("pl missing %q", key)
		}
		if en[key] == pl[key] {
			t.Errorf("%q is untranslated in pl: %q", key, pl[key])
		}
	}
}

func TestDashboardSwitcherLocaleKeys(t *testing.T) {
	t.Parallel()
	en, err := Load("en")
	if err != nil {
		t.Fatalf("Load(en): %v", err)
	}
	pl, err := Load("pl")
	if err != nil {
		t.Fatalf("Load(pl): %v", err)
	}
	for _, key := range []string{
		"dashboard.allocation_mode_label",
		"dashboard.allocation_view_label",
		"dashboard.chart_range_label",
		"dashboard.chart_series_label",
		"dashboard.switcher_currency_label",
	} {
		if en[key] == "" {
			t.Errorf("en missing %q", key)
		}
		if pl[key] == "" {
			t.Errorf("pl missing %q", key)
		}
		if en[key] == pl[key] {
			t.Errorf("%q is untranslated in pl: %q", key, pl[key])
		}
	}
	if _, ok := en["crud.tx_note"]; ok {
		t.Errorf("en should not contain removed key crud.tx_note")
	}
	if _, ok := pl["crud.tx_note"]; ok {
		t.Errorf("pl should not contain removed key crud.tx_note")
	}
}
