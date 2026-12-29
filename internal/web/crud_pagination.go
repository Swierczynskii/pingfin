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

type crudSortColumn struct {
	URL      string
	AriaSort string
}

func crudIsSortParam(k string) bool {
	switch k {
	case "sort", "dir", "redemption_sort", "redemption_dir", "as_of", "cpi":
		return true
	default:
		return false
	}
}

func crudNormalizeSort(vals map[string]string, sortParam, dirParam string, allowed []string) (string, string, string) {
	col := strings.ToLower(strings.TrimSpace(vals[sortParam]))
	if col == "" {
		return "", "", ""
	}
	valid := false
	for _, a := range allowed {
		if a == col {
			valid = true
			break
		}
	}
	if !valid {
		return "", "", ""
	}
	dir := strings.ToLower(strings.TrimSpace(vals[dirParam]))
	if dir != "asc" && dir != "desc" {
		dir = "asc"
	}
	return col, dir, col + "_" + dir
}

func crudBuildSortColumns(basePath, pageParam, perPageParam, sortParam, dirParam string, filters map[string]string, perPage int64, activeSort, activeDir string, allowed []string) map[string]crudSortColumn {
	out := make(map[string]crudSortColumn, len(allowed))
	for _, col := range allowed {
		aria := "none"
		nextDir := "asc"
		if activeSort == col {
			if activeDir == "asc" {
				aria = "ascending"
				nextDir = "desc"
			} else {
				aria = "descending"
				nextDir = "asc"
			}
		}
		params := make(map[string]string, len(filters)+2)
		for k, v := range filters {
			if k == pageParam || k == perPageParam || k == sortParam || k == dirParam {
				continue
			}
			if strings.TrimSpace(v) != "" {
				params[k] = v
			}
		}
		params[sortParam] = col
		params[dirParam] = nextDir
		out[col] = crudSortColumn{
			URL:      basePath + "?" + crudEncodeParams(params, pageParam, 1, perPageParam, perPage),
			AriaSort: aria,
		}
	}
	return out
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
	activeCount := 0
	for k := range clean {
		if !crudIsSortParam(k) {
			activeCount++
		}
	}
	v := crudPaginationView{
		BasePath: basePath, Page: page, PerPage: perPage, Total: total,
		TotalPages: totalPages, PageParam: pageParam, PerPageParam: perPageParam,
		ActiveFilterCount: activeCount, Filters: clean, Hidden: hidden,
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
