// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"net/http"
	"regexp"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/nexus/money"
)

// CountryView is the Countries API response (spec 11.8.2). Phase 3 adds required message
// elements, address types and financial institutions.
type CountryView struct {
	CountryCode string              `json:"countryCode"`
	Name        string              `json:"name"`
	Currencies  []CurrencyView      `json:"currencies"`
	Required    map[string][]string `json:"requiredMessageElements"`
	Priorities  []string            `json:"supportedInstructionPriorities"`
	SLA         map[string]int      `json:"sla"`
}

// CurrencyView is one currency of a country.
type CurrencyView struct {
	Code          string `json:"currencyCode"`
	Name          string `json:"currencyName,omitempty"`
	DecimalPlaces int    `json:"decimalPlaces"`
	MaxAmount     string `json:"maxAmount,omitempty"`
	MinAmount     string `json:"minAmount,omitempty"`
}

func countryView(k model.Country) CountryView {
	req := append([]string{}, k.RequiredElements...)
	v := CountryView{CountryCode: k.Code, Name: k.Name, Priorities: []string{"NORM"}, Required: map[string][]string{"pacs008": req},
		SLA: map[string]int{"normalPaymentMaxExecutionTimeout": int(k.Timeout(false).Seconds())}}
	if k.HighPriority {
		v.Priorities = append(v.Priorities, "HIGH")
		v.SLA["highPaymentMaxExecutionTimeout"] = int(k.Timeout(true).Seconds())
	}
	for _, c := range k.Currencies {
		v.Currencies = append(v.Currencies, CurrencyView{Code: c, Name: k.CurrencyNames[c], DecimalPlaces: money.Decimals(c), MaxAmount: k.MaxAmount[c], MinAmount: k.MinAmount[c]})
	}
	return v
}

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

func (s *Shared) countries(w http.ResponseWriter, r *http.Request) {
	b, err := s.L.Evaluate(r.Context(), Caller(r).MSP, "ListCountries")
	if err != nil {
		LedgerError(w, err)
		return
	}
	var ks []model.Country
	if err := json.Unmarshal(b, &ks); err != nil {
		LedgerError(w, err)
		return
	}
	out := []CountryView{}
	for _, k := range ks {
		out = append(out, countryView(k))
	}
	Cached(w, r, out)
}

func (s *Shared) country(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !countryCode.MatchString(code) {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "countryCode must be two uppercase letters")
		return
	}
	b, err := s.L.Evaluate(r.Context(), Caller(r).MSP, "GetCountry", code)
	if err != nil {
		LedgerError(w, err)
		return
	}
	var k model.Country
	if err := json.Unmarshal(b, &k); err != nil {
		LedgerError(w, err)
		return
	}
	Cached(w, r, countryView(k))
}

func (s *Shared) addressTypes(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !countryCode.MatchString(code) {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "countryCode must be two uppercase letters")
		return
	}
	b, err := s.L.Evaluate(r.Context(), Caller(r).MSP, "GetAddressTypes", code)
	if err != nil {
		LedgerError(w, err)
		return
	}
	var ts []model.AddressType
	if err := json.Unmarshal(b, &ts); err != nil {
		LedgerError(w, err)
		return
	}
	Cached(w, r, ts)
}

func (s *Shared) institutions(r *http.Request) ([]model.Institution, error) {
	b, err := s.L.Evaluate(r.Context(), Caller(r).MSP, "ListInstitutions")
	if err != nil {
		return nil, err
	}
	var all []model.Institution
	return all, json.Unmarshal(b, &all)
}

func hasRole(in model.Institution, role string) bool {
	if role == "any" {
		return true
	}
	for _, x := range in.Roles {
		if x == role {
			return true
		}
	}
	return false
}

var roles = map[string]bool{"psp": true, "fxp": true, "sap": true, "any": true}

// finInsts is GET /v1/fin-insts[/{role}]: cursor-paged, default 20.
func (s *Shared) finInsts(w http.ResponseWriter, r *http.Request) {
	role := r.PathValue("role")
	if role == "" {
		role = "any"
	}
	if !roles[role] {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "finInstRole must be psp, fxp, sap or any")
		return
	}
	all, err := s.institutions(r)
	if err != nil {
		LedgerError(w, err)
		return
	}
	var sel []model.Institution
	for _, in := range all {
		if hasRole(in, role) {
			sel = append(sel, in)
		}
	}
	page, next, err := Page(r, sel, 20, 100)
	if err != nil {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", err.Error())
		return
	}
	if page == nil {
		page = []model.Institution{}
	}
	JSON(w, http.StatusOK, map[string]any{"finInsts": page, "nextCursor": nullable(next)})
}

// finInst is GET /v1/fin-insts/any/{type}/{id}: BE019 unsupported ID type, BE020 not found.
func (s *Shared) finInst(w http.ResponseWriter, r *http.Request) {
	typ, id := r.PathValue("type"), r.PathValue("id")
	if typ != "BICFI" && typ != "LEI" && typ != "otherId" {
		APIError(w, http.StatusBadRequest, "BE019", "UNSUPPORTED_FIN_INST_ID_TYPE", "finInstIdType must be BICFI, LEI or otherId")
		return
	}
	if len(id) < 1 || len(id) > 35 {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "finInstId must be 1–35 characters")
		return
	}
	all, err := s.institutions(r)
	if err != nil {
		LedgerError(w, err)
		return
	}
	for _, in := range all {
		ids := in.FinInstID.BICFI
		switch typ {
		case "LEI":
			ids = nil
			if in.FinInstID.LEI != nil {
				ids = []string{*in.FinInstID.LEI}
			}
		case "otherId":
			ids = in.FinInstID.OtherID
		}
		for _, x := range ids {
			if x == id {
				Cached(w, r, in)
				return
			}
		}
	}
	APIError(w, http.StatusNotFound, "BE020", "FIN_INST_NOT_FOUND", "no institution with that identifier")
}

// countryFinInsts is GET /v1/countries/{code}/fin-insts/{role}: a plain array.
func (s *Shared) countryFinInsts(w http.ResponseWriter, r *http.Request) {
	code, role := r.PathValue("code"), r.PathValue("role")
	if !countryCode.MatchString(code) || !roles[role] {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "countryCode must be two uppercase letters and finInstRole psp, fxp, sap or any")
		return
	}
	all, err := s.institutions(r)
	if err != nil {
		LedgerError(w, err)
		return
	}
	out := []model.Institution{}
	for _, in := range all {
		if in.Country == code && hasRole(in, role) {
			out = append(out, in)
		}
	}
	Cached(w, r, out)
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
