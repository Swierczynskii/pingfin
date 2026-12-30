package etl

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"

	"pingfin/internal/db/sqlcdb"
)

//go:embed baselines/cpi_baseline_1998_2025.csv
var cpiBaselineCSV []byte

//go:embed baselines/nbp_ref_baseline_1998_2025.csv
var nbpRefBaselineCSV []byte

func SeedCPIBaseline(ctx context.Context, q *sqlcdb.Queries) (int64, error) {
	r := csv.NewReader(bytes.NewReader(cpiBaselineCSV))
	header, err := r.Read()
	if err != nil {
		return 0, fmt.Errorf("read cpi baseline header: %w", err)
	}
	if len(header) < 2 {
		return 0, fmt.Errorf("invalid cpi baseline header")
	}
	var inserted int64
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return inserted, fmt.Errorf("read cpi baseline row: %w", err)
		}
		if len(rec) < 2 {
			continue
		}
		ym := strings.TrimSpace(rec[0])
		bps, err := strconv.ParseInt(strings.TrimSpace(rec[1]), 10, 64)
		if err != nil {
			return inserted, fmt.Errorf("parse cpi baseline %s: %w", ym, err)
		}
		res, err := q.InsertIgnoreCpiMonthly(ctx, sqlcdb.InsertIgnoreCpiMonthlyParams{
			YearMonth: ym,
			YoyBps:    bps,
			Notes:     GUSCpiSourceNote,
		})
		if err != nil {
			return inserted, fmt.Errorf("seed cpi baseline %s: %w", ym, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			inserted += n
		}
	}
	return inserted, nil
}

func SeedNBPBaseline(ctx context.Context, q *sqlcdb.Queries) (int64, error) {
	r := csv.NewReader(bytes.NewReader(nbpRefBaselineCSV))
	header, err := r.Read()
	if err != nil {
		return 0, fmt.Errorf("read nbp baseline header: %w", err)
	}
	if len(header) < 2 {
		return 0, fmt.Errorf("invalid nbp baseline header")
	}
	var inserted int64
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return inserted, fmt.Errorf("read nbp baseline row: %w", err)
		}
		if len(rec) < 2 {
			continue
		}
		eff := strings.TrimSpace(rec[0])
		bps, err := strconv.ParseInt(strings.TrimSpace(rec[1]), 10, 64)
		if err != nil {
			return inserted, fmt.Errorf("parse nbp baseline %s: %w", eff, err)
		}
		res, err := q.InsertIgnoreNBPReferenceRate(ctx, sqlcdb.InsertIgnoreNBPReferenceRateParams{
			EffectiveDate: eff,
			RateBps:       bps,
			Source:        "NBP",
		})
		if err != nil {
			return inserted, fmt.Errorf("seed nbp baseline %s: %w", eff, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			inserted += n
		}
	}
	return inserted, nil
}
