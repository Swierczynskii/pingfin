package etl

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

const DefaultNBPArchiveRatesURL = "https://static.nbp.pl/dane/stopy/stopy_procentowe_archiwum.xml"

type NBPReferenceRateRecord struct {
	EffectiveDate string `json:"effective_date"`
	RateBps       int64  `json:"rate_bps"`
	Source        string `json:"source"`
}

type NBPReferenceSyncSummary struct {
	RowsWritten int64  `json:"rows_written"`
	Error       string `json:"error,omitempty"`
	Status      string `json:"status"`
}

type NBPReferenceSyncOptions struct {
	Fetcher Fetcher
	URL     string
	BaseURL string
	Now     time.Time
}

type nbpArchiveXML struct {
	Entries []nbpArchiveEntryXML `xml:"pozycje"`
}

type nbpArchiveEntryXML struct {
	EffectiveDate string              `xml:"obowiazuje_od,attr"`
	Items         []nbpArchiveItemXML `xml:"pozycja"`
}

type nbpArchiveItemXML struct {
	ID   string `xml:"id,attr"`
	Rate string `xml:"oprocentowanie,attr"`
}

func ParseNBPReferenceRatesXML(payload []byte) ([]NBPReferenceRateRecord, error) {
	trimmed := bytes.TrimPrefix(payload, []byte("\xef\xbb\xbf"))
	trimmed = bytes.TrimSpace(trimmed)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var doc nbpArchiveXML
	if err := xml.Unmarshal(trimmed, &doc); err != nil {
		return nil, fmt.Errorf("parse nbp reference rates xml: %w", err)
	}
	records := make([]NBPReferenceRateRecord, 0, len(doc.Entries))
	for _, entry := range doc.Entries {
		eff := strings.TrimSpace(entry.EffectiveDate)
		if !timeutil.ValidISODate(eff) {
			continue
		}
		for _, item := range entry.Items {
			if strings.TrimSpace(item.ID) != "ref" {
				continue
			}
			rateStr := strings.ReplaceAll(strings.TrimSpace(item.Rate), ",", ".")
			dec, err := decimal.NewFromString(rateStr)
			if err != nil {
				return nil, fmt.Errorf("parse nbp ref rate %q on %s: %w", item.Rate, eff, err)
			}
			bps := money.DecimalToScaledInt(dec, money.ScaleMinor)
			if bps < 0 {
				return nil, fmt.Errorf("negative nbp ref rate %d on %s", bps, eff)
			}
			records = append(records, NBPReferenceRateRecord{
				EffectiveDate: eff,
				RateBps:       bps,
				Source:        "NBP",
			})
			break
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].EffectiveDate < records[j].EffectiveDate
	})
	return records, nil
}

func SyncNBPReferenceRates(ctx context.Context, q *sqlcdb.Queries, opts NBPReferenceSyncOptions) (NBPReferenceSyncSummary, error) {
	fetcher := opts.Fetcher
	if fetcher == nil {
		fetcher = NewNBPHTTPFetcher()
	}
	targetURL := strings.TrimSpace(opts.URL)
	if targetURL == "" && strings.TrimSpace(opts.BaseURL) != "" {
		targetURL = strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/") + "/dane/stopy/stopy_procentowe_archiwum.xml"
	}
	if targetURL == "" {
		targetURL = DefaultNBPArchiveRatesURL
	}
	payload, err := fetcher.Fetch(ctx, targetURL)
	if err != nil {
		return NBPReferenceSyncSummary{Error: err.Error(), Status: "failed"}, nil
	}
	if len(bytes.TrimSpace(payload)) == 0 {
		return NBPReferenceSyncSummary{Status: "succeeded"}, nil
	}
	records, err := ParseNBPReferenceRatesXML(payload)
	if err != nil {
		return NBPReferenceSyncSummary{Error: err.Error(), Status: "failed"}, nil
	}
	fetchedAt := UtcNowISO()
	if !opts.Now.IsZero() {
		fetchedAt = opts.Now.UTC().Format(timeutil.TimestampUTCLayout)
	}
	var written int64
	for _, rec := range records {
		res, err := q.UpsertNBPReferenceRate(ctx, sqlcdb.UpsertNBPReferenceRateParams{
			EffectiveDate: rec.EffectiveDate,
			RateBps:       rec.RateBps,
			Source:        rec.Source,
			FetchedAt:     fetchedAt,
		})
		if err != nil {
			return NBPReferenceSyncSummary{RowsWritten: written, Error: err.Error(), Status: "failed"}, fmt.Errorf("upsert nbp ref rate %s: %w", rec.EffectiveDate, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			written += n
		}
	}
	return NBPReferenceSyncSummary{RowsWritten: written, Status: "succeeded"}, nil
}
