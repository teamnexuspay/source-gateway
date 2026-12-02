// SPDX-License-Identifier: Apache-2.0

package core

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Page cuts items by the request's cursor and limit (default def, at most max). The cursor is an
// opaque offset; the ledger order is stable, so pages do not overlap.
func Page[T any](r *http.Request, items []T, def, max int) ([]T, string, error) {
	limit := def
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > max {
			return nil, "", fmt.Errorf("limit must be 1–%d", max)
		}
		limit = n
	}
	start := 0
	if c := r.URL.Query().Get("cursor"); c != "" {
		b, err := base64.RawURLEncoding.DecodeString(c)
		if err == nil {
			start, err = strconv.Atoi(strings.TrimPrefix(string(b), "o:"))
		}
		if err != nil || start < 0 || start > len(items) {
			return nil, "", fmt.Errorf("invalid cursor")
		}
	}
	end := min(start+limit, len(items))
	next := ""
	if end < len(items) {
		next = base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(end)))
	}
	return items[start:end], next, nil
}

// Cached writes reference data with an ETag and Cache-Control (up to 300 s, spec 11.8.2) and
// answers 304 when If-None-Match matches.
func Cached(w http.ResponseWriter, r *http.Request, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		APIError(w, http.StatusInternalServerError, "TE099", "INTERNAL_ERROR", "encoding failed")
		return
	}
	sum := sha256.Sum256(b)
	etag := `"` + base64.RawURLEncoding.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "max-age=300")
	if inm := r.Header.Get("If-None-Match"); inm != "" && (inm == etag || inm == "*") {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(append(b, '\n'))
}
