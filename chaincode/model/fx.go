// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"math/big"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/money"
)

// QuoteValidity is how long a quote is honoured from issue (spec 11.3: 600 seconds).
const QuoteValidity = 600 * time.Second

// Corridor is a source→destination country and currency pair.
type Corridor struct {
	SourceCountry       string `json:"sourceCountry"`
	SourceCurrency      string `json:"sourceCurrency"`
	DestinationCountry  string `json:"destinationCountry"`
	DestinationCurrency string `json:"destinationCurrency"`
}

func (k Corridor) attrs() []string {
	return []string{k.SourceCountry, k.SourceCurrency, k.DestinationCountry, k.DestinationCurrency}
}

// Rate is an FXP's base rate for a corridor: destination units per source unit, 8 decimals.
// A new rate supersedes the live one; old rates stay in the history (never deleted), so the
// rate behind any past quote can be proved (spec 11.10).
type Rate struct {
	ID        string      `json:"rateId"`
	FXP       string      `json:"fxp"`
	FXPID     string      `json:"fxpId,omitempty"`
	Corridor              // embedded
	SourceIPS string      `json:"sourceIps,omitempty"`
	DestIPS   string      `json:"destinationIps,omitempty"`
	SourceIA  iso.Account `json:"sourceIAAccount,omitempty"`
	DestIA    iso.Account `json:"destinationIAAccount,omitempty"`
	Rate      string      `json:"rate"`
	CreatedAt time.Time   `json:"createdDateTime"`
	ExpiredAt time.Time   `json:"expiryDateTime,omitempty"`
	Withdrawn bool        `json:"withdrawn,omitempty"`
}

// RateInput is what an FXP posts (POST /v1/rates): the spec's pair of intermediary-agent
// accounts, or the corridor directly.
type RateInput struct {
	Corridor
	SourceIA      *IAAccount `json:"sourceIAAccount,omitempty"`
	DestinationIA *IAAccount `json:"destinationIAAccount,omitempty"`
	Rate          string     `json:"rate"`
}

// PublishRate stores the caller FXP's new rate for a corridor and expires the previous one.
func PublishRate(c *Ctx, in RateInput) (Rate, error) {
	if _, ok, err := c.fxp(c.Caller); err != nil || !ok {
		return Rate{}, fmt.Errorf("%w: %s is not a registered FXP", ErrForbidden, c.Caller)
	}
	if !money.ValidRate(in.Rate) {
		return Rate{}, fmt.Errorf("%w: rate %q must have exactly 8 decimals", ErrInvalid, in.Rate)
	}
	k, err := c.corridorOf(in)
	if err != nil {
		return Rate{}, err
	}
	in.Corridor = k
	if err := c.checkCorridor(in.Corridor); err != nil {
		return Rate{}, err
	}
	var accts [2]FXPAccount
	for i, side := range [][2]string{{in.SourceCountry, in.SourceCurrency}, {in.DestinationCountry, in.DestinationCurrency}} {
		a, ok, err := c.fxpAccount(c.Caller, side[0], side[1])
		if err != nil || !ok {
			return Rate{}, fmt.Errorf("%w: %s has no registered account in %s %s", ErrInvalid, c.Caller, side[0], side[1])
		}
		accts[i] = a
	}
	f, _, _ := c.fxp(c.Caller)
	srcK, _ := GetCountry(c, in.SourceCountry)
	dstK, _ := GetCountry(c, in.DestinationCountry)
	liveKey := c.key("rate", append([]string{c.Caller}, in.attrs()...)...)
	var prev Rate
	if ok, err := c.get(liveKey, &prev); err != nil {
		return Rate{}, err
	} else if ok {
		prev.ExpiredAt = c.Now
		if err := c.put(c.key("ratehist", prev.ID), prev); err != nil {
			return Rate{}, err
		}
	}
	r := Rate{ID: ids.UUIDFromSeed(c.TxID, "rate"), FXP: c.Caller, FXPID: f.Agent.ID(), Corridor: in.Corridor,
		SourceIPS: srcK.IPSAgent.ID(), DestIPS: dstK.IPSAgent.ID(), SourceIA: accts[0].Account, DestIA: accts[1].Account,
		Rate: in.Rate, CreatedAt: c.Now}
	if err := c.put(c.key("ratehist", r.ID), r); err != nil {
		return Rate{}, err
	}
	return r, c.put(liveKey, r)
}

// WithdrawRate expires the caller's live rate for a corridor (DELETE /v1/rates). Quotes already
// issued on it stay valid until their own expiry.
func WithdrawRate(c *Ctx, k Corridor) (Rate, error) {
	liveKey := c.key("rate", append([]string{c.Caller}, k.attrs()...)...)
	var r Rate
	if ok, err := c.get(liveKey, &r); err != nil {
		return r, err
	} else if !ok {
		return r, fmt.Errorf("%w: no live rate", ErrNotFound)
	}
	r.ExpiredAt, r.Withdrawn = c.Now, true
	if err := c.put(c.key("ratehist", r.ID), r); err != nil {
		return r, err
	}
	return r, c.S.DelState(liveKey)
}

func (c *Ctx) checkCorridor(k Corridor) error {
	src, err := GetCountry(c, k.SourceCountry)
	if err != nil {
		return err
	}
	dst, err := GetCountry(c, k.DestinationCountry)
	if err != nil {
		return err
	}
	if !src.has(k.SourceCurrency) || !dst.has(k.DestinationCurrency) {
		return fmt.Errorf("%w: currency not configured for the country", ErrInvalid)
	}
	if k.SourceCurrency == k.DestinationCurrency {
		return fmt.Errorf("%w: source and destination currency are the same", ErrInvalid)
	}
	return nil
}

// Quote is one FXP's offer for a payment, stored so the pacs.008 can be checked against it.
type Quote struct {
	QuoteID        string        `json:"quoteId"`
	Demo           bool          `json:"demo,omitempty"`
	RequestID      string        `json:"quoteRequestId"`
	FXP            string        `json:"fxp"`
	FXPAgent       iso.Agent     `json:"fxpAgent"`
	RateID         string        `json:"rateId"`
	Corridor                     // embedded
	SourcePSP      iso.Agent     `json:"sourcePsp"`
	Issued         time.Time     `json:"issuedDateTime"`
	Expiry         time.Time     `json:"expiryDateTime"`
	Amounts        money.Amounts `json:"amounts"`
	Capped         bool          `json:"cappedToMaxAmount"`
	BaseRate       string        `json:"baseRate"`
	TierBps        int           `json:"tierImprovementBps,omitempty"`
	PSPBps         int           `json:"pspImprovementBps,omitempty"`
	IntrmyAgt1     iso.Agent     `json:"intermediaryAgent1"`
	IntrmyAgt1Acct iso.Account   `json:"intermediaryAgent1Account"`
	IntrmyAgt2     iso.Agent     `json:"intermediaryAgent2"`
	IntrmyAgt2Acct iso.Account   `json:"intermediaryAgent2Account"`
	SAP1MSP        string        `json:"sourceSapMsp"`
	SAP2MSP        string        `json:"destinationSapMsp"`
}

// QuoteRequest is GET /v1/quotes.
type QuoteRequest struct {
	Corridor
	AmountCurrency string    `json:"amountCurrency"`
	Amount         string    `json:"amount"`
	SourcePSP      iso.Agent `json:"sourcePsp"`
	Demo           bool      `json:"demo,omitempty"`
}

// QuoteResponse lists every eligible FXP's quote (empty if none).
type QuoteResponse struct {
	RequestID string       `json:"quoteRequestId"`
	Request   QuoteRequest `json:"request"`
	Quotes    []Quote      `json:"quotes"`
}

// CreateQuotes computes and stores a quote from every live rate for the corridor. Only the
// source country's IPS may call it (on behalf of its PSP); FXPs cannot list quotes (spec 11.3).
func CreateQuotes(c *Ctx, req QuoteRequest) (QuoteResponse, error) {
	if req.Demo {
		c.Demo = true
	}
	req.Demo = c.Demo
	src, ok, err := c.countryOfIPS(c.Caller)
	if err != nil {
		return QuoteResponse{}, err
	}
	if !ok || src.Code != req.SourceCountry {
		return QuoteResponse{}, fmt.Errorf("%w: only the IPS of %s may request quotes for it", ErrForbidden, req.SourceCountry)
	}
	if err := c.checkCorridor(req.Corridor); err != nil {
		return QuoteResponse{}, err
	}
	if req.AmountCurrency != req.SourceCurrency && req.AmountCurrency != req.DestinationCurrency {
		return QuoteResponse{}, fmt.Errorf("%w: amountCurrency must be the source or destination currency", ErrInvalid)
	}
	amt, err := money.ParseIn(req.Amount, req.AmountCurrency)
	if err != nil || amt.Sign() <= 0 {
		return QuoteResponse{}, fmt.Errorf("%w: amount must be positive", ErrInvalid)
	}
	if ok, err := c.activePSP(src.Code, req.SourcePSP); err != nil || !ok {
		return QuoteResponse{}, fmt.Errorf("%w: source PSP %s is not onboarded and active", ErrForbidden, req.SourcePSP.Key())
	}
	dst, err := GetCountry(c, req.DestinationCountry)
	if err != nil {
		return QuoteResponse{}, err
	}
	fee := dst.Fees[req.DestinationCurrency]

	rates, err := c.S.ByPartialKey("rate", nil, 0)
	if err != nil {
		return QuoteResponse{}, err
	}
	resp := QuoteResponse{RequestID: ids.UUIDFromSeed(c.TxID, "request"), Request: req, Quotes: []Quote{}}
	for _, kv := range rates {
		var r Rate
		if err := jsonUnmarshal(kv.Value, &r); err != nil {
			return QuoteResponse{}, err
		}
		if r.Corridor != req.Corridor {
			continue
		}
		f, ok, err := c.fxp(r.FXP)
		if err != nil {
			return QuoteResponse{}, err
		}
		a1, ok1, _ := c.fxpAccount(r.FXP, req.SourceCountry, req.SourceCurrency)
		a2, ok2, _ := c.fxpAccount(r.FXP, req.DestinationCountry, req.DestinationCurrency)
		if !ok || !ok1 || !ok2 {
			continue
		}
		// An FXP quotes only to PSPs it has a relationship with (spec 11.10).
		var rel Relationship
		if found, err := c.get(c.relKey(r.FXP, req.SourcePSP), &rel); err != nil {
			return QuoteResponse{}, err
		} else if !found {
			continue
		}
		// Improvements: the highest tier the source amount reaches plus the PSP improvement.
		base, err := quoteAmounts(amt, req, r.Rate, fee, src, dst)
		if err != nil {
			continue // e.g. an amount below what the fee consumes: this FXP cannot quote it
		}
		srcAmt, _ := money.Parse(base.a.SourceInterbank)
		tbps, err := c.tierBps(r.FXP, req.SourceCurrency, srcAmt)
		if err != nil {
			return QuoteResponse{}, err
		}
		rate := improve(r.Rate, tbps+rel.ImprovementBps)
		qa, err := quoteAmounts(amt, req, rate, fee, src, dst)
		if err != nil {
			continue
		}
		amounts, capped := qa.a, qa.capped
		q := Quote{QuoteID: ids.UUIDFromSeed(c.TxID, "quote", r.ID), Demo: c.Demo, RequestID: resp.RequestID, FXP: r.FXP, FXPAgent: f.Agent,
			RateID: r.ID, Corridor: r.Corridor, SourcePSP: req.SourcePSP, Issued: c.Now, Expiry: c.Now.Add(QuoteValidity),
			Amounts: amounts, Capped: capped, BaseRate: r.Rate, TierBps: tbps, PSPBps: rel.ImprovementBps, IntrmyAgt1: a1.SAP, IntrmyAgt1Acct: a1.Account, IntrmyAgt2: a2.SAP,
			IntrmyAgt2Acct: a2.Account, SAP1MSP: a1.SAPMSP, SAP2MSP: a2.SAPMSP}
		if err := c.put(c.key("quote", q.QuoteID), q); err != nil {
			return QuoteResponse{}, err
		}
		resp.Quotes = append(resp.Quotes, q)
	}
	return resp, nil
}

// quoteAmounts works out the amounts and applies the source and destination maximums.
type quoted struct {
	a      money.Amounts
	capped bool
}

func quoteAmounts(amt *big.Rat, req QuoteRequest, rate string, fee money.FeeFormula, src, dst Country) (quoted, error) {
	a, capped, err := amountsFor(amt, req, rate, fee, src, dst)
	return quoted{a, capped}, err
}

func amountsFor(amt *big.Rat, req QuoteRequest, rate string, fee money.FeeFormula, src, dst Country) (money.Amounts, bool, error) {
	var a money.Amounts
	var err error
	if req.AmountCurrency == req.SourceCurrency {
		a, err = money.FromSource(amt, req.SourceCurrency, req.DestinationCurrency, rate, fee)
	} else {
		a, err = money.FromDestination(amt, req.SourceCurrency, req.DestinationCurrency, rate, fee)
	}
	if err != nil {
		return a, false, err
	}
	capped := false
	if max, ok := src.MaxAmount[req.SourceCurrency]; ok && !leq(a.SourceInterbank, max) {
		m, _ := money.Parse(max)
		if a, err = money.FromSource(m, req.SourceCurrency, req.DestinationCurrency, rate, fee); err != nil {
			return a, false, err
		}
		capped = true
	}
	if max, ok := dst.MaxAmount[req.DestinationCurrency]; ok && !leq(a.DestInterbank, max) {
		m, _ := money.Parse(max)
		r, _ := new(big.Rat).SetString(rate)
		s := money.RoundDown(new(big.Rat).Quo(m, r), money.Decimals(req.SourceCurrency))
		if a, err = money.FromSource(s, req.SourceCurrency, req.DestinationCurrency, rate, fee); err != nil {
			return a, false, err
		}
		capped = true
	}
	if new(big.Rat).SetFrac64(0, 1).Cmp(mustRat(a.Credited)) >= 0 {
		return a, false, fmt.Errorf("%w: nothing left after the fee", ErrInvalid)
	}
	return a, capped, nil
}

func mustRat(s string) *big.Rat { r, _ := new(big.Rat).SetString(s); return r }

func leq(a, b string) bool { return mustRat(a).Cmp(mustRat(b)) <= 0 }

// GetQuote returns a stored quote to the hub, the requesting IPS's country IPS or the FXP.
func GetQuote(c *Ctx, id string) (Quote, error) {
	var q Quote
	ok, err := c.get(c.key("quote", id), &q)
	if err != nil {
		return q, err
	}
	if !ok {
		return q, fmt.Errorf("%w: quote %s", ErrNotFound, id)
	}
	if c.isHub() || c.Caller == q.FXP {
		return q, nil
	}
	if k, ok, _ := c.countryOfIPS(c.Caller); ok && k.Code == q.SourceCountry {
		return q, nil
	}
	return Quote{}, fmt.Errorf("%w: not a party to quote %s", ErrForbidden, id)
}

// FeeFormula returns the destination PSP fee formula (GET /v1/fee-formulas/destination-agent-fee).
func FeeFormula(c *Ctx, country, ccy string) (money.FeeFormula, error) {
	k, err := GetCountry(c, country)
	if err != nil {
		return money.FeeFormula{}, err
	}
	f, ok := k.Fees[ccy]
	if !ok {
		return f, fmt.Errorf("%w: no fee formula for %s %s", ErrNotFound, country, ccy)
	}
	return f, nil
}
