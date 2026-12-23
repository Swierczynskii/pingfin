package imports

import (
	"regexp"

	"pingfin/internal/importspec"
)

type CurrencyTransform = importspec.CurrencyTransform
type ProfileDetectSpec = importspec.ProfileDetectSpec
type ProfileColumnMap = importspec.ProfileColumnMap
type SkipRowRule = importspec.SkipRowRule
type SignRuleSpec = importspec.SignRuleSpec
type BrokerProfile = importspec.BrokerProfile

const (
	maxProfileIDLen    = 64
	maxSignRuleListLen = 32
)

var (
	micRe           = regexp.MustCompile(`^[A-Z0-9]{4}$`)
	sourceSlugRe    = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_]*$`)
	validTxTypeList = map[string]bool{
		"BUY": true, "SELL": true, "DIVIDEND": true, "DIVIDEND_REVERSAL": true,
		"FEE": true, "TAX": true, "DEPOSIT": true, "WITHDRAWAL": true,
		"FX_IN": true, "FX_OUT": true, "INTEREST": true, "ADJUSTMENT": true,
	}
)

func ValidateBrokerProfile(p BrokerProfile) error {
	return importspec.ValidateBrokerProfile(p)
}
