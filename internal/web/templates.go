package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"pingfin/internal/db"
)

//go:embed templates
var templatesFS embed.FS

type Banner struct {
	Level       string
	Title       string
	Message     string
	Dismissible bool
}

type NavItem struct {
	Key   string
	Label string
	Href  string
}

func (t *Translator) buildNavItems(lang string) []NavItem {
	return []NavItem{
		{Key: "dashboard", Label: t.Translate(lang, "nav.dashboard"), Href: "/"},
		{Key: "investments", Label: t.Translate(lang, "nav.investments"), Href: "/investments"},
		{Key: "bonds", Label: t.Translate(lang, "nav.bonds"), Href: "/bonds"},
		{Key: "operations", Label: t.Translate(lang, "nav.operations"), Href: "/operations"},
		{Key: "settings", Label: t.Translate(lang, "nav.settings"), Href: "/settings"},
	}
}

func (t *Translator) navItems() ([]NavItem, []NavItem) {
	t.navOnce.Do(func() {
		t.navEN = t.buildNavItems(db.UILanguageEN)
		t.navPL = t.buildNavItems(db.UILanguagePL)
	})
	return t.navEN, t.navPL
}

func (t *Translator) NavItemsFor(lang string) []NavItem {
	if t == nil {
		return t.buildNavItems(lang)
	}
	en, pl := t.navItems()
	if NormalizeLang(lang) == db.UILanguagePL {
		return pl
	}
	return en
}

type templateEntry struct {
	tmpl *template.Template
	root string
	load func() (*template.Template, error)
	once sync.Once
	err  error
}

func (e *templateEntry) resolve() (*template.Template, error) {
	if e.load != nil {
		e.once.Do(func() { e.tmpl, e.err = e.load() })
	}
	return e.tmpl, e.err
}

type Templates struct {
	translator *Translator
	appVersion string
	pages      map[string]*templateEntry
	mu         sync.Mutex
	baseByLang map[string]*template.Template
	pageCache  map[string]*template.Template
}

type sharedTemplateSources struct{ base, banner, etlStatus, quoteFreshness string }

var loadSharedTemplateSources = sync.OnceValues(func() (sharedTemplateSources, error) {
	base, err := readTemplateFile(templatesFS, "templates/base.html")
	if err != nil {
		return sharedTemplateSources{}, err
	}
	banner, err := readTemplateFile(templatesFS, "templates/partials/banner.html")
	if err != nil {
		return sharedTemplateSources{}, err
	}
	etlStatus, err := readTemplateFile(templatesFS, "templates/partials/etl_status.html")
	if err != nil {
		return sharedTemplateSources{}, err
	}
	quoteFreshness, err := readTemplateFile(templatesFS, "templates/partials/quote_freshness.html")
	if err != nil {
		return sharedTemplateSources{}, err
	}
	return sharedTemplateSources{base: base, banner: banner, etlStatus: etlStatus, quoteFreshness: quoteFreshness}, nil
})

func templateKey(lang, name string) string { return NormalizeLang(lang) + "\x00" + name }

var templateLangs = []string{"en", "pl"}

const stubDefines = `{{define "content"}}{{end}}{{define "head_extra"}}{{end}}{{define "scripts"}}{{end}}`

func readTemplateFile(fsys embed.FS, path string) (string, error) {
	data, err := fsys.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read template %s: %w", path, err)
	}
	return string(data), nil
}

func (ts *Templates) registerUnifiedImportTemplates() error {
	pageFiles := []string{
		"templates/imports/unified.html",
		"templates/partials/crud_tabs.html",
		"templates/imports/partials/unified_preview.html",
		"templates/imports/partials/generic_mapper.html",
	}
	if err := ts.RegisterPage("import_unified", pageFiles...); err != nil {
		return err
	}
	partialSrc, err := readTemplateFile(templatesFS, "templates/imports/partials/unified_preview.html")
	if err != nil {
		return err
	}
	mapperSrc, err := readTemplateFile(templatesFS, "templates/imports/partials/generic_mapper.html")
	if err != nil {
		return err
	}
	for _, lang := range templateLangs {
		lang := lang
		ts.pages[templateKey(lang, "import_unified_preview")] = &templateEntry{
			root: "unified_preview",
			load: func() (*template.Template, error) {
				set, err := ts.pageSet(lang, []string{partialSrc, mapperSrc})
				if err != nil {
					return nil, fmt.Errorf("register partial %q (%s): %w", "import_unified_preview", lang, err)
				}
				return set, nil
			},
		}
		ts.pages[templateKey(lang, "unified_presets")] = &templateEntry{
			root: "unified_presets",
			load: func() (*template.Template, error) {
				set, err := ts.pageSet(lang, []string{partialSrc, mapperSrc})
				if err != nil {
					return nil, fmt.Errorf("register partial %q (%s): %w", "unified_presets", lang, err)
				}
				return set, nil
			},
		}
	}
	return nil
}

func NewTemplates(translator *Translator, appVersion string) (*Templates, error) {
	if translator == nil {
		var err error
		translator, err = NewTranslator()
		if err != nil {
			return nil, err
		}
	}
	ts := &Templates{
		translator: translator, appVersion: appVersion,
		pages:      make(map[string]*templateEntry),
		baseByLang: make(map[string]*template.Template),
		pageCache:  make(map[string]*template.Template),
	}
	for _, lang := range templateLangs {
		shared, err := ts.pageSet(lang, nil)
		if err != nil {
			return nil, err
		}
		ts.pages[templateKey(lang, "banner")] = &templateEntry{tmpl: shared, root: "banner"}
		ts.pages[templateKey(lang, "etl_status")] = &templateEntry{tmpl: shared, root: "etl_status"}
		ts.pages[templateKey(lang, "base")] = &templateEntry{tmpl: shared, root: "base.html"}
	}
	if err := ts.registerUnifiedImportTemplates(); err != nil {
		return nil, err
	}
	return ts, nil
}

func (ts *Templates) RegisterPage(name string, files ...string) error {
	contents := make([]string, 0, len(files))
	for _, path := range files {
		content, err := readTemplateFile(templatesFS, path)
		if err != nil {
			return err
		}
		contents = append(contents, content)
	}
	for _, lang := range templateLangs {
		ts.pages[templateKey(lang, name)] = &templateEntry{
			root: "base.html",
			load: func() (*template.Template, error) {
				set, err := ts.pageSet(lang, contents)
				if err != nil {
					return nil, fmt.Errorf("register page %q (%s): %w", name, lang, err)
				}
				return set, nil
			},
		}
	}
	return nil
}

func (ts *Templates) ParsePage(name string, sources ...string) error {
	for _, lang := range templateLangs {
		ts.pages[templateKey(lang, name)] = &templateEntry{
			root: "base.html",
			load: func() (*template.Template, error) {
				set, err := ts.pageSet(lang, sources)
				if err != nil {
					return nil, fmt.Errorf("parse page %q (%s): %w", name, lang, err)
				}
				return set, nil
			},
		}
	}
	return nil
}

func (ts *Templates) ensureAllParsed() error {
	for key, entry := range ts.pages {
		if _, err := entry.resolve(); err != nil {
			return fmt.Errorf("template entry %q: %w", key, err)
		}
	}
	return nil
}

func (ts *Templates) sharedBase(lang string) (*template.Template, error) {
	if ts.baseByLang == nil {
		ts.baseByLang = make(map[string]*template.Template)
	}
	if base, ok := ts.baseByLang[lang]; ok {
		return base, nil
	}
	srcs, err := loadSharedTemplateSources()
	if err != nil {
		return nil, err
	}
	set := template.New("base.html").Funcs(ts.funcMap(lang)).Option("missingkey=default")
	for _, src := range []string{srcs.base, stubDefines, srcs.banner, srcs.etlStatus, srcs.quoteFreshness} {
		set, err = set.Parse(src)
		if err != nil {
			return nil, fmt.Errorf("parse base template (%s): %w", lang, err)
		}
	}
	ts.baseByLang[lang] = set
	return set, nil
}

func pageSourcesKey(lang string, sources []string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(lang))
	for _, s := range sources {
		_, _ = h.Write([]byte(strconv.Itoa(len(s))))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (ts *Templates) pageSet(lang string, pageSources []string) (*template.Template, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.pageCache == nil {
		ts.pageCache = make(map[string]*template.Template)
	}
	key := pageSourcesKey(lang, pageSources)
	if master, ok := ts.pageCache[key]; ok {
		return master, nil
	}
	base, err := ts.sharedBase(lang)
	if err != nil {
		return nil, err
	}
	set, err := base.Clone()
	if err != nil {
		return nil, fmt.Errorf("clone base template (%s): %w", lang, err)
	}
	for _, src := range pageSources {
		set, err = set.Parse(src)
		if err != nil {
			return nil, fmt.Errorf("parse page template (%s): %w", lang, err)
		}
	}
	ts.pageCache[key] = set
	return set, nil
}

func (ts *Templates) funcMap(lang string) template.FuncMap {
	return template.FuncMap{
		"t": ts.translator.TranslateForLang(lang),
		"tEnum": func(category string, value any) string {
			return ts.translator.TranslateEnum(lang, category, value)
		},
		"tojson": toJSON,
		"upper":  func(value any) string { return strings.ToUpper(fmt.Sprint(value)) },
		"join": func(sep string, values any) string {
			items := []string{}
			v := reflect.ValueOf(values)
			if v.Kind() == reflect.Slice || v.Kind() == reflect.Array {
				for i := 0; i < v.Len(); i++ {
					items = append(items, fmt.Sprint(v.Index(i).Interface()))
				}
			} else if values != nil {
				items = append(items, fmt.Sprint(values))
			}
			return strings.Join(items, sep)
		},
	}
}

func toJSON(value any) (template.JS, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("tojson: %w", err)
	}
	return template.JS(data), nil
}

func (ts *Templates) Translator() *Translator { return ts.translator }

func (ts *Templates) AppVersion() string { return ts.appVersion }

func resolveLang(r *http.Request, data map[string]any) string {
	lang := ""
	if r != nil {
		lang = LangFromContext(r.Context())
	}
	if v, ok := data["Lang"]; ok {
		if s, ok := v.(string); ok && s != "" {
			lang = s
		}
	}
	return NormalizeLang(lang)
}

func (ts *Templates) prepareData(r *http.Request, data map[string]any) map[string]any {
	out := make(map[string]any, len(data)+5)
	for k, v := range data {
		out[k] = v
	}
	lang := resolveLang(r, out)
	out["Lang"] = lang
	if _, ok := out["AppVersion"]; !ok {
		out["AppVersion"] = ts.appVersion
	}
	if v, ok := out["Title"]; !ok || isEmptyValue(v) {
		out["Title"] = "PingFin"
	}
	if v, ok := out["ActiveNav"]; !ok || isEmptyValue(v) {
		out["ActiveNav"] = "dashboard"
	}
	if _, ok := out["NavItems"]; !ok {
		out["NavItems"] = ts.translator.NavItemsFor(lang)
	}
	return out
}

func isEmptyValue(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok {
		return s == ""
	}
	return false
}

func (ts *Templates) lookupEntry(r *http.Request, name string, data map[string]any) (*templateEntry, error) {
	lang := resolveLang(r, data)
	entry, ok := ts.pages[templateKey(lang, name)]
	if !ok {
		return nil, fmt.Errorf("template %q not registered for lang %q", name, lang)
	}
	if _, err := entry.resolve(); err != nil {
		return nil, err
	}
	return entry, nil
}

var templateBufPool = sync.Pool{
	New: func() any { return new(bytes.Buffer) },
}

const maxPooledTemplateBuf = 64 << 10

func (ts *Templates) execute(w http.ResponseWriter, r *http.Request, entry *templateEntry, templateName string, data map[string]any, statusCode int) error {
	tmpl, err := entry.resolve()
	if err != nil {
		return err
	}
	prepared := ts.prepareData(r, data)
	buf := templateBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		buf.Reset()
		if buf.Cap() <= maxPooledTemplateBuf {
			templateBufPool.Put(buf)
		}
	}()
	if err := tmpl.ExecuteTemplate(buf, templateName, prepared); err != nil {
		return fmt.Errorf("execute template %q: %w", templateName, err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if statusCode != 0 {
		w.WriteHeader(statusCode)
	}
	_, err = buf.WriteTo(w)
	return err
}

func (ts *Templates) RenderPartial(w http.ResponseWriter, r *http.Request, name string, data map[string]any, statusCode int) error {
	entry, err := ts.lookupEntry(r, name, data)
	if err != nil {
		return err
	}
	return ts.execute(w, r, entry, entry.root, data, statusCode)
}

func (ts *Templates) RenderPageOrPartial(w http.ResponseWriter, r *http.Request, fullKey, partialKey string, data map[string]any, statusCode int) error {
	if partialKey != "" && r != nil && IsHtmxRequest(r) {
		if entry, err := ts.lookupEntry(r, partialKey, data); err == nil {
			return ts.execute(w, r, entry, entry.root, data, statusCode)
		}
		entry, err := ts.lookupEntry(r, fullKey, data)
		if err != nil {
			return err
		}
		if entry.tmpl.Lookup(partialKey) != nil {
			return ts.execute(w, r, entry, partialKey, data, statusCode)
		}
		return ts.execute(w, r, entry, entry.root, data, statusCode)
	}
	entry, err := ts.lookupEntry(r, fullKey, data)
	if err != nil {
		return err
	}
	return ts.execute(w, r, entry, entry.root, data, statusCode)
}
