// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

// Directory knows the organisations this gateway serves and identifies callers by their mTLS
// client certificate (spec 11.7: the client's certificate maps to its Fabric MSP identity).
type Directory struct {
	byMSP  map[string]Org
	byCert map[string]Org
}

// NewDirectory indexes the configured organisations.
func NewDirectory(orgs []Org) *Directory {
	d := &Directory{byMSP: map[string]Org{}, byCert: map[string]Org{}}
	for _, o := range orgs {
		d.byMSP[o.MSP] = o
		for _, fp := range o.ClientCerts {
			d.byCert[strings.ToLower(strings.ReplaceAll(fp, ":", ""))] = o
		}
	}
	return d
}

// Org returns a served organisation.
func (d *Directory) Org(msp string) (Org, bool) { o, ok := d.byMSP[msp]; return o, ok }

type ctxKey struct{}

// Caller returns the organisation that made the request (set by Require).
func Caller(r *http.Request) Org { o, _ := r.Context().Value(ctxKey{}).(Org); return o }

// Require admits a request only from a known client certificate whose organisation has one of
// the roles.
func (d *Directory) Require(h http.HandlerFunc, roles ...Role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			APIError(w, http.StatusUnauthorized, "AE001", "UNAUTHENTICATED", "a client certificate is required")
			return
		}
		sum := sha256.Sum256(r.TLS.PeerCertificates[0].Raw)
		o, ok := d.byCert[hex.EncodeToString(sum[:])]
		if !ok {
			APIError(w, http.StatusUnauthorized, "AE001", "UNAUTHENTICATED", "unknown client certificate")
			return
		}
		allowed := false
		for _, role := range roles {
			allowed = allowed || o.Has(role)
		}
		if !allowed {
			APIError(w, http.StatusForbidden, "AE003", "FORBIDDEN", "this participant may not call this API")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, o)))
	}
}
