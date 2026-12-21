package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shopspring/decimal"
)

// BenchmarkTemplateRenderFullPage measures a full base.html render
// (pin-9293 buffer pooling): allocs/op should drop once execute()
// reuses pooled buffers instead of a fresh bytes.Buffer per render.
func BenchmarkTemplateRenderFullPage(b *testing.B) {
	ts := testTemplates(&testing.T{})
	req := langRequest("en")
	data := map[string]any{"Ccy": "PLN", "Title": "Dash"}
	// Warm the lazy parse.
	rec := httptest.NewRecorder()
	if err := ts.RenderPageOrPartial(rec, req, "testpage", "content", data, http.StatusOK); err != nil {
		b.Fatalf("warmup render: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		if err := ts.RenderPageOrPartial(rec, req, "testpage", "content", data, http.StatusOK); err != nil {
			b.Fatalf("render: %v", err)
		}
	}
}

func BenchmarkNavItemsFor(b *testing.B) {
	tr := mustTranslator(&testing.T{})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		lang := "en"
		if i%2 == 1 {
			lang = "pl"
		}
		_ = tr.NavItemsFor(lang)
	}
}

func BenchmarkInvFormatMoney(b *testing.B) {
	v := decimal.RequireFromString("1234567.89")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = invFormatMoney(&v, "PLN")
	}
}

func BenchmarkBondsFormatPln(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = bondsFormatPln(1065529)
	}
}
