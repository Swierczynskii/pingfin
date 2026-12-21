package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"pingfin/internal/timeutil"
)

var reportingCurrencies = []string{"PLN", "USD"}

type formValues map[string]string

func (f formValues) Get(key string) string { return f[key] }

func (f formValues) Or(key, def string) string {
	if v, ok := f[key]; ok {
		return v
	}
	return def
}

func parseFormBody(body []byte) formValues {
	out := formValues{}
	values, err := url.ParseQuery(string(body))
	if err != nil && values == nil {
		return out
	}
	for k, vs := range values {
		if len(vs) > 0 {
			out[k] = vs[len(vs)-1]
		}
	}
	return out
}

func parseURLForm(r *http.Request) formValues {
	out := formValues{}
	_ = r.ParseForm()
	for k, vs := range r.PostForm {
		if len(vs) > 0 {
			out[k] = vs[0]
		}
	}
	return out
}

func pathID(r *http.Request, name string) (int64, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(r.PathValue(name)), 10, 64)
	return v, err == nil
}

func parseReportingCurrency(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "USD") {
		return "USD"
	}
	return "PLN"
}

func parseAsOfDate(raw string) (time.Time, error) {
	return parseAsOfDateAt(raw, time.Now())
}

func parseAsOfDateAt(raw string, now time.Time) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return timeutil.Date(now.Year(), now.Month(), now.Day()), nil
	}
	t, err := time.Parse(timeutil.DateLayout, trimmed)
	if err != nil {
		msg := fmt.Sprintf("Invalid as_of date '%s'. Use YYYY-MM-DD.", raw)
		return time.Time{}, errors.New(msg)
	}
	return t, nil
}

func parseAsOfOr400(w http.ResponseWriter, raw string) (time.Time, bool) {
	asOf, err := parseAsOfDate(raw)
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return time.Time{}, false
	}
	return asOf, true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONDetail(w http.ResponseWriter, status int, detail string) {
	writeJSON(w, status, map[string]string{"detail": detail})
}

func setHTMXStatusBannerHeaders(w http.ResponseWriter) {
	w.Header().Set("HX-Retarget", "#status-banner")
	w.Header().Set("HX-Reswap", "innerHTML")
}

func writeHTMXBanner(w http.ResponseWriter, r *http.Request, ts *Templates, lang string, banner Banner, status int) {
	setHTMXStatusBannerHeaders(w)
	data := map[string]any{
		"Lang":   lang,
		"Banner": banner,
	}
	if ts != nil {
		if err := ts.RenderPartial(w, r, "banner", data, status); err == nil {
			return
		}
	}
	writeJSONDetail(w, status, banner.Message)
}

func setBanner(data map[string]any, banner *Banner, extraKey string) {
	if banner == nil {
		return
	}
	data["Banner"] = *banner
	if extraKey != "" {
		data[extraKey] = *banner
	}
}

func readMultipartFileHeader(fh *multipart.FileHeader) ([]byte, error) {
	f, err := fh.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

func readMultipartFile(r *http.Request, field string) ([]byte, string, bool, error) {
	if r.MultipartForm != nil {
		if files := r.MultipartForm.File[field]; len(files) > 0 {
			data, err := readMultipartFileHeader(files[0])
			if err != nil {
				return nil, "", false, err
			}
			return data, files[0].Filename, true, nil
		}
	}
	return nil, "", false, nil
}

func extractUploadedFileBytes(r *http.Request, maxMemory int64, malformedErr error) ([]byte, error) {
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(contentType, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxMemory); err != nil && r.MultipartForm == nil {
			return nil, malformedErr
		}
		if r.MultipartForm != nil {
			if data, _, ok, err := readMultipartFile(r, "file"); ok || err != nil {
				return data, err
			}
			for _, files := range r.MultipartForm.File {
				if len(files) == 0 {
					continue
				}
				return readMultipartFileHeader(files[0])
			}
			for _, vals := range r.MultipartForm.Value {
				if len(vals) > 0 {
					return []byte(vals[0]), nil
				}
			}
		}
		return nil, malformedErr
	}
	return io.ReadAll(r.Body)
}
