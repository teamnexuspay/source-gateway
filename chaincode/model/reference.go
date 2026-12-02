// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"regexp"
	"sort"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/money"
)

var (
	countryCode = regexp.MustCompile(`^[A-Z]{2}$`)
	bic11       = regexp.MustCompile(`^[A-Z0-9]{4}[A-Z]{2}[A-Z0-9]{2}[A-Z0-9]{3}$`)
	mspID       = regexp.MustCompile(`^[A-Za-z0-9.\-]{1,64}$`)
	clrSys      = regexp.MustCompile(`^[A-Z0-9]{1,5}$`)
)

// Country is the reference data for one Nexus country and its IPS (ledger configuration, set
// by the hub; spec: "Country limits, currencies and mandatory fields are ledger configuration").
type Country struct {
	Code           string                      `json:"countryCode"`
	Name           string                      `json:"name"`
	Currencies     []string                    `json:"currencies"`
	IPSMSP         string                      `json:"ipsMsp"`         // Fabric organisation of the IPS operator
	IPSAgent       iso.Agent                   `json:"ipsAgent"`       // the IPS operator's ID (camt.056 assignee)
	ClearingSystem string                      `json:"clearingSystem"` // GrpHdr/SttlmInf/ClrSys/Cd, e.g. TIP, FST
	GatewayID      string                      `json:"gatewayId"`      // 11 characters: sender of the gateway's messages
	MaxAmount      map[string]string           `json:"maxAmount,omitempty"`
	MinAmount      map[string]string           `json:"minAmount,omitempty"`
	HighPriority   bool                        `json:"highPriority"`                           // the IPS supports HIGH priority payments
	HighTimeoutSec int                         `json:"highPriorityTimeoutSeconds,omitempty"`   // NHPMET, default 60
	NormTimeoutSec int                         `json:"normalPriorityTimeoutSeconds,omitempty"` // NNPMET, default 60
	Fees           map[string]money.FeeFormula `json:"destinationFees"`                        // by currency
	// Proxy resolution (phase 2): the directory acmt.023 proxy lookups are assigned to (default:
	// the IPS operator) and the proxy types the country accepts (empty: any).
	ProxyDirectory iso.Agent `json:"proxyDirectoryAgent,omitempty"`
	ProxyTypes     []string  `json:"proxyTypes,omitempty"`
	// RequiredElements are the pacs.008 paths the destination requires (Countries API).
	RequiredElements []string          `json:"requiredMessageElements,omitempty"`
	CurrencyNames    map[string]string `json:"currencyNames,omitempty"`
}

// Directory is the agent proxy lookups for this country are assigned to.
func (k Country) Directory() iso.Agent {
	if !k.ProxyDirectory.Empty() {
		return k.ProxyDirectory
	}
	return k.IPSAgent
}

func (k Country) acceptsProxy(code string) bool {
	if len(k.ProxyTypes) == 0 {
		return true
	}
	for _, t := range k.ProxyTypes {
		if t == code {
			return true
		}
	}
	return false
}

func (k Country) has(ccy string) bool {
	for _, c := range k.Currencies {
		if c == ccy {
			return true
		}
	}
	return false
}

// Timeout is the end-to-end window for a payment of this priority into this country.
func (k Country) Timeout(high bool) time.Duration {
	s := k.NormTimeoutSec
	if high {
		s = k.HighTimeoutSec
	}
	if s <= 0 {
		s = 60
	}
	return time.Duration(s) * time.Second
}

func (k Country) check() error {
	switch {
	case !countryCode.MatchString(k.Code):
		return fmt.Errorf("%w: countryCode", ErrInvalid)
	case len(k.Currencies) == 0:
		return fmt.Errorf("%w: currencies", ErrInvalid)
	case !mspID.MatchString(k.IPSMSP):
		return fmt.Errorf("%w: ipsMsp", ErrInvalid)
	case k.IPSAgent.Empty():
		return fmt.Errorf("%w: ipsAgent", ErrInvalid)
	case !clrSys.MatchString(k.ClearingSystem):
		return fmt.Errorf("%w: clearingSystem", ErrInvalid)
	case !bic11.MatchString(k.GatewayID):
		return fmt.Errorf("%w: gatewayId must be BIC-11 shaped (it is the gateway's agent ID and Message ID sender)", ErrInvalid)
	}
	for _, c := range k.Currencies {
		if !money.ValidCurrency(c) {
			return fmt.Errorf("%w: currency %q", ErrInvalid, c)
		}
		f, ok := k.Fees[c]
		if !ok {
			return fmt.Errorf("%w: destination fee formula for %s missing", ErrInvalid, c)
		}
		if f.Country != k.Code || f.Currency != c {
			return fmt.Errorf("%w: fee formula for %s must name country %s", ErrInvalid, c, k.Code)
		}
		if err := f.Check(); err != nil {
			return err
		}
	}
	for c, v := range k.MaxAmount {
		if _, err := money.ParseIn(v, c); err != nil || !k.has(c) {
			return fmt.Errorf("%w: maxAmount %s", ErrInvalid, c)
		}
	}
	for c, v := range k.MinAmount {
		if _, err := money.ParseIn(v, c); err != nil || !k.has(c) {
			return fmt.Errorf("%w: minAmount %s", ErrInvalid, c)
		}
	}
	return nil
}

// PutCountry adds or replaces a country (hub only).
func PutCountry(c *Ctx, k Country) error {
	if err := c.requireHub(); err != nil {
		return err
	}
	if err := k.check(); err != nil {
		return err
	}
	// One IPS organisation serves one country.
	all, err := ListCountries(c)
	if err != nil {
		return err
	}
	for _, o := range all {
		if o.Code != k.Code && o.IPSMSP == k.IPSMSP {
			return fmt.Errorf("%w: %s already serves %s", ErrConflict, k.IPSMSP, o.Code)
		}
	}
	return c.put(c.key("country", k.Code), k)
}

// GetCountry returns one country.
func GetCountry(c *Ctx, code string) (Country, error) {
	var k Country
	ok, err := c.get(c.key("country", code), &k)
	if err != nil {
		return k, err
	}
	if !ok {
		return k, fmt.Errorf("%w: country %s", ErrNotFound, code)
	}
	return k, nil
}

// ListCountries returns all countries, ordered by code.
func ListCountries(c *Ctx) ([]Country, error) {
	kvs, err := c.S.ByPartialKey("country", nil, 0)
	if err != nil {
		return nil, err
	}
	out := make([]Country, 0, len(kvs))
	for _, kv := range kvs {
		var k Country
		if err := jsonUnmarshal(kv.Value, &k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, nil
}

func (c *Ctx) countryOfIPS(msp string) (Country, bool, error) {
	all, err := ListCountries(c)
	if err != nil {
		return Country{}, false, err
	}
	for _, k := range all {
		if k.IPSMSP == msp {
			return k, true, nil
		}
	}
	return Country{}, false, nil
}

// FXP is a registered FX provider.
type FXP struct {
	MSP     string    `json:"msp"`
	Agent   iso.Agent `json:"agent"` // AgrdRate/FXAgt
	Name    string    `json:"name"`
	Country string    `json:"countryCode,omitempty"` // where it is established (institutions directory)
}

// PutFXP registers an FX provider (hub only: onboarding is the operator's job).
func PutFXP(c *Ctx, f FXP) error {
	if err := c.requireHub(); err != nil {
		return err
	}
	if !mspID.MatchString(f.MSP) || f.Agent.Empty() {
		return fmt.Errorf("%w: fxp needs msp and agent", ErrInvalid)
	}
	return c.put(c.key("fxp", f.MSP), f)
}

func (c *Ctx) fxp(msp string) (FXP, bool, error) {
	var f FXP
	ok, err := c.get(c.key("fxp", msp), &f)
	return f, ok, err
}

// FXPAccount is an FXP's account at a SAP in one country and currency (the intermediary agent
// a pacs.008 must name). The operator verifies and records it (spec 11.5).
type FXPAccount struct {
	FXP      string      `json:"fxp"`
	Country  string      `json:"countryCode"`
	Currency string      `json:"currency"`
	SAP      iso.Agent   `json:"sap"`
	SAPMSP   string      `json:"sapMsp"`
	Account  iso.Account `json:"account"`
}

// PutFXPAccount records an FXP account at a SAP (hub only).
func PutFXPAccount(c *Ctx, a FXPAccount) error {
	if err := c.requireHub(); err != nil {
		return err
	}
	if _, ok, err := c.fxp(a.FXP); err != nil || !ok {
		return fmt.Errorf("%w: FXP %s not registered", ErrNotFound, a.FXP)
	}
	k, err := GetCountry(c, a.Country)
	if err != nil {
		return err
	}
	if !k.has(a.Currency) || a.SAP.Empty() || a.Account.Empty() || !mspID.MatchString(a.SAPMSP) {
		return fmt.Errorf("%w: account needs a currency of %s, a SAP, its MSP and an account", ErrInvalid, a.Country)
	}
	return c.put(c.key("fxpacct", a.FXP, a.Country, a.Currency), a)
}

func (c *Ctx) fxpAccount(fxp, country, ccy string) (FXPAccount, bool, error) {
	var a FXPAccount
	ok, err := c.get(c.key("fxpacct", fxp, country, ccy), &a)
	return a, ok, err
}

// PSP is a payment service provider onboarded by its IPS (spec: the IPSO is the certificate
// authority for its PSPs, and onboarding is what makes a PSP reachable).
type PSP struct {
	Country string    `json:"countryCode"`
	Agent   iso.Agent `json:"agent"`
	Name    string    `json:"name"`
	Active  bool      `json:"active"`
	// AccountResolution: the PSP answers acmt.023 account verification (recorded at onboarding).
	AccountResolution bool `json:"accountResolution,omitempty"`
}

// PutPSP adds or updates a PSP; the hub or the country's own IPS may do it.
func PutPSP(c *Ctx, p PSP) error {
	k, err := GetCountry(c, p.Country)
	if err != nil {
		return err
	}
	if c.Caller != k.IPSMSP && !c.isHub() {
		return fmt.Errorf("%w: only %s or the hub may onboard PSPs in %s", ErrForbidden, k.IPSMSP, k.Code)
	}
	if p.Agent.Key() == "" {
		return fmt.Errorf("%w: psp agent", ErrInvalid)
	}
	return c.put(c.key("psp", p.Country, p.Agent.Key()), p)
}

// psp returns a PSP record if it exists.
func (c *Ctx) psp(country string, a iso.Agent) (PSP, bool, error) {
	var p PSP
	if a.Key() == "" {
		return p, false, nil
	}
	ok, err := c.get(c.key("psp", country, a.Key()), &p)
	return p, ok, err
}

func (c *Ctx) activePSP(country string, a iso.Agent) (bool, error) {
	var p PSP
	ok, err := c.get(c.key("psp", country, a.Key()), &p)
	return ok && p.Active, err
}
