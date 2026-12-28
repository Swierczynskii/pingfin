package etl

import (
	"strings"
	"time"
	_ "time/tzdata"
)

type marketSession struct {
	location    *time.Location
	openMinute  int
	closeMinute int
}

var marketSessionDefinitions = []struct {
	mics        []string
	location    string
	openHour    int
	openMinute  int
	closeHour   int
	closeMinute int
}{
	{[]string{"XWAR"}, "Europe/Warsaw", 9, 0, 17, 0},
	{[]string{"XNYS", "XNAS", "ARCX", "BATS"}, "America/New_York", 9, 30, 16, 0},
	{[]string{"XLON"}, "Europe/London", 8, 0, 16, 30},
	{[]string{"XETR"}, "Europe/Berlin", 9, 0, 17, 30},
	{[]string{"XPAR"}, "Europe/Paris", 9, 0, 17, 30},
	{[]string{"XAMS"}, "Europe/Amsterdam", 9, 0, 17, 30},
	{[]string{"XMIL"}, "Europe/Rome", 9, 0, 17, 30},
	{[]string{"XSWX"}, "Europe/Zurich", 9, 0, 17, 30},
}

var marketSessionsByMIC = buildMarketSessions()

var marketSessions = buildAllMarketSessions()

func loadMarketLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return loc
}

func buildMarketSessions() map[string]marketSession {
	out := map[string]marketSession{}
	for _, def := range marketSessionDefinitions {
		session := marketSession{
			location:    loadMarketLocation(def.location),
			openMinute:  def.openHour*60 + def.openMinute,
			closeMinute: def.closeHour*60 + def.closeMinute,
		}
		for _, mic := range def.mics {
			out[mic] = session
		}
	}
	return out
}

func buildAllMarketSessions() []marketSession {
	out := make([]marketSession, 0, len(marketSessionsByMIC))
	seen := map[marketSession]bool{}
	for _, session := range marketSessionsByMIC {
		if seen[session] {
			continue
		}
		seen[session] = true
		out = append(out, session)
	}
	return out
}

func sessionOpenAt(session marketSession, now time.Time) bool {
	local := now.In(session.location)
	weekday := local.Weekday()
	if weekday == time.Saturday || weekday == time.Sunday {
		return false
	}
	minute := local.Hour()*60 + local.Minute()
	return minute >= session.openMinute && minute < session.closeMinute
}

func marketLocationForMIC(mic string) *time.Location {
	upper := strings.ToUpper(strings.TrimSpace(mic))
	if session, ok := marketSessionsByMIC[upper]; ok {
		return session.location
	}
	return time.UTC
}

func IsMarketOpenForMIC(mic string, now time.Time) bool {
	upper := strings.ToUpper(strings.TrimSpace(mic))
	if upper == "XXXX" || upper == "XCRY" {
		return true
	}
	if session, ok := marketSessionsByMIC[upper]; ok {
		return sessionOpenAt(session, now)
	}
	return IsAnyMarketOpen(now)
}

func IsMarketOpenForInstrument(instrument MarketInstrument, now time.Time) bool {
	if IsCryptoInstrument(instrument) {
		return true
	}
	return IsMarketOpenForMIC(instrument.ExchangeMIC, now)
}

func IsAnyMarketOpen(now time.Time) bool {
	for _, session := range marketSessions {
		if sessionOpenAt(session, now) {
			return true
		}
	}
	return false
}

func IsMarketOpen(now time.Time) bool {
	return IsAnyMarketOpen(now)
}
