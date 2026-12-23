package imports

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
)

type GenericCSVMapping struct {
	PresetID        string            `json:"preset_id,omitempty"`
	PresetName      string            `json:"preset_name,omitempty"`
	BrokerName      string            `json:"broker_name,omitempty"`
	SourceSlug      string            `json:"source_slug,omitempty"`
	DefaultCurrency string            `json:"default_currency,omitempty"`
	DateLayout      string            `json:"date_layout"`
	DecimalLocale   string            `json:"decimal_locale"`
	DateCol         string            `json:"date_col"`
	ActionCol       string            `json:"action_col,omitempty"`
	DefaultTxType   string            `json:"default_tx_type,omitempty"`
	TickerCol       string            `json:"ticker_col,omitempty"`
	ISINCol         string            `json:"isin_col,omitempty"`
	NameCol         string            `json:"name_col,omitempty"`
	QuantityCol     string            `json:"quantity_col,omitempty"`
	UnitPriceCol    string            `json:"unit_price_col,omitempty"`
	GrossAmountCol  string            `json:"gross_amount_col,omitempty"`
	FeeCol          string            `json:"fee_col,omitempty"`
	TaxCol          string            `json:"tax_col,omitempty"`
	NetAmountCol    string            `json:"net_amount_col,omitempty"`
	CurrencyCol     string            `json:"currency_col,omitempty"`
	NotesCol        string            `json:"notes_col,omitempty"`
	ExternalIDCol   string            `json:"external_id_col,omitempty"`
	ActionMap       map[string]string `json:"action_map,omitempty"`
	RequiredHeaders []string          `json:"required_headers,omitempty"`
}

func defaultGenericActionMap() map[string]string {
	return map[string]string{
		"buy":               "BUY",
		"kupno":             "BUY",
		"k":                 "BUY",
		"sell":              "SELL",
		"sprzedaż":          "SELL",
		"sprzedaz":          "SELL",
		"s":                 "SELL",
		"dividend":          "DIVIDEND",
		"dywidenda":         "DIVIDEND",
		"tax":               "TAX",
		"podatek":           "TAX",
		"fee":               "FEE",
		"prowizja":          "FEE",
		"deposit":           "DEPOSIT",
		"wpłata":            "DEPOSIT",
		"wplata":            "DEPOSIT",
		"withdrawal":        "WITHDRAWAL",
		"wypłata":           "WITHDRAWAL",
		"wyplata":           "WITHDRAWAL",
		"dividend reversal": "DIVIDEND_REVERSAL",
		"interest":          "INTEREST",
		"odsetki":           "INTEREST",
	}
}

func normalizeSourceSlug(raw string) string {
	raw = strings.ToUpper(strings.TrimSpace(raw))
	if raw == "" {
		return "GENERIC_CSV"
	}
	var b strings.Builder
	lastUnderscore := false
	for _, r := range raw {
		valid := (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if valid {
			b.WriteRune(r)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	slug := strings.Trim(b.String(), "_")
	if slug == "" {
		return "GENERIC_CSV"
	}
	return slug
}

func slugifyPresetID(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	lastUnderscore := false
	for _, r := range raw {
		valid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if valid {
			b.WriteRune(r)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	slug := strings.Trim(b.String(), "_")
	if !strings.HasPrefix(slug, "custom_") {
		slug = "custom_" + slug
	}
	slug = strings.TrimRight(slug, "_")
	if len(slug) > maxProfileIDLen {
		slug = strings.TrimRight(slug[:maxProfileIDLen], "_")
	}
	if slug == "custom" || slug == "custom_" || slug == "" {
		return "custom_profile"
	}
	return slug
}

func genericDateLayouts(layout string) ([]string, error) {
	trimmed := strings.TrimSpace(layout)
	upper := strings.ToUpper(trimmed)
	var layouts []string
	switch upper {
	case "", "AUTO":
		layouts = []string{
			"2006-01-02",
			"02.01.2006",
			"02.01.2006 15:04",
			"02.01.2006 15:04:05",
			"2006-01-02 15:04:05",
			"2006-01-02 15:04",
			"02/01/2006",
			"01/02/2006",
			"2006/01/02",
		}
	case "YYYY-MM-DD":
		layouts = []string{"2006-01-02"}
	case "DD.MM.YYYY":
		layouts = []string{"02.01.2006"}
	case "DD.MM.YYYY HH:MM":
		layouts = []string{"02.01.2006 15:04"}
	case "DD.MM.YYYY HH:MM:SS":
		layouts = []string{"02.01.2006 15:04:05"}
	case "DD/MM/YYYY":
		layouts = []string{"02/01/2006"}
	case "MM/DD/YYYY":
		layouts = []string{"01/02/2006"}
	case "YYYY-MM-DD HH:MM":
		layouts = []string{"2006-01-02 15:04"}
	case "YYYY-MM-DD HH:MM:SS":
		layouts = []string{"2006-01-02 15:04:05"}
	case "YYYY/MM/DD":
		layouts = []string{"2006/01/02"}
	default:
		return nil, fmt.Errorf("unsupported date layout %q", layout)
	}
	return layouts, nil
}

func genericRequiredHeaderName(col string) string {
	col = strings.TrimSpace(col)
	if col == "" || strings.HasPrefix(col, "@") {
		return ""
	}
	if hash := strings.LastIndex(col, "#"); hash > 0 {
		if _, err := strconv.Atoi(col[hash+1:]); err == nil {
			col = strings.TrimSpace(col[:hash])
		}
	}
	return col
}

func genericRequiredHeaders(m GenericCSVMapping) []string {
	if len(m.RequiredHeaders) > 0 {
		out := make([]string, 0, len(m.RequiredHeaders))
		seen := map[string]bool{}
		for _, h := range m.RequiredHeaders {
			h = genericRequiredHeaderName(h)
			if h == "" || seen[strings.ToLower(h)] {
				continue
			}
			seen[strings.ToLower(h)] = true
			out = append(out, h)
		}
		if len(out) > 0 {
			return out
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, col := range []string{
		m.DateCol, m.ActionCol, m.TickerCol, m.ISINCol, m.NameCol,
		m.QuantityCol, m.UnitPriceCol, m.GrossAmountCol, m.FeeCol,
		m.TaxCol, m.NetAmountCol, m.CurrencyCol, m.NotesCol, m.ExternalIDCol,
	} {
		col = genericRequiredHeaderName(col)
		if col == "" || seen[strings.ToLower(col)] {
			continue
		}
		seen[strings.ToLower(col)] = true
		out = append(out, col)
	}
	return out
}

func BuildGenericCSVProfile(m GenericCSVMapping) (BrokerProfile, error) {
	if strings.TrimSpace(m.DateCol) == "" {
		return BrokerProfile{}, fmt.Errorf("date_col is required")
	}
	if strings.TrimSpace(m.NetAmountCol) == "" && strings.TrimSpace(m.GrossAmountCol) == "" &&
		(strings.TrimSpace(m.QuantityCol) == "" || strings.TrimSpace(m.UnitPriceCol) == "") {
		return BrokerProfile{}, fmt.Errorf("provide net_amount_col, gross_amount_col, or quantity_col with unit_price_col")
	}
	dateLayouts, err := genericDateLayouts(m.DateLayout)
	if err != nil {
		return BrokerProfile{}, err
	}
	decimalLocale := strings.ToLower(strings.TrimSpace(m.DecimalLocale))
	if decimalLocale == "" {
		decimalLocale = "auto"
	}
	switch decimalLocale {
	case "auto", "pl", "en":
	default:
		return BrokerProfile{}, fmt.Errorf("unsupported decimal locale %q", m.DecimalLocale)
	}
	defaultCurrency := strings.TrimSpace(m.DefaultCurrency)
	if defaultCurrency == "" {
		defaultCurrency = "PLN"
	}
	ccy, err := money.NormalizeCurrency(defaultCurrency)
	if err != nil {
		return BrokerProfile{}, fmt.Errorf("invalid default_currency %q", m.DefaultCurrency)
	}
	defaultTxType := strings.ToUpper(strings.TrimSpace(m.DefaultTxType))
	if defaultTxType != "" && !validTxTypeList[defaultTxType] {
		return BrokerProfile{}, fmt.Errorf("invalid default_tx_type %q", m.DefaultTxType)
	}
	if strings.TrimSpace(m.ActionCol) == "" && defaultTxType == "" {
		return BrokerProfile{}, fmt.Errorf("action_col or default_tx_type is required")
	}
	presetName := strings.TrimSpace(m.PresetName)
	brokerName := strings.TrimSpace(m.BrokerName)
	name := firstNonEmpty(presetName, brokerName, "Generic CSV")
	if brokerName == "" {
		brokerName = "Generic CSV"
	}
	idSource := firstNonEmpty(m.PresetID, m.PresetName, m.BrokerName, m.SourceSlug, "profile")
	presetID := slugifyPresetID(idSource)
	for IsBuiltinProfileID(presetID) {
		presetID = slugifyPresetID("custom_" + presetID)
		if len(presetID) > maxProfileIDLen {
			presetID = presetID[:maxProfileIDLen]
		}
	}
	actionMap := defaultGenericActionMap()
	for key, target := range m.ActionMap {
		k := normalizeActionValue(key)
		if k == "" {
			continue
		}
		actionMap[k] = strings.ToUpper(strings.TrimSpace(target))
	}
	emptyCol := func(v string) []string {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil
		}
		return []string{v}
	}
	profile := BrokerProfile{
		ID:                 presetID,
		Name:               name,
		SourceSlug:         normalizeSourceSlug(m.SourceSlug),
		BrokerName:         brokerName,
		DefaultAccountName: firstNonEmpty(presetName, brokerName, "Generic CSV"),
		DefaultCurrency:    ccy,
		Format:             FileFormatCSV,
		Detect: ProfileDetectSpec{
			RequiredHeaders: genericRequiredHeaders(m),
		},
		Columns: ProfileColumnMap{
			TradeDate:      emptyCol(m.DateCol),
			Action:         emptyCol(m.ActionCol),
			Ticker:         emptyCol(m.TickerCol),
			InstrumentName: emptyCol(m.NameCol),
			ISIN:           emptyCol(m.ISINCol),
			Quantity:       emptyCol(m.QuantityCol),
			UnitPrice:      emptyCol(m.UnitPriceCol),
			GrossAmount:    emptyCol(m.GrossAmountCol),
			Fee:            emptyCol(m.FeeCol),
			Tax:            emptyCol(m.TaxCol),
			NetAmount:      emptyCol(m.NetAmountCol),
			Currency:       emptyCol(m.CurrencyCol),
			ExternalID:     emptyCol(m.ExternalIDCol),
			Notes:          emptyCol(m.NotesCol),
		},
		DateLayouts:   dateLayouts,
		DecimalLocale: decimalLocale,
		ActionMap:     actionMap,
		DefaultTxType: defaultTxType,
	}
	if err := ValidateBrokerProfile(profile); err != nil {
		return BrokerProfile{}, err
	}
	return profile, nil
}

func LoadCustomProfiles(ctx context.Context, q *sqlcdb.Queries) ([]BrokerProfile, error) {
	payload, err := db.GetCustomImportProfilesJSON(ctx, q)
	if err != nil {
		return nil, err
	}
	var profiles []BrokerProfile
	if err := json.Unmarshal(payload, &profiles); err != nil {
		return nil, fmt.Errorf("decode custom import profiles: %w", err)
	}
	if profiles == nil {
		profiles = []BrokerProfile{}
	}
	seen := map[string]bool{}
	for _, profile := range profiles {
		if err := ValidateBrokerProfile(profile); err != nil {
			return nil, fmt.Errorf("invalid custom import profile: %w", err)
		}
		if seen[profile.ID] {
			return nil, fmt.Errorf("duplicate custom import profile id %q", profile.ID)
		}
		seen[profile.ID] = true
	}
	return profiles, nil
}

func saveCustomProfileInQueries(ctx context.Context, q *sqlcdb.Queries, profile BrokerProfile) error {
	existing, err := LoadCustomProfiles(ctx, q)
	if err != nil {
		return err
	}
	updated := false
	for i := range existing {
		if existing[i].ID == profile.ID {
			existing[i] = profile
			updated = true
			break
		}
	}
	if !updated {
		existing = append(existing, profile)
	}
	payload, err := json.Marshal(existing)
	if err != nil {
		return fmt.Errorf("encode custom import profiles: %w", err)
	}
	return db.SaveCustomImportProfilesJSONQueries(ctx, q, payload)
}

func saveCustomProfileTx(ctx context.Context, tx *sql.Tx, profile BrokerProfile) error {
	if err := ValidateBrokerProfile(profile); err != nil {
		return err
	}
	if IsBuiltinProfileID(profile.ID) {
		return fmt.Errorf("profile id %q conflicts with a built-in profile", profile.ID)
	}
	return saveCustomProfileInQueries(ctx, sqlcdb.New(tx), profile)
}

func SaveCustomProfile(ctx context.Context, mgr *db.DBManager, profile BrokerProfile) error {
	if err := ValidateBrokerProfile(profile); err != nil {
		return err
	}
	if IsBuiltinProfileID(profile.ID) {
		return fmt.Errorf("profile id %q conflicts with a built-in profile", profile.ID)
	}
	return mgr.WithTx(ctx, func(tx *sql.Tx) error {
		return saveCustomProfileInQueries(ctx, sqlcdb.New(tx), profile)
	})
}

func DeleteCustomProfile(ctx context.Context, mgr *db.DBManager, profileID string) error {
	return mgr.WithTx(ctx, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)
		existing, err := LoadCustomProfiles(ctx, q)
		if err != nil {
			return err
		}
		filtered := make([]BrokerProfile, 0, len(existing))
		for _, profile := range existing {
			if profile.ID == profileID {
				continue
			}
			filtered = append(filtered, profile)
		}
		payload, err := json.Marshal(filtered)
		if err != nil {
			return fmt.Errorf("encode custom import profiles: %w", err)
		}
		return db.SaveCustomImportProfilesJSONQueries(ctx, q, payload)
	})
}

func RegistryWithCustomProfiles(ctx context.Context, q *sqlcdb.Queries) (*Registry, error) {
	reg := DefaultRegistry()
	profiles, err := LoadCustomProfiles(ctx, q)
	if err != nil {
		return nil, err
	}
	extra, err := ProfilesToImporters(profiles)
	if err != nil {
		return nil, err
	}
	return reg.WithExtraImportersChecked(extra)
}
