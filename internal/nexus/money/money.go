// SPDX-License-Identifier: Apache-2.0

// Package money holds the Nexus amount rules: decimal amounts as exact rationals, ISO 4217
// minor units, exchange rates with exactly 8 decimals, ROUND_HALF_UP conversion and the
// destination PSP fee formula. Used by the gateways and the chaincode, so both compute the
// same figures to the cent.
package money

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
)

var (
	rateFormat     = regexp.MustCompile(`^\d+\.\d{8}$`)
	amountFormat   = regexp.MustCompile(`^\d{1,18}(\.\d{1,5})?$`)
	currencyFormat = regexp.MustCompile(`^[A-Z]{3}$`)
	pctFormat      = regexp.MustCompile(`^(0(\.\d{1,10})?|1(\.0{1,10})?)$`)
)

// ErrInvalid reports a malformed amount, rate, currency or formula.
var ErrInvalid = errors.New("invalid amount")

var minorUnits = map[string]int{
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0,
	"PYG": 0, "RWF": 0, "UGX": 0, "UYI": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,
}

// Decimals is the number of minor-unit digits of a currency (2 unless listed in ISO 4217 otherwise).
func Decimals(ccy string) int {
	if d, ok := minorUnits[ccy]; ok {
		return d
	}
	return 2
}

// ValidCurrency reports whether ccy looks like an ISO 4217 code.
func ValidCurrency(ccy string) bool { return currencyFormat.MatchString(ccy) }

// ValidRate reports whether s is a positive rate with exactly 8 decimals (PreAgrdXchgRate).
func ValidRate(s string) bool {
	if !rateFormat.MatchString(s) {
		return false
	}
	r, _ := new(big.Rat).SetString(s)
	return r.Sign() > 0
}

// Parse reads a non-negative decimal amount.
func Parse(s string) (*big.Rat, error) {
	s = strings.TrimSpace(s)
	if !amountFormat.MatchString(s) {
		return nil, fmt.Errorf("%w: %q", ErrInvalid, s)
	}
	r, _ := new(big.Rat).SetString(s)
	return r, nil
}

// ParseIn reads an amount and checks it has no more decimals than ccy allows.
func ParseIn(s, ccy string) (*big.Rat, error) {
	r, err := Parse(s)
	if err != nil {
		return nil, err
	}
	if _, frac, ok := strings.Cut(strings.TrimSpace(s), "."); ok && len(strings.TrimRight(frac, "0")) > Decimals(ccy) {
		return nil, fmt.Errorf("%w: %s has more decimals than %s allows", ErrInvalid, s, ccy)
	}
	return r, nil
}

func pow10(d int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(d)), nil) }

// RoundHalfUp rounds a non-negative value to d decimals.
func RoundHalfUp(x *big.Rat, d int) *big.Rat {
	s := new(big.Rat).Mul(x, new(big.Rat).SetInt(pow10(d)))
	s.Add(s, big.NewRat(1, 2))
	q := new(big.Int).Quo(s.Num(), s.Denom())
	return new(big.Rat).SetFrac(q, pow10(d))
}

// RoundUp rounds a non-negative value up to d decimals.
func RoundUp(x *big.Rat, d int) *big.Rat {
	s := new(big.Rat).Mul(x, new(big.Rat).SetInt(pow10(d)))
	q, m := new(big.Int).QuoRem(s.Num(), s.Denom(), new(big.Int))
	if m.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return new(big.Rat).SetFrac(q, pow10(d))
}

// RoundDown rounds a non-negative value down to d decimals.
func RoundDown(x *big.Rat, d int) *big.Rat {
	s := new(big.Rat).Mul(x, new(big.Rat).SetInt(pow10(d)))
	return new(big.Rat).SetFrac(new(big.Int).Quo(s.Num(), s.Denom()), pow10(d))
}

// Format writes an amount with the currency's number of decimals.
func Format(x *big.Rat, ccy string) string { return x.FloatString(Decimals(ccy)) }

// Equal compares two decimal strings numerically ("135.67" equals "135.670").
func Equal(a, b string) bool {
	x, ok1 := new(big.Rat).SetString(strings.TrimSpace(a))
	y, ok2 := new(big.Rat).SetString(strings.TrimSpace(b))
	return ok1 && ok2 && x.Cmp(y) == 0
}

// Convert is amount × rate rounded half-up to the destination currency, e.g. EUR 98.50 ×
// 1.37740000 = SGD 135.67.
func Convert(amount *big.Rat, rate string, dstCcy string) (*big.Rat, error) {
	if !ValidRate(rate) {
		return nil, fmt.Errorf("%w: rate %q must have exactly 8 decimals", ErrInvalid, rate)
	}
	r, _ := new(big.Rat).SetString(rate)
	return RoundHalfUp(new(big.Rat).Mul(amount, r), Decimals(dstCcy)), nil
}

// FeeFormula is the destination PSP (creditor agent) fee for a country and currency: a fixed
// part plus a percentage of the creditor-side interbank settlement amount.
type FeeFormula struct {
	Country    string `json:"countryCode"`
	Currency   string `json:"currency"`
	Nominal    string `json:"nominalFee,omitempty"`    // fixed amount in Currency, e.g. "0.67"
	Percentage string `json:"percentageFee,omitempty"` // 0–1, e.g. "0.005" for 0.5 %
}

// Check validates the formula.
func (f FeeFormula) Check() error {
	if !ValidCurrency(f.Currency) || len(f.Country) != 2 {
		return fmt.Errorf("%w: fee formula needs a country and a currency", ErrInvalid)
	}
	if f.Nominal != "" {
		if _, err := ParseIn(f.Nominal, f.Currency); err != nil {
			return err
		}
	}
	if f.Percentage != "" && !pctFormat.MatchString(f.Percentage) {
		return fmt.Errorf("%w: percentageFee %q must be between 0 and 1", ErrInvalid, f.Percentage)
	}
	return nil
}

func (f FeeFormula) parts() (*big.Rat, *big.Rat) {
	n, p := new(big.Rat), new(big.Rat)
	if f.Nominal != "" {
		n.SetString(f.Nominal)
	}
	if f.Percentage != "" {
		p.SetString(f.Percentage)
	}
	return n, p
}

// Fee is the fee on a creditor-side settlement amount, rounded half-up; never more than the amount.
func (f FeeFormula) Fee(settlement *big.Rat) *big.Rat {
	n, p := f.parts()
	fee := RoundHalfUp(new(big.Rat).Add(n, new(big.Rat).Mul(p, settlement)), Decimals(f.Currency))
	if fee.Cmp(settlement) > 0 {
		return new(big.Rat).Set(settlement)
	}
	return fee
}

// Amounts are the figures of one payment, as GET /quotes returns them and pacs.008 must carry.
type Amounts struct {
	SourceCurrency      string `json:"sourceCurrency"`
	SourceInterbank     string `json:"sourceInterbankAmount"` // debtor side, after the Source PSP fee
	DestinationCurrency string `json:"destinationCurrency"`
	DestInterbank       string `json:"destinationInterbankAmount"` // creditor side
	DestinationFee      string `json:"chargesAmount"`              // Destination PSP fee
	Credited            string `json:"creditorAccountAmount"`      // what the Recipient receives
	Rate                string `json:"exchangeRate"`
}

// FromSource works out the amounts when the Sender fixed the source interbank amount.
func FromSource(src *big.Rat, srcCcy, dstCcy, rate string, fee FeeFormula) (Amounts, error) {
	dst, err := Convert(src, rate, dstCcy)
	if err != nil {
		return Amounts{}, err
	}
	charges := fee.Fee(dst)
	return Amounts{SourceCurrency: srcCcy, SourceInterbank: Format(src, srcCcy), DestinationCurrency: dstCcy,
		DestInterbank: Format(dst, dstCcy), DestinationFee: Format(charges, dstCcy),
		Credited: Format(new(big.Rat).Sub(dst, charges), dstCcy), Rate: rate}, nil
}

// FromDestination works out the amounts when the Sender fixed what the Recipient must receive:
// the smallest source amount whose conversion, after the fee, credits at least that much.
func FromDestination(credit *big.Rat, srcCcy, dstCcy, rate string, fee FeeFormula) (Amounts, error) {
	if !ValidRate(rate) {
		return Amounts{}, fmt.Errorf("%w: rate %q", ErrInvalid, rate)
	}
	r, _ := new(big.Rat).SetString(rate)
	n, p := fee.parts()
	one := big.NewRat(1, 1)
	if p.Cmp(one) >= 0 {
		return Amounts{}, fmt.Errorf("%w: percentage fee of 100%%", ErrInvalid)
	}
	// settlement ≈ (credit + nominal) / (1 − pct); source ≈ settlement / rate, rounded up.
	settle := new(big.Rat).Quo(new(big.Rat).Add(credit, n), new(big.Rat).Sub(one, p))
	src := RoundUp(new(big.Rat).Quo(settle, r), Decimals(srcCcy))
	step := new(big.Rat).SetFrac(big.NewInt(1), pow10(Decimals(srcCcy)))
	// Step back while still enough, then forward until enough: absorbs rounding at both ends.
	for i := 0; i < 1000; i++ {
		prev := new(big.Rat).Sub(src, step)
		if prev.Sign() <= 0 {
			break
		}
		a, _ := FromSource(prev, srcCcy, dstCcy, rate, fee)
		got, _ := new(big.Rat).SetString(a.Credited)
		if got.Cmp(credit) < 0 {
			break
		}
		src = prev
	}
	for i := 0; i < 1000; i++ {
		a, err := FromSource(src, srcCcy, dstCcy, rate, fee)
		if err != nil {
			return Amounts{}, err
		}
		got, _ := new(big.Rat).SetString(a.Credited)
		if got.Cmp(credit) >= 0 {
			return a, nil
		}
		src.Add(src, step)
	}
	return Amounts{}, fmt.Errorf("%w: cannot reach %s", ErrInvalid, Format(credit, dstCcy))
}
