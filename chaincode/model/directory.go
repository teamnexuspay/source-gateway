// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"math/big"
	"sort"

	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/money"
)

// ---- address types and inputs (spec 11.2.2, 11.8.2) ----

// AddressType is one way to address a payment in a country, with the form inputs and where each
// value goes in the acmt.023 and pacs.008. Stored as the IPS (or its PDO) supplies it.
type AddressType struct {
	ID               string         `json:"addressTypeId"`
	Code             string         `json:"addressTypeCode"` // IBAN, ACCT or an ExternalProxyAccountType1Code
	Countries        []string       `json:"countries"`
	ClearingSystemID string         `json:"clearingSystemId,omitempty"`
	ProxyDirectoryID string         `json:"proxyDirectoryId,omitempty"`
	DisplayOrder     int            `json:"displayOrder"`
	Inputs           []AddressInput `json:"inputs"`
}

// AddressInput is one form field.
type AddressInput struct {
	ID         string            `json:"addressInputId"`
	Label      *InputLabel       `json:"label,omitempty"` // absent for hidden inputs
	Attributes InputAttributes   `json:"attributes"`
	XPath      map[string]string `json:"iso20022XPath"` // acmt023, pacs008 (null → absent)
}

// InputLabel is the label code and help text by language (English required).
type InputLabel struct {
	Code  string            `json:"code"`
	Title map[string]string `json:"title"`
}

// InputAttributes describe the HTML input.
type InputAttributes struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Pattern     string `json:"pattern,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Value       string `json:"value,omitempty"`
	Required    bool   `json:"required"`
}

// AddressTypesInput is PutAddressTypes' argument.
type AddressTypesInput struct {
	Country string        `json:"countryCode"`
	Types   []AddressType `json:"addressTypes"`
}

// PutAddressTypes replaces a country's address types (hub or that country's IPS, for itself or
// its proxy directory). Proxy codes listed here become the accepted proxy types for lookups.
func PutAddressTypes(c *Ctx, in AddressTypesInput) error {
	k, err := GetCountry(c, in.Country)
	if err != nil {
		return err
	}
	if c.Caller != k.IPSMSP && !c.isHub() {
		return fmt.Errorf("%w: only %s or the hub may set address types for %s", ErrForbidden, k.IPSMSP, k.Code)
	}
	seen := map[string]bool{}
	for _, t := range in.Types {
		if t.ID == "" || seen[t.ID] || t.Code == "" || len(t.Code) > 4 || len(t.Inputs) == 0 {
			return fmt.Errorf("%w: address type %q needs a unique addressTypeId, a code (≤ 4) and inputs", ErrInvalid, t.ID)
		}
		seen[t.ID] = true
		for _, i := range t.Inputs {
			if i.Attributes.Name == "" || i.Attributes.Type == "" {
				return fmt.Errorf("%w: input %q of %s needs attributes.name and attributes.type", ErrInvalid, i.ID, t.ID)
			}
			if i.Attributes.Type != "hidden" && (i.Label == nil || i.Label.Title["en"] == "") {
				return fmt.Errorf("%w: visible input %q of %s needs an English label", ErrInvalid, i.ID, t.ID)
			}
		}
	}
	sort.SliceStable(in.Types, func(i, j int) bool { return in.Types[i].DisplayOrder < in.Types[j].DisplayOrder })
	return c.put(c.key("addrtypes", k.Code), in.Types)
}

// AddressTypes returns a country's address types (empty if none are configured).
func AddressTypes(c *Ctx, country string) ([]AddressType, error) {
	if _, err := GetCountry(c, country); err != nil {
		return nil, err
	}
	out := []AddressType{}
	_, err := c.get(c.key("addrtypes", country), &out)
	return out, err
}

// proxyAccepted: a lookup's proxy type must be one of the country's address types, or of its
// proxyTypes list when no address types are configured (any type if neither is set).
func (c *Ctx) proxyAccepted(k Country, code string) (bool, error) {
	ts, err := AddressTypes(c, k.Code)
	if err != nil {
		return false, err
	}
	if len(ts) == 0 {
		return k.acceptsProxy(code), nil
	}
	for _, t := range ts {
		if t.Code == code {
			return true, nil
		}
	}
	return false, nil
}

// ---- financial institutions (spec 11.8.2) ----

// SAP is a Settlement Access Provider (its own Fabric organisation).
type SAP struct {
	MSP     string    `json:"msp"`
	Country string    `json:"countryCode"`
	Agent   iso.Agent `json:"agent"`
	Name    string    `json:"name"`
}

// PutSAP registers a SAP (hub only).
func PutSAP(c *Ctx, s SAP) error {
	if err := c.requireHub(); err != nil {
		return err
	}
	if _, err := GetCountry(c, s.Country); err != nil {
		return err
	}
	if !mspID.MatchString(s.MSP) || s.Agent.Empty() {
		return fmt.Errorf("%w: SAP needs msp and agent", ErrInvalid)
	}
	return c.put(c.key("sap", s.Country, s.Agent.Key()), s)
}

// Institution is the Financial institutions API object.
type Institution struct {
	Name      string    `json:"name"`
	FinInstID FinInstID `json:"finInstId"`
	Country   string    `json:"countryCode"`
	Roles     []string  `json:"roles"`
}

// FinInstID holds an institution's identifiers.
type FinInstID struct {
	BICFI   []string `json:"bicfi"`
	LEI     *string  `json:"lei"`
	OtherID []string `json:"otherId"`
}

// Institutions lists every onboarded PSP (active), FXP and SAP, merged by identifier and
// ordered by country then name.
func Institutions(c *Ctx) ([]Institution, error) {
	byKey := map[string]*Institution{}
	add := func(country string, a iso.Agent, name, role string) {
		k := country + "|" + a.Key()
		in := byKey[k]
		if in == nil {
			in = &Institution{Name: name, Country: country}
			switch {
			case a.BIC != "":
				in.FinInstID.BICFI = []string{a.BIC}
			case a.LEI != "":
				l := a.LEI
				in.FinInstID.LEI = &l
			default:
				in.FinInstID.OtherID = []string{a.MmbID}
			}
			if in.Name == "" {
				in.Name = a.ID()
			}
			byKey[k] = in
		}
		for _, r := range in.Roles {
			if r == role {
				return
			}
		}
		in.Roles = append(in.Roles, role)
	}
	each := func(prefix string, f func([]byte) error) error {
		kvs, err := c.S.ByPartialKey(prefix, nil, 0)
		if err != nil {
			return err
		}
		for _, kv := range kvs {
			if err := f(kv.Value); err != nil {
				return err
			}
		}
		return nil
	}
	if err := each("psp", func(b []byte) error {
		var p PSP
		if err := jsonUnmarshal(b, &p); err != nil {
			return err
		}
		if p.Active {
			add(p.Country, p.Agent, p.Name, "psp")
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := each("fxp", func(b []byte) error {
		var f FXP
		if err := jsonUnmarshal(b, &f); err != nil {
			return err
		}
		add(f.Country, f.Agent, f.Name, "fxp")
		return nil
	}); err != nil {
		return nil, err
	}
	if err := each("sap", func(b []byte) error {
		var s SAP
		if err := jsonUnmarshal(b, &s); err != nil {
			return err
		}
		add(s.Country, s.Agent, s.Name, "sap")
		return nil
	}); err != nil {
		return nil, err
	}
	out := make([]Institution, 0, len(byKey))
	for _, in := range byKey {
		sort.Strings(in.Roles)
		out = append(out, *in)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Country != out[j].Country {
			return out[i].Country < out[j].Country
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ---- PSPs providing their own FX (spec 11.4.3) ----

// OwnFXAccount records that a Source PSP holds the destination currency at a Destination SAP and
// may instruct on it, so it can be its own FXP towards that country.
type OwnFXAccount struct {
	PSPCountry         string      `json:"pspCountryCode"`
	PSP                iso.Agent   `json:"psp"`
	DestinationCountry string      `json:"destinationCountry"`
	Currency           string      `json:"currency"`
	SAP                iso.Agent   `json:"sap"`
	SAPMSP             string      `json:"sapMsp"`
	Account            iso.Account `json:"account"`
}

// PutOwnFXAccount registers it (hub, or the PSP's own IPS as part of onboarding).
func PutOwnFXAccount(c *Ctx, a OwnFXAccount) error {
	k, err := GetCountry(c, a.PSPCountry)
	if err != nil {
		return err
	}
	if c.Caller != k.IPSMSP && !c.isHub() {
		return fmt.Errorf("%w: only %s or the hub may register own-FX accounts for its PSPs", ErrForbidden, k.IPSMSP)
	}
	if _, ok, err := c.psp(a.PSPCountry, a.PSP); err != nil || !ok {
		return fmt.Errorf("%w: unknown PSP %s", ErrInvalid, a.PSP.Key())
	}
	d, err := GetCountry(c, a.DestinationCountry)
	if err != nil {
		return err
	}
	if !d.has(a.Currency) || a.SAP.Empty() || a.Account.Empty() {
		return fmt.Errorf("%w: own-FX account needs a destination currency, SAP and account", ErrInvalid)
	}
	return c.put(c.key("ownfx", a.PSPCountry, a.PSP.Key(), a.DestinationCountry, a.Currency), a)
}

// ownFXAccount finds the PSP's registered account matching the pacs.008's intermediary agent 2.
func (c *Ctx) ownFXAccount(country string, psp iso.Agent, ccy string, sap iso.Agent, acct iso.Account) (OwnFXAccount, bool, error) {
	kvs, err := c.S.ByPartialKey("ownfx", []string{country, psp.Key()}, 0)
	if err != nil {
		return OwnFXAccount{}, false, err
	}
	for _, kv := range kvs {
		var a OwnFXAccount
		if err := jsonUnmarshal(kv.Value, &a); err != nil {
			return a, false, err
		}
		if a.Currency == ccy && a.SAP == sap && a.Account == acct {
			return a, true, nil
		}
	}
	return OwnFXAccount{}, false, nil
}

// FeesAndAmountsRequest is GET /v1/fees-and-amounts.
type FeesAndAmountsRequest struct {
	Corridor
	AmountCurrency string    `json:"amountCurrency"`
	Amount         string    `json:"amount"`
	Rate           string    `json:"exchangeRate"`
	SourcePSP      iso.Agent `json:"sourcePsp"`
}

// FeesAndAmounts computes the settlement amounts and the Destination PSP fee for a Source PSP's
// own rate (stateless: no quote, no ledger write).
func FeesAndAmounts(c *Ctx, req FeesAndAmountsRequest) (money.Amounts, error) {
	src, ok, err := c.countryOfIPS(c.Caller)
	if err != nil {
		return money.Amounts{}, err
	}
	if !ok || src.Code != req.SourceCountry {
		return money.Amounts{}, fmt.Errorf("%w: only the IPS of %s may ask for it", ErrForbidden, req.SourceCountry)
	}
	if err := c.checkCorridor(req.Corridor); err != nil {
		return money.Amounts{}, err
	}
	if ok, err := c.activePSP(src.Code, req.SourcePSP); err != nil || !ok {
		return money.Amounts{}, fmt.Errorf("%w: source PSP %s is not onboarded and active", ErrNotFound, req.SourcePSP.Key())
	}
	r, _ := new(big.Rat).SetString(req.Rate)
	if r == nil || r.Sign() <= 0 {
		return money.Amounts{}, fmt.Errorf("%w: exchangeRate must be a positive decimal", ErrInvalid)
	}
	rate := money.RoundHalfUp(r, 8).FloatString(8)
	if req.AmountCurrency != req.SourceCurrency && req.AmountCurrency != req.DestinationCurrency {
		return money.Amounts{}, fmt.Errorf("%w: amountCurrency must be the source or destination currency", ErrInvalid)
	}
	amt, err := money.ParseIn(req.Amount, req.AmountCurrency)
	if err != nil || amt.Sign() <= 0 {
		return money.Amounts{}, fmt.Errorf("%w: amount must be positive", ErrInvalid)
	}
	dst, err := GetCountry(c, req.DestinationCountry)
	if err != nil {
		return money.Amounts{}, err
	}
	q := QuoteRequest{Corridor: req.Corridor, AmountCurrency: req.AmountCurrency, Amount: req.Amount, SourcePSP: req.SourcePSP}
	a, capped, err := amountsFor(amt, q, rate, dst.Fees[req.DestinationCurrency], src, dst)
	if err != nil {
		return a, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if capped {
		return money.Amounts{}, fmt.Errorf("%w: the amount exceeds an IPS maximum", ErrInvalid)
	}
	return a, nil
}
