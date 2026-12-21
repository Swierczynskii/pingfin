package sqlutil

import "strings"

const (
	DefaultPerPage int64 = 10
	MaxPerPage     int64 = 100
)

type PageParams struct {
	Page    int64
	PerPage int64
}

func ClampPerPage(perPage int64) int64 {
	if perPage < 1 {
		return DefaultPerPage
	}
	if perPage > MaxPerPage {
		return MaxPerPage
	}
	return perPage
}

func ClampPage(page, perPage, total int64) int64 {
	perPage = ClampPerPage(perPage)
	if page < 1 || total <= 0 {
		return 1
	}
	last := (total + perPage - 1) / perPage
	if page > last {
		return last
	}
	return page
}

func NormalizePage(p PageParams) PageParams {
	if p.Page < 1 {
		p.Page = 1
	}
	p.PerPage = ClampPerPage(p.PerPage)
	return p
}

func (p PageParams) ClampToTotal(total int64) int64 {
	norm := NormalizePage(p)
	return ClampPage(norm.Page, norm.PerPage, total)
}

func OptStrArg(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return s
}

func OptIntArg(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func OptDateArg(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return s
}
