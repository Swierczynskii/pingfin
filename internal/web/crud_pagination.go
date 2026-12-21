package web

import (
	"net/url"
	"strconv"
	"strings"

	"pingfin/internal/sqlutil"
)

type crudPaginationView struct {
	BasePath          string
	Page              int64
	PerPage           int64
	Total             int64
	TotalPages        int64
	From              int64
	To                int64
	HasPrev           bool
	HasNext           bool
	PrevURL           string
	NextURL           string
	QueryString       string
	PageParam         string
	PerPageParam      string
	ActiveFilterCount int
	Filters           map[string]string
	Hidden            map[string]string
}

func crudCountActiveFilters(vals map[string]string, keys ...string) int {
	n := 0
	for _, k := range keys {
		if strings.TrimSpace(vals[k]) != "" {
			n++
		}
	}
	return n
}

func crudQueryVals(q url.Values) map[string]string {
	out := map[string]string{}
	for k, vs := range q {
		if len(vs) > 0 {
			out[k] = vs[0]
		}
	}
	return out
}

func crudValsFromForm(form formValues) map[string]string {
	out := map[string]string{}
	for k, v := range form {
		if strings.HasPrefix(k, "f_") {
			out[strings.TrimPrefix(k, "f_")] = v
		}
	}
	return out
}

func crudPageParams(vals map[string]string, pageParam, perPageParam string) (int64, int64) {
	page, _ := strconv.ParseInt(strings.TrimSpace(vals[pageParam]), 10, 64)
	perPage, _ := strconv.ParseInt(strings.TrimSpace(vals[perPageParam]), 10, 64)
	if page < 1 {
		page = 1
	}
	return page, sqlutil.ClampPerPage(perPage)
}

func crudFilterInt(vals map[string]string, key string) *int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(vals[key]), 10, 64)
	if err != nil || n <= 0 {
		return nil
	}
	return &n
}

func crudEncodeParams(filters map[string]string, pageParam string, page int64, perPageParam string, perPage int64) string {
	q := url.Values{}
	for k, v := range filters {
		if strings.TrimSpace(v) != "" {
			q.Set(k, v)
		}
	}
	q.Set(pageParam, strconv.FormatInt(page, 10))
	q.Set(perPageParam, strconv.FormatInt(perPage, 10))
	return q.Encode()
}

func crudBuildPagination(basePath, pageParam, perPageParam string, filters map[string]string, page, perPage, total int64) crudPaginationView {
	if pageParam == "" {
		pageParam = "page"
	}
	if perPageParam == "" {
		perPageParam = "per_page"
	}
	perPage = sqlutil.ClampPerPage(perPage)
	var totalPages int64
	if total > 0 {
		totalPages = (total + perPage - 1) / perPage
	}
	page = sqlutil.ClampPage(page, perPage, total)
	clean := map[string]string{}
	for k, v := range filters {
		if k == pageParam || k == perPageParam {
			continue
		}
		if strings.TrimSpace(v) != "" {
			clean[k] = v
		}
	}
	hidden := map[string]string{}
	for k, v := range clean {
		hidden[k] = v
	}
	hidden[pageParam] = strconv.FormatInt(page, 10)
	hidden[perPageParam] = strconv.FormatInt(perPage, 10)
	v := crudPaginationView{
		BasePath: basePath, Page: page, PerPage: perPage, Total: total,
		TotalPages: totalPages, PageParam: pageParam, PerPageParam: perPageParam,
		ActiveFilterCount: len(clean), Filters: clean, Hidden: hidden,
	}
	if total > 0 {
		v.From = (page-1)*perPage + 1
		v.To = page * perPage
		if v.To > total {
			v.To = total
		}
	}
	v.HasPrev = page > 1
	v.HasNext = totalPages > 0 && page < totalPages
	if v.HasPrev {
		v.PrevURL = basePath + "?" + crudEncodeParams(clean, pageParam, page-1, perPageParam, perPage)
	}
	if v.HasNext {
		v.NextURL = basePath + "?" + crudEncodeParams(clean, pageParam, page+1, perPageParam, perPage)
	}
	v.QueryString = crudEncodeParams(clean, pageParam, page, perPageParam, perPage)
	return v
}
