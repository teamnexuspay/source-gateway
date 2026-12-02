// SPDX-License-Identifier: Apache-2.0

package source

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/gateway/core"
	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
)

// The Nexus FXP APIs (spec 11.10): rates, tier improvements and PSP relationships. Every call is
// made as the calling FXP's own organisation, so an FXP only ever sees and changes its own data.
func (m *Module) fxpRoutes(mux *http.ServeMux) {
	fxp := func(h http.HandlerFunc) http.HandlerFunc { return m.Dir.Require(h, core.RoleFXP) }
	mux.HandleFunc("GET /v1/rates", fxp(m.listRates))
	mux.HandleFunc("GET /v1/rates/count", fxp(m.countRates))
	mux.HandleFunc("POST /v1/rates", fxp(m.createRate))
	mux.HandleFunc("DELETE /v1/rates/{id}", fxp(m.withdrawRate))
	mux.HandleFunc("GET /v1/tiers", fxp(m.listTiers))
	mux.HandleFunc("GET /v1/tiers/count", fxp(m.countTiers))
	mux.HandleFunc("POST /v1/tiers", fxp(m.createTier))
	mux.HandleFunc("GET /v1/tiers/{id}", fxp(m.getTier))
	mux.HandleFunc("DELETE /v1/tiers/{id}", fxp(m.withdrawTier))
	mux.HandleFunc("GET /v1/relationships/fxps/{fxpId}/psps", fxp(m.listRelationships))
	mux.HandleFunc("GET /v1/relationships/fxps/{fxpId}/psps/{pspId}", fxp(m.getRelationship))
	mux.HandleFunc("PUT /v1/relationships/fxps/{fxpId}/psps/{pspId}", fxp(m.updateRelationship))
}

func ts(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// RateView is the spec's RateResponse.
func RateView(r model.Rate) map[string]any {
	ia := func(a iso.Account) map[string]any {
		if a.IBAN != "" {
			return map[string]any{"addressTypeCode": "IBAN", "fields": map[string]string{"iban": a.IBAN}}
		}
		return map[string]any{"addressTypeCode": "ACCT", "fields": map[string]string{"accountNumber": a.Other}}
	}
	return map[string]any{"id": r.ID, "fxpId": r.FXPID, "sourceIAAccount": ia(r.SourceIA), "destinationIAAccount": ia(r.DestIA),
		"sourceCurrency": r.SourceCurrency, "destinationCurrency": r.DestinationCurrency, "sourceCountry": r.SourceCountry,
		"destinationCountry": r.DestinationCountry, "sourceIps": r.SourceIPS, "destinationIps": r.DestIPS, "rate": r.Rate,
		"createdDateTime": ts(r.CreatedAt), "isExpired": !r.ExpiredAt.IsZero(), "expiryDateTime": ts(r.ExpiredAt)}
}

// TierView is the spec's TierResponse.
func TierView(t model.Tier) map[string]any {
	return map[string]any{"tierId": t.ID, "fxpId": t.FXPID, "sourceCurrency": t.SourceCurrency, "threshold": t.Threshold,
		"improvementBps": t.ImprovementBps, "createdDateTime": ts(t.CreatedAt), "isExpired": !t.ExpiredAt.IsZero(),
		"expiryDateTime": ts(t.ExpiredAt)}
}

// RelationshipView is the spec's relationship record.
func RelationshipView(r model.Relationship) map[string]any {
	return map[string]any{"relationshipId": r.ID, "fxpId": r.FXPID, "pspId": r.PSPID, "pspImprovementBps": r.ImprovementBps,
		"createdDateTime": ts(r.CreatedAt), "updatedDateTime": ts(r.UpdatedAt)}
}

func (m *Module) query(w http.ResponseWriter, r *http.Request, out any, fn string, args ...string) bool {
	b, err := m.L.Evaluate(r.Context(), core.Caller(r).MSP, fn, args...)
	if err == nil {
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		core.LedgerError(w, err)
		return false
	}
	return true
}

func (m *Module) submit(w http.ResponseWriter, r *http.Request, out any, fn string, args ...string) bool {
	b, err := m.L.Submit(r.Context(), core.Caller(r).MSP, fn, args, nil)
	if err == nil && out != nil {
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		core.LedgerError(w, err)
		return false
	}
	return true
}

// includeExpired needs a limit (spec 11.10).
func includeExpired(w http.ResponseWriter, r *http.Request) (string, bool) {
	q := r.URL.Query()
	if q.Get("includeExpired") == "true" {
		if q.Get("limit") == "" {
			core.APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "includeExpired needs limit")
			return "", false
		}
		return "true", true
	}
	return "false", true
}

func (m *Module) rates(w http.ResponseWriter, r *http.Request) ([]model.Rate, bool) {
	exp, ok := includeExpired(w, r)
	if !ok {
		return nil, false
	}
	var rates []model.Rate
	if !m.query(w, r, &rates, "ListRates", exp) {
		return nil, false
	}
	q := r.URL.Query()
	var out []model.Rate
	for _, x := range rates {
		if (q.Get("sourceCurrency") == "" || x.SourceCurrency == q.Get("sourceCurrency")) &&
			(q.Get("destinationCurrency") == "" || x.DestinationCurrency == q.Get("destinationCurrency")) &&
			(q.Get("sourceIps") == "" || x.SourceIPS == q.Get("sourceIps")) &&
			(q.Get("destinationIps") == "" || x.DestIPS == q.Get("destinationIps")) {
			out = append(out, x)
		}
	}
	return out, true
}

func (m *Module) listRates(w http.ResponseWriter, r *http.Request) {
	rates, ok := m.rates(w, r)
	if !ok {
		return
	}
	page, next, err := core.Page(r, rates, 50, 100)
	if err != nil {
		core.APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", err.Error())
		return
	}
	items := []map[string]any{}
	for _, x := range page {
		items = append(items, RateView(x))
	}
	core.JSON(w, http.StatusOK, map[string]any{"items": items, "nextCursor": nullable(next)})
}

func (m *Module) countRates(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("includeExpired") == "true" && q.Get("limit") == "" {
		r.URL.RawQuery = q.Encode() + "&limit=100" // count needs no page
	}
	rates, ok := m.rates(w, r)
	if ok {
		core.JSON(w, http.StatusOK, map[string]int{"count": len(rates)})
	}
}

func (m *Module) createRate(w http.ResponseWriter, r *http.Request) {
	body, err := readJSON(w, r)
	if err != nil {
		core.APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", err.Error())
		return
	}
	var x model.Rate
	if m.submit(w, r, &x, "PublishRate", string(body)) {
		core.JSON(w, http.StatusOK, RateView(x))
	}
}

func (m *Module) withdrawRate(w http.ResponseWriter, r *http.Request) {
	var x model.Rate
	if m.submit(w, r, &x, "WithdrawRateByID", r.PathValue("id")) {
		core.JSON(w, http.StatusOK, RateView(x))
	}
}

func (m *Module) tiers(w http.ResponseWriter, r *http.Request) ([]model.Tier, bool) {
	exp, ok := includeExpired(w, r)
	if !ok {
		return nil, false
	}
	var tiers []model.Tier
	if !m.query(w, r, &tiers, "ListTiers", exp) {
		return nil, false
	}
	ccy := r.URL.Query().Get("sourceCurrency")
	var out []model.Tier
	for _, t := range tiers {
		if ccy == "" || t.SourceCurrency == ccy {
			out = append(out, t)
		}
	}
	return out, true
}

func (m *Module) listTiers(w http.ResponseWriter, r *http.Request) {
	tiers, ok := m.tiers(w, r)
	if !ok {
		return
	}
	page, next, err := core.Page(r, tiers, 50, 100)
	if err != nil {
		core.APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", err.Error())
		return
	}
	items := []map[string]any{}
	for _, t := range page {
		items = append(items, TierView(t))
	}
	core.JSON(w, http.StatusOK, map[string]any{"items": items, "nextCursor": nullable(next)})
}

func (m *Module) countTiers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("includeExpired") == "true" && q.Get("limit") == "" {
		r.URL.RawQuery = q.Encode() + "&limit=100"
	}
	tiers, ok := m.tiers(w, r)
	if ok {
		core.JSON(w, http.StatusOK, map[string]int{"count": len(tiers)})
	}
}

func (m *Module) createTier(w http.ResponseWriter, r *http.Request) {
	body, err := readJSON(w, r)
	if err != nil {
		core.APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", err.Error())
		return
	}
	var t model.Tier
	if m.submit(w, r, &t, "PutTier", string(body)) {
		core.JSON(w, http.StatusOK, TierView(t))
	}
}

func (m *Module) getTier(w http.ResponseWriter, r *http.Request) {
	var t model.Tier
	if m.query(w, r, &t, "GetTier", r.PathValue("id")) {
		core.JSON(w, http.StatusOK, TierView(t))
	}
}

func (m *Module) withdrawTier(w http.ResponseWriter, r *http.Request) {
	var t model.Tier
	if m.submit(w, r, &t, "WithdrawTier", r.PathValue("id")) {
		core.JSON(w, http.StatusOK, TierView(t))
	}
}

var bicLike = regexp.MustCompile(`^[A-Z0-9]{4}[A-Z]{2}[A-Z0-9]{2}([A-Z0-9]{3})?$`)

// pspAgent reads {pspId}: a BIC, a 20-character LEI or another member ID.
func pspAgent(id string) iso.Agent {
	switch {
	case bicLike.MatchString(id):
		return iso.Agent{BIC: id}
	case len(id) == 20:
		return iso.Agent{LEI: id}
	}
	return iso.Agent{MmbID: id}
}

func (m *Module) listRelationships(w http.ResponseWriter, r *http.Request) {
	var rels []model.Relationship
	if !m.query(w, r, &rels, "ListRelationships", "") {
		return
	}
	var mine []model.Relationship
	for _, x := range rels {
		if x.FXPID == r.PathValue("fxpId") {
			mine = append(mine, x)
		}
	}
	if len(rels) > 0 && len(mine) == 0 {
		core.APIError(w, http.StatusNotFound, "TE001", "NOT_FOUND", "FXP not found")
		return
	}
	page, next, err := core.Page(r, mine, 50, 100)
	if err != nil {
		core.APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", err.Error())
		return
	}
	items := []map[string]any{}
	for _, x := range page {
		items = append(items, RelationshipView(x))
	}
	core.JSON(w, http.StatusOK, map[string]any{"items": items, "nextCursor": nullable(next)})
}

func (m *Module) relationship(w http.ResponseWriter, r *http.Request) (model.Relationship, bool) {
	p, _ := json.Marshal(pspAgent(r.PathValue("pspId")))
	var x model.Relationship
	if !m.query(w, r, &x, "GetRelationship", string(p)) {
		return x, false
	}
	if x.FXPID != r.PathValue("fxpId") {
		core.APIError(w, http.StatusNotFound, "TE001", "NOT_FOUND", "relationship not found")
		return x, false
	}
	return x, true
}

func (m *Module) getRelationship(w http.ResponseWriter, r *http.Request) {
	if x, ok := m.relationship(w, r); ok {
		core.JSON(w, http.StatusOK, RelationshipView(x))
	}
}

func (m *Module) updateRelationship(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bps *int `json:"pspImprovementBps"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Bps == nil {
		core.APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "body must be {\"pspImprovementBps\": <integer ≥ 0>}")
		return
	}
	if _, ok := m.relationship(w, r); !ok {
		return
	}
	in, _ := json.Marshal(model.RelationshipInput{PSP: pspAgent(r.PathValue("pspId")), ImprovementBps: *body.Bps})
	var x model.Relationship
	if m.submit(w, r, &x, "SetPSPImprovement", string(in)) {
		core.JSON(w, http.StatusOK, RelationshipView(x))
	}
}

func readJSON(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	var raw json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&raw); err != nil {
		return nil, errors.New("body must be a JSON object")
	}
	return raw, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
