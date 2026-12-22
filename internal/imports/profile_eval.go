package imports

import (
	"context"
	"path"
	"strings"

	"pingfin/internal/db"
	"pingfin/internal/sqlutil"
)

type DeclarativeImporter struct {
	profile BrokerProfile
}

func NewDeclarativeImporter(profile BrokerProfile) (*DeclarativeImporter, error) {
	if err := ValidateBrokerProfile(profile); err != nil {
		return nil, err
	}
	return &DeclarativeImporter{profile: profile}, nil
}

func (d *DeclarativeImporter) ID() string { return d.profile.ID }

func (d *DeclarativeImporter) DisplayName() string { return d.profile.Name }

func (d *DeclarativeImporter) SourceSlug() string { return d.profile.SourceSlug }

func (d *DeclarativeImporter) Profile() BrokerProfile { return d.profile }

func filenamePatternMatches(pattern, filename string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	if pattern == "" {
		return false
	}
	base := strings.ToLower(path.Base(strings.ReplaceAll(filename, "\\", "/")))
	if strings.ContainsAny(pattern, "*?[") {
		if matched, err := path.Match(pattern, base); err == nil && matched {
			return true
		}
		if matched, err := path.Match(pattern, strings.ToLower(filename)); err == nil && matched {
			return true
		}
		return false
	}
	return strings.Contains(base, pattern)
}

func (d *DeclarativeImporter) Detect(file ExtractedFile) int {
	p := d.profile
	if p.Format != "" && file.Format != p.Format {
		return 0
	}
	if len(file.Tables) == 0 {
		return 0
	}
	best := 0
	for _, table := range file.Tables {
		limit := len(table.Rows)
		if limit > 15 {
			limit = 15
		}
		headerFound := false
		headerRow := -1
		for i := 0; i < limit; i++ {
			if rowMatchesAnySpec(table.Rows[i], p.Detect.RequiredHeaders) {
				headerFound = true
				headerRow = i
				break
			}
		}
		if !headerFound {
			continue
		}
		score := 70
		totalChecks := 0
		passedChecks := 0
		for _, opt := range p.Detect.OptionalHeaders {
			totalChecks++
			if rowMatchedSpecCount(table.Rows[headerRow], []string{opt}) > 0 {
				passedChecks++
			}
		}
		sheetNames := append([]string(nil), p.Detect.SheetNames...)
		if p.SheetName != "" {
			found := false
			for _, existing := range sheetNames {
				if strings.EqualFold(strings.TrimSpace(existing), strings.TrimSpace(p.SheetName)) {
					found = true
					break
				}
			}
			if !found {
				sheetNames = append(sheetNames, p.SheetName)
			}
		}
		for _, sheet := range sheetNames {
			totalChecks++
			if strings.EqualFold(strings.TrimSpace(sheet), strings.TrimSpace(table.SheetName)) {
				passedChecks++
			}
		}
		if totalChecks > 0 {
			score += passedChecks * 20 / totalChecks
		}
		if filenamePatternMatches(p.Detect.FilenamePattern, file.Filename) {
			score += 10
		}
		if score > 100 {
			score = 100
		}
		if score > best {
			best = score
		}
	}
	return best
}

func (d *DeclarativeImporter) Parse(file ExtractedFile) ([]*CanonicalRow, []string, error) {
	return parseProfileFile(d.profile, file)
}

func (d *DeclarativeImporter) parseFiles(files []ExtractedFile) ([]*CanonicalRow, error) {
	var allRows []*CanonicalRow
	for i, file := range files {
		rows, _, err := d.Parse(file)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row != nil {
				row.FileOrdinal = i + 1
			}
		}
		allRows = append(allRows, rows...)
	}
	return allRows, nil
}

func (d *DeclarativeImporter) Preview(ctx context.Context, q sqlutil.Executor, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error) {
	allRows, err := d.parseFiles(files)
	if err != nil {
		return nil, err
	}
	return PreviewCanonicalRows(ctx, q, d.profile.ID, d.profile.Name, d.profile.SourceSlug, allRows, opts)
}

func (d *DeclarativeImporter) Commit(ctx context.Context, mgr *db.DBManager, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error) {
	allRows, err := d.parseFiles(files)
	if err != nil {
		return nil, err
	}
	return CommitCanonicalRows(ctx, mgr, d.profile.ID, d.profile.Name, d.profile.SourceSlug, allRows, opts)
}
