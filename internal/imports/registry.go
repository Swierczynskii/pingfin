package imports

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"

	"pingfin/internal/db"
	"pingfin/internal/imports/profiles"
	"pingfin/internal/sqlutil"
)

type Importer interface {
	ID() string
	DisplayName() string
	SourceSlug() string
	Detect(file ExtractedFile) int
	Parse(file ExtractedFile) ([]*CanonicalRow, []string, error)
	Preview(ctx context.Context, q sqlutil.Executor, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error)
	Commit(ctx context.Context, mgr *db.DBManager, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error)
}

type DetectionMatch struct {
	ProfileID   string
	DisplayName string
	SourceSlug  string
	Confidence  int
}

type Registry struct {
	importers []Importer
	byID      map[string]Importer
}

func NewRegistry() *Registry {
	return &Registry{byID: map[string]Importer{}}
}

func (r *Registry) Register(imp Importer) {
	if imp == nil || imp.ID() == "" {
		return
	}
	if _, exists := r.byID[imp.ID()]; exists {
		return
	}
	r.importers = append(r.importers, imp)
	r.byID[imp.ID()] = imp
}

func (r *Registry) Importers() []Importer {
	out := make([]Importer, len(r.importers))
	copy(out, r.importers)
	return out
}

func (r *Registry) ImporterByID(id string) Importer {
	return r.byID[id]
}

func (r *Registry) WithExtraImporters(extra []Importer) *Registry {
	next := NewRegistry()
	for _, imp := range r.importers {
		next.Register(imp)
	}
	for _, imp := range extra {
		next.Register(imp)
	}
	return next
}

func (r *Registry) WithExtraImportersChecked(extra []Importer) (*Registry, error) {
	next := NewRegistry()
	for _, imp := range r.importers {
		next.Register(imp)
	}
	for _, imp := range extra {
		if imp == nil || imp.ID() == "" {
			continue
		}
		if next.ImporterByID(imp.ID()) != nil {
			return nil, fmt.Errorf("duplicate importer profile id %q", imp.ID())
		}
		next.Register(imp)
	}
	return next, nil
}

func IsBuiltinProfileID(id string) bool {
	if id == "bossa_csv" || id == "xtb_xlsx" {
		return true
	}
	defs, err := LoadEmbeddedProfiles()
	if err != nil {
		return false
	}
	for _, def := range defs {
		if def.ID == id {
			return true
		}
	}
	return false
}

func (r *Registry) SniffFile(file ExtractedFile) []DetectionMatch {
	var matches []DetectionMatch
	for _, imp := range r.importers {
		conf := imp.Detect(file)
		if conf <= 0 {
			continue
		}
		matches = append(matches, DetectionMatch{
			ProfileID:   imp.ID(),
			DisplayName: imp.DisplayName(),
			SourceSlug:  imp.SourceSlug(),
			Confidence:  conf,
		})
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Confidence != matches[j].Confidence {
			return matches[i].Confidence > matches[j].Confidence
		}
		return matches[i].ProfileID < matches[j].ProfileID
	})
	return matches
}

func (r *Registry) BestMatch(file ExtractedFile) (Importer, int, bool) {
	matches := r.SniffFile(file)
	if len(matches) == 0 || matches[0].Confidence < 50 {
		return nil, 0, false
	}
	imp := r.ImporterByID(matches[0].ProfileID)
	if imp == nil {
		return nil, 0, false
	}
	return imp, matches[0].Confidence, true
}

func LoadEmbeddedProfiles() ([]BrokerProfile, error) {
	return LoadProfilesFromFS(profiles.FS)
}

func LoadProfilesFromFS(fsys fs.FS) ([]BrokerProfile, error) {
	names, err := fs.Glob(fsys, "*.json")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	out := make([]BrokerProfile, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("read profile %s: %w", name, err)
		}
		var profile BrokerProfile
		if err := json.Unmarshal(data, &profile); err != nil {
			return nil, fmt.Errorf("parse profile %s: %w", name, err)
		}
		if err := ValidateBrokerProfile(profile); err != nil {
			return nil, fmt.Errorf("validate profile %s: %w", name, err)
		}
		if seen[profile.ID] {
			return nil, fmt.Errorf("duplicate profile id %q", profile.ID)
		}
		seen[profile.ID] = true
		out = append(out, profile)
	}
	return out, nil
}

func ProfilesToImporters(defs []BrokerProfile) ([]Importer, error) {
	out := make([]Importer, 0, len(defs))
	for _, def := range defs {
		imp, err := NewDeclarativeImporter(def)
		if err != nil {
			return nil, err
		}
		out = append(out, imp)
	}
	return out, nil
}

func DefaultRegistry() *Registry {
	reg := NewRegistry()
	defs, err := LoadEmbeddedProfiles()
	if err != nil {
		panic(fmt.Sprintf("load embedded import profiles: %v", err))
	}
	for _, def := range defs {
		imp, err := NewDeclarativeImporter(def)
		if err != nil {
			panic(fmt.Sprintf("build embedded importer %s: %v", def.ID, err))
		}
		reg.Register(imp)
	}
	reg.Register(BossaAdapter{})
	reg.Register(XTBAdapter{})
	return reg
}

func PreviewFiles(ctx context.Context, q sqlutil.Executor, imp Importer, files []ExtractedFile, opts PreviewOptions) (*UnifiedPreview, error) {
	return imp.Preview(ctx, q, files, opts)
}

func CommitFiles(ctx context.Context, mgr *db.DBManager, imp Importer, files []ExtractedFile, opts CommitOptions) (*UnifiedCommitResult, error) {
	return imp.Commit(ctx, mgr, files, opts)
}
