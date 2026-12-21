package web

import "testing"

var benchTranslateSink string

func BenchmarkTranslateForLang(b *testing.B) {
	tr, err := NewTranslator()
	if err != nil {
		b.Fatal(err)
	}
	for _, lang := range []string{"en", "pl"} {
		fn := tr.TranslateForLang(lang)
		b.Run(lang, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				benchTranslateSink = fn("dashboard.net_worth")
				benchTranslateSink = fn("dashboard.net_worth_ccy", "ccy", "PLN")
			}
		})
	}
	b.Run("TranslateUnnormalizedPL", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchTranslateSink = tr.Translate(" PL ", "dashboard.net_worth")
		}
	})
}
