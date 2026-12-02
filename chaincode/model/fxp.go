// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"math/big"
	"sort"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/money"
)

// ---- rates by intermediary-agent account (spec 11.10) ----

// IAAccount names one of the FXP's registered accounts: addressTypeCode IBAN (fields.iban) or
// ACCT (fields.accountNumber, optional fields.finInstId).
type IAAccount struct {
	AddressTypeCode string            `json:"addressTypeCode"`
	Fields          map[string]string `json:"fields"`
}

func (a IAAccount) account() (iso.Account, error) {
	switch a.AddressTypeCode {
	case "IBAN":
		if a.Fields["iban"] != "" {
			return iso.Account{IBAN: a.Fields["iban"]}, nil
		}
	case "ACCT":
		if a.Fields["accountNumber"] != "" {
			return iso.Account{Other: a.Fields["accountNumber"]}, nil
		}
	}
	return iso.Account{}, fmt.Errorf("%w: IA account needs addressTypeCode IBAN (fields.iban) or ACCT (fields.accountNumber)", ErrInvalid)
}

// resolveIA finds the caller's registered account matching a; it gives the country and currency.
func (c *Ctx) resolveIA(fxp string, a IAAccount) (FXPAccount, error) {
	want, err := a.account()
	if err != nil {
		return FXPAccount{}, err
	}
	kvs, err := c.S.ByPartialKey("fxpacct", []string{fxp}, 0)
	if err != nil {
		return FXPAccount{}, err
	}
	for _, kv := range kvs {
		var x FXPAccount
		if err := jsonUnmarshal(kv.Value, &x); err != nil {
			return FXPAccount{}, err
		}
		if x.Account == want && (a.Fields["finInstId"] == "" || a.Fields["finInstId"] == x.SAP.ID()) {
			return x, nil
		}
	}
	return FXPAccount{}, fmt.Errorf("%w: %s is not a registered account of %s", ErrInvalid, want.Key(), fxp)
}

// corridorOf turns the spec's create body into a corridor when IA accounts are given.
func (c *Ctx) corridorOf(in RateInput) (Corridor, error) {
	if in.SourceIA == nil && in.DestinationIA == nil {
		return in.Corridor, nil
	}
	if in.SourceIA == nil || in.DestinationIA == nil || in.Corridor != (Corridor{}) {
		return Corridor{}, fmt.Errorf("%w: give sourceIAAccount and destinationIAAccount, or the corridor, not both", ErrInvalid)
	}
	s, err := c.resolveIA(c.Caller, *in.SourceIA)
	if err != nil {
		return Corridor{}, err
	}
	d, err := c.resolveIA(c.Caller, *in.DestinationIA)
	if err != nil {
		return Corridor{}, err
	}
	return Corridor{SourceCountry: s.Country, SourceCurrency: s.Currency, DestinationCountry: d.Country, DestinationCurrency: d.Currency}, nil
}

// ListRates returns the caller FXP's live rates, or with includeExpired its history (newest
// first). Paging is done by the gateway.
func ListRates(c *Ctx, includeExpired bool) ([]Rate, error) {
	if _, ok, err := c.fxp(c.Caller); err != nil || !ok {
		return nil, fmt.Errorf("%w: %s is not a registered FXP", ErrForbidden, c.Caller)
	}
	prefix, attrs := "rate", []string{c.Caller}
	if includeExpired {
		prefix, attrs = "ratehist", nil
	}
	kvs, err := c.S.ByPartialKey(prefix, attrs, 0)
	if err != nil {
		return nil, err
	}
	out := []Rate{}
	cutoff := c.Now.AddDate(0, -13, 0)
	for _, kv := range kvs {
		var r Rate
		if err := jsonUnmarshal(kv.Value, &r); err != nil {
			return nil, err
		}
		if r.FXP != c.Caller || (includeExpired && r.CreatedAt.Before(cutoff)) {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// WithdrawRateByID withdraws one of the caller's live rates (DELETE /v1/rates/{id}).
func WithdrawRateByID(c *Ctx, id string) (Rate, error) {
	var r Rate
	ok, err := c.get(c.key("ratehist", id), &r)
	if err != nil {
		return r, err
	}
	if !ok || r.FXP != c.Caller {
		return Rate{}, fmt.Errorf("%w: rate %s", ErrNotFound, id)
	}
	if !r.ExpiredAt.IsZero() {
		return Rate{}, fmt.Errorf("%w: rate %s is no longer live", ErrNotFound, id)
	}
	return WithdrawRate(c, r.Corridor)
}

// ---- tier improvements (spec 11.10) ----

// Tier improves every rate of an FXP for a source currency by ImprovementBps for amounts at or
// above Threshold (in the source currency). It survives rate replacement.
type Tier struct {
	ID             string    `json:"tierId"`
	FXP            string    `json:"fxp"`
	FXPID          string    `json:"fxpId,omitempty"`
	SourceCurrency string    `json:"sourceCurrency"`
	Threshold      string    `json:"threshold"`
	ImprovementBps int       `json:"improvementBps"`
	CreatedAt      time.Time `json:"createdDateTime"`
	ExpiredAt      time.Time `json:"expiryDateTime,omitempty"`
}

// TierInput is POST /v1/tiers.
type TierInput struct {
	SourceCurrency string `json:"sourceCurrency"`
	Threshold      string `json:"threshold"`
	ImprovementBps int    `json:"improvementBps"`
}

// PutTier creates the caller's tier, replacing a live one with the same currency and threshold.
func PutTier(c *Ctx, in TierInput) (Tier, error) {
	if _, ok, err := c.fxp(c.Caller); err != nil || !ok {
		return Tier{}, fmt.Errorf("%w: %s is not a registered FXP", ErrForbidden, c.Caller)
	}
	if !money.ValidCurrency(in.SourceCurrency) {
		return Tier{}, fmt.Errorf("%w: sourceCurrency", ErrInvalid)
	}
	th, err := money.Parse(in.Threshold)
	if err != nil || th.Sign() <= 0 {
		return Tier{}, fmt.Errorf("%w: threshold must be a positive decimal", ErrInvalid)
	}
	if in.ImprovementBps < 1 || in.ImprovementBps > 10000 {
		return Tier{}, fmt.Errorf("%w: improvementBps must be an integer from 1", ErrInvalid)
	}
	norm := th.FloatString(5)
	live := c.key("tier", c.Caller, in.SourceCurrency, norm)
	var prev Tier
	if ok, err := c.get(live, &prev); err != nil {
		return Tier{}, err
	} else if ok {
		prev.ExpiredAt = c.Now
		if err := c.put(c.key("tierhist", prev.ID), prev); err != nil {
			return Tier{}, err
		}
	}
	f, _, _ := c.fxp(c.Caller)
	t := Tier{ID: ids.UUIDFromSeed(c.TxID, "tier"), FXP: c.Caller, FXPID: f.Agent.ID(), SourceCurrency: in.SourceCurrency, Threshold: in.Threshold,
		ImprovementBps: in.ImprovementBps, CreatedAt: c.Now}
	if err := c.put(c.key("tierhist", t.ID), t); err != nil {
		return Tier{}, err
	}
	return t, c.put(live, t)
}

// WithdrawTier expires one of the caller's live tiers.
func WithdrawTier(c *Ctx, id string) (Tier, error) {
	t, err := GetTier(c, id)
	if err != nil {
		return t, err
	}
	if !t.ExpiredAt.IsZero() {
		return Tier{}, fmt.Errorf("%w: tier %s is no longer live", ErrNotFound, id)
	}
	th, _ := money.Parse(t.Threshold)
	t.ExpiredAt = c.Now
	if err := c.put(c.key("tierhist", t.ID), t); err != nil {
		return t, err
	}
	return t, c.S.DelState(c.key("tier", c.Caller, t.SourceCurrency, th.FloatString(5)))
}

// GetTier returns one of the caller's tiers.
func GetTier(c *Ctx, id string) (Tier, error) {
	var t Tier
	ok, err := c.get(c.key("tierhist", id), &t)
	if err != nil {
		return t, err
	}
	if !ok || t.FXP != c.Caller {
		return Tier{}, fmt.Errorf("%w: tier %s", ErrNotFound, id)
	}
	return t, nil
}

// ListTiers returns the caller's live tiers, or with includeExpired the last 13 months.
func ListTiers(c *Ctx, includeExpired bool) ([]Tier, error) {
	if _, ok, err := c.fxp(c.Caller); err != nil || !ok {
		return nil, fmt.Errorf("%w: %s is not a registered FXP", ErrForbidden, c.Caller)
	}
	prefix, attrs := "tier", []string{c.Caller}
	if includeExpired {
		prefix, attrs = "tierhist", nil
	}
	kvs, err := c.S.ByPartialKey(prefix, attrs, 0)
	if err != nil {
		return nil, err
	}
	out := []Tier{}
	cutoff := c.Now.AddDate(0, -13, 0)
	for _, kv := range kvs {
		var t Tier
		if err := jsonUnmarshal(kv.Value, &t); err != nil {
			return nil, err
		}
		if t.FXP == c.Caller && !(includeExpired && t.CreatedAt.Before(cutoff)) {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// tierBps is the improvement of the FXP's highest live tier the source amount reaches.
func (c *Ctx) tierBps(fxp, ccy string, amount *big.Rat) (int, error) {
	kvs, err := c.S.ByPartialKey("tier", []string{fxp, ccy}, 0)
	if err != nil {
		return 0, err
	}
	best, bps := new(big.Rat), 0
	for _, kv := range kvs {
		var t Tier
		if err := jsonUnmarshal(kv.Value, &t); err != nil {
			return 0, err
		}
		th, err := money.Parse(t.Threshold)
		if err != nil {
			continue
		}
		if amount.Cmp(th) >= 0 && th.Cmp(best) >= 0 {
			best, bps = th, t.ImprovementBps
		}
	}
	return bps, nil
}

// ---- FXP–PSP relationships (spec 11.10) ----

// Relationship lets an FXP quote to a PSP; the FXP may set a PSP improvement in basis points.
type Relationship struct {
	ID             string    `json:"relationshipId"`
	FXP            string    `json:"fxp"`
	FXPID          string    `json:"fxpId"`
	PSPCountry     string    `json:"pspCountryCode"`
	PSP            iso.Agent `json:"psp"`
	PSPID          string    `json:"pspId"`
	ImprovementBps int       `json:"pspImprovementBps"`
	CreatedAt      time.Time `json:"createdDateTime"`
	UpdatedAt      time.Time `json:"updatedDateTime"`
}

// RelationshipInput is the operator's create (CAP portal) or the FXP's improvement update.
type RelationshipInput struct {
	FXP            string    `json:"fxp"` // MSP; for updates the caller
	PSPCountry     string    `json:"pspCountryCode"`
	PSP            iso.Agent `json:"psp"`
	ImprovementBps int       `json:"pspImprovementBps"`
}

func (c *Ctx) relKey(fxp string, p iso.Agent) string { return c.key("rel", fxp, p.Key()) }

// PutRelationship creates (or keeps) a relationship; only the operator may (spec: CAP portal).
func PutRelationship(c *Ctx, in RelationshipInput) (Relationship, error) {
	if err := c.requireHub(); err != nil {
		return Relationship{}, err
	}
	f, ok, err := c.fxp(in.FXP)
	if err != nil || !ok {
		return Relationship{}, fmt.Errorf("%w: unknown FXP %s", ErrInvalid, in.FXP)
	}
	if _, ok, err := c.psp(in.PSPCountry, in.PSP); err != nil || !ok {
		return Relationship{}, fmt.Errorf("%w: unknown PSP %s in %s", ErrInvalid, in.PSP.Key(), in.PSPCountry)
	}
	var r Relationship
	if ok, err := c.get(c.relKey(in.FXP, in.PSP), &r); err != nil {
		return r, err
	} else if ok {
		return r, nil
	}
	if in.ImprovementBps < 0 {
		return Relationship{}, fmt.Errorf("%w: pspImprovementBps", ErrInvalid)
	}
	r = Relationship{ID: ids.UUIDFromSeed(c.TxID, "relationship"), FXP: in.FXP, FXPID: f.Agent.ID(), PSPCountry: in.PSPCountry,
		PSP: in.PSP, PSPID: in.PSP.ID(), ImprovementBps: in.ImprovementBps, CreatedAt: c.Now, UpdatedAt: c.Now}
	return r, c.put(c.relKey(in.FXP, in.PSP), r)
}

// EndRelationship removes a relationship (operator only); quotes already issued stay valid.
func EndRelationship(c *Ctx, in RelationshipInput) error {
	if err := c.requireHub(); err != nil {
		return err
	}
	return c.S.DelState(c.relKey(in.FXP, in.PSP))
}

// SetPSPImprovement is the FXP's PUT /v1/relationships/fxps/{fxpId}/psps/{pspId}.
func SetPSPImprovement(c *Ctx, in RelationshipInput) (Relationship, error) {
	if in.ImprovementBps < 0 || in.ImprovementBps > 10000 {
		return Relationship{}, fmt.Errorf("%w: pspImprovementBps must be an integer ≥ 0", ErrInvalid)
	}
	r, err := GetRelationship(c, in.PSP)
	if err != nil {
		return r, err
	}
	r.ImprovementBps, r.UpdatedAt = in.ImprovementBps, c.Now
	return r, c.put(c.relKey(c.Caller, in.PSP), r)
}

// GetRelationship returns the caller FXP's relationship with a PSP.
func GetRelationship(c *Ctx, psp iso.Agent) (Relationship, error) {
	var r Relationship
	ok, err := c.get(c.relKey(c.Caller, psp), &r)
	if err != nil {
		return r, err
	}
	if !ok {
		return r, fmt.Errorf("%w: no relationship with %s", ErrNotFound, psp.Key())
	}
	return r, nil
}

// ListRelationships returns the caller FXP's relationships (the hub may list any FXP's).
func ListRelationships(c *Ctx, fxp string) ([]Relationship, error) {
	if fxp == "" {
		fxp = c.Caller
	}
	if fxp != c.Caller && !c.isHub() {
		return nil, fmt.Errorf("%w: relationships of %s", ErrForbidden, fxp)
	}
	kvs, err := c.S.ByPartialKey("rel", []string{fxp}, 0)
	if err != nil {
		return nil, err
	}
	out := []Relationship{}
	for _, kv := range kvs {
		var r Relationship
		if err := jsonUnmarshal(kv.Value, &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// improve applies bps to an 8-decimal rate: rate × (1 + bps/10000), rounded half up to 8 places.
func improve(rate string, bps int) string {
	if bps == 0 {
		return rate
	}
	r, _ := new(big.Rat).SetString(rate)
	f := new(big.Rat).SetFrac64(int64(10000+bps), 10000)
	return money.RoundHalfUp(new(big.Rat).Mul(r, f), 8).FloatString(8)
}
