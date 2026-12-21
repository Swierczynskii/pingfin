package web

import (
	"time"

	"pingfin/internal/db"
	"pingfin/internal/portfolio"
	"pingfin/internal/timeutil"
)

type quoteFreshnessView struct {
	IsLive        bool
	LiveEnabled   bool
	LiveText      string
	DetailText    string
	EODText       string
	QuotedAtISO   string
	QuotedAtTitle string
	RefreshLabel  string
	PollURL       string
	Target        string
}

func latestLiveQuoteAt(report *portfolio.PortfolioReport) (time.Time, bool) {
	if report == nil {
		return time.Time{}, false
	}
	var latest time.Time
	found := false
	for _, pos := range report.Positions {
		if !pos.IsLive || pos.QuotedAt == nil {
			continue
		}
		q := pos.QuotedAt.UTC()
		if !found || q.After(latest) {
			latest = q
			found = true
		}
	}
	return latest, found
}

func formatQuoteAge(tr *Translator, lang string, age time.Duration) string {
	if age < 0 {
		age = 0
	}
	if age < time.Minute {
		return tr.Translate(lang, "quotes.updated_just_now")
	}
	if age < time.Hour {
		return tr.Translate(lang, "quotes.updated_minutes_ago", "count", int(age/time.Minute))
	}
	return tr.Translate(lang, "quotes.updated_hours_ago", "count", int(age/time.Hour))
}

func buildQuoteFreshnessView(report *portfolio.PortfolioReport, asOf, now time.Time, latestPriceDate *time.Time, tr *Translator, lang string, liveEnabled bool, pollURL, target string) quoteFreshnessView {
	eodDate := asOf
	if latestPriceDate != nil {
		eodDate = *latestPriceDate
	}
	isToday := asOf.Equal(localDateOf(now))
	view := quoteFreshnessView{
		LiveEnabled:  liveEnabled && isToday,
		EODText:      tr.Translate(lang, "quotes.eod", "date", eodDate.Format(timeutil.DateLayout)),
		RefreshLabel: tr.Translate(lang, "quotes.refresh"),
		PollURL:      pollURL,
		Target:       target,
	}
	if !isToday {
		return view
	}
	quotedAt, ok := latestLiveQuoteAt(report)
	if !ok {
		return view
	}
	quotedAt = quotedAt.UTC()
	view.IsLive = true
	view.LiveText = tr.Translate(lang, "quotes.live")
	view.DetailText = formatQuoteAge(tr, lang, now.Sub(quotedAt))
	view.QuotedAtISO = quotedAt.Format(time.RFC3339)
	view.QuotedAtTitle = tr.Translate(lang, "quotes.quoted_at", "time", quotedAt.Format("2006-01-02 15:04 UTC"))
	return view
}

func (ts *Templates) hasPage(name string) bool {
	if ts == nil {
		return false
	}
	_, ok := ts.pages[templateKey(db.UILanguageEN, name)]
	return ok
}
