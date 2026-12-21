// Per-page html/template loader (ADR 8): one template set per page and
// per language (base.html + shared partials + page template) in a
// map keyed by (lang, page), so {{define "content"}} / {{define "scripts"}}
// never collide across pages. Page templates define "content" (required
// for full pages), and may define "head_extra" and "scripts"; an HTMX
// partial render executes a named define (usually "content") instead of
// the full base page. The FuncMap provides t, tojson (template.JS),
// default, dict/list, arithmetic and formatting helpers.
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

// Banner is the render model for partials/banner.html.
type Banner struct {
	Level       string // info|success|warning|error (validated in template)
	Title       string
	Message     string
	Dismissible bool
}

// NavItem is one sidebar/mobile navigation entry in base.html.
type NavItem struct {
	Key   string
	Label string
	Href  string
}

// buildNavItems constructs the base.html navigation items for lang.
func (t *Translator) buildNavItems(lang string) []NavItem {
	return []NavItem{
		{Key: "dashboard", Label: t.Translate(lang, "nav.dashboard"), Href: "/"},
		{Key: "investments", Label: t.Translate(lang, "nav.investments"), Href: "/investments"},
		{Key: "bonds", Label: t.Translate(lang, "nav.bonds"), Href: "/bonds"},
		{Key: "transactions", Label: t.Translate(lang, "nav.transactions"), Href: "/transactions"},
		{Key: "settings", Label: t.Translate(lang, "nav.settings"), Href: "/settings"},
	}
}

// navItems builds (once) and returns the cached per-language slices.
func (t *Translator) navItems() ([]NavItem, []NavItem) {
	t.navOnce.Do(func() {
		t.navEN = t.buildNavItems(db.UILanguageEN)
		t.navPL = t.buildNavItems(db.UILanguagePL)
	})
	return t.navEN, t.navPL
}

// NavItemsFor returns the base.html navigation items translated to lang.
// The slice is cached per language on the Translator (pin-9293) and
// shared across requests: callers must not mutate it. A nil Translator
// builds a fresh slice (Translate's nil path yields the keys), matching
// the previous behavior for template-only callers.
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
	root string // template name executed for a full render of this entry
	// load, when set, lazily parses this entry on first use (pin-o9af
	// cold start: page templates parse on first render instead of
	// before Listen). load runs at most once; tmpl/err hold its result.
	// A parse error therefore surfaces as a render error, not a startup
	// failure — the eager-parse test (TestAllTemplatesParseEagerly)
	// keeps syntax errors failing CI. NOTE: pin-xdys (idle RSS) will
	// likely revisit this mechanism; keep changes scoped here.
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

// Templates is the parsed per-(lang,page) template registry.
type Templates struct {
	translator *Translator
	appVersion string
	pages      map[string]*templateEntry
	// mu guards baseByLang/pageCache: lazy first-render parsing may run
	// concurrently from multiple handlers.
	mu sync.Mutex
	// baseByLang holds the shared base+partials set parsed once per
	// language (pin-o9af); page sets are clones of it, never parses of
	// the shared files again. Masters are never parsed into after
	// caching, so sharing/cloning them for execution is safe.
	baseByLang map[string]*template.Template
	// pageCache maps (lang, hash(page sources)) to a parsed master set,
	// so pages registered with identical sources (the CRUD sections)
	// parse once per language instead of once per page name.
	pageCache map[string]*template.Template
}

type sharedTemplateSources struct{ base, banner, etlStatus, quoteFreshness string }

// loadSharedTemplateSources reads the shared template files once per
// process instead of once per parseSet call.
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

// stubDefines guarantees base.html's named templates exist even when a
// page does not define them; page defines (parsed afterwards) override.
const stubDefines = `{{define "content"}}{{end}}{{define "head_extra"}}{{end}}{{define "scripts"}}{{end}}`

func readTemplateFile(fsys embed.FS, path string) (string, error) {
	data, err := fsys.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read template %s: %w", path, err)
	}
	return string(data), nil
}

// NewTemplates parses the base + shared partials for both languages.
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
	return ts, nil
}

// RegisterPage registers base + shared partials + the given page
// template files (paths in the embedded templates FS) as a new page
// for both languages. Files are read eagerly (missing-file errors
// still fail at registration), but parsing is deferred to first
// render (pin-o9af). Page files should {{define "content"}} and
// optionally "head_extra" / "scripts".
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

// ParsePage registers raw page template sources (no FS needed; used by
// tests and by downstream pages that embed their sources elsewhere).
// Parsing is deferred to first render (pin-o9af); a syntax error then
// surfaces as a render error — see TestAllTemplatesParseEagerly.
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

// ensureAllParsed resolves every registered entry, returning the first
// parse error. Used by tests to keep lazy templates honest in CI.
func (ts *Templates) ensureAllParsed() error {
	for key, entry := range ts.pages {
		if _, err := entry.resolve(); err != nil {
			return fmt.Errorf("template entry %q: %w", key, err)
		}
	}
	return nil
}

// sharedBase returns the base+stub+partials set for lang, parsed once
// per language per Templates instance (pin-o9af cold start: previously
// these files were re-read and re-parsed for every one of the ~38 sets).
// Callers must hold ts.mu and Clone it before parsing page sources.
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

// pageSet returns a template set for one page in one language: the
// shared base cloned, with pageSources parsed on top. Identical
// pageSources (per language) reuse a cached master parse — the CRUD
// sections register the same sources under six page names. The cached
// master itself is returned (no per-page Clone — cloning a CRUD-sized
// set costs ~1ms and execution never mutates a parsed template);
// callers must therefore never Parse into the returned set.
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
		"t":      ts.translator.TranslateForLang(lang),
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

// Translator returns the templates' translator.
func (ts *Templates) Translator() *Translator { return ts.translator }

// AppVersion returns the version injected into template data.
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

// prepareData copies data and injects Lang/AppVersion/Title/ActiveNav/
// NavItems defaults (without overriding caller-provided values).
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

// templateBufPool recycles HTML render buffers (pin-9293): a fresh
// bytes.Buffer per response grew to 20-60 KiB and churned the GC on
// every page view. Buffers are Reset before Put and discarded once
// they exceed 64 KiB so peak RSS never bloats from one huge page.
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

// RenderPartial renders a registered partial entry (e.g. "banner",
// "etl_status") with the given status code.
func (ts *Templates) RenderPartial(w http.ResponseWriter, r *http.Request, name string, data map[string]any, statusCode int) error {
	entry, err := ts.lookupEntry(r, name, data)
	if err != nil {
		return err
	}
	return ts.execute(w, r, entry, entry.root, data, statusCode)
}

// RenderPageOrPartial renders the partial for HTMX requests and the full
// page otherwise (port of app.render_page_or_partial). If partialKey is
// a registered entry name it is rendered standalone; otherwise it is
// executed as a named template (e.g. "content") inside the full page set.
// An empty partialKey always renders the full page.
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
