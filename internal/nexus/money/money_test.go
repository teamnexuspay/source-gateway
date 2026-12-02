// SPDX-License-Identifier: Apache-2.0

package money

import (
	"math/big"
	"testing"
)

func rat(s string) *big.Rat { r, _ := new(big.Rat).SetString(s); return r }

// The worked example: EUR 98.50 at 1.37740000 = SGD 135.67; fee S$0.67; S$135 credited.
var sgFee = FeeFormula{Country: "SG", Currency: "SGD", Nominal: "0.67"}

func TestWorkedExample(t *testing.T) {
	a, err := FromSource(rat("98.50"), "EUR", "SGD", "1.37740000", sgFee)
	if err != nil {
		t.Fatal(err)
	}
	if a.DestInterbank != "135.67" || a.DestinationFee != "0.67" || a.Credited != "135.00" {
		t.Fatalf("%+v", a)
	}
	b, err := FromDestination(rat("135"), "EUR", "SGD", "1.37740000", sgFee)
	if err != nil || b.SourceInterbank != "98.50" || b.Credited != "135.00" {
		t.Fatalf("%+v %v", b, err)
	}
}

func TestRoundingAndUnits(t *testing.T) {
	for _, c := range []struct{ amt, rate, ccy, want string }{
		{"0.25", "0.50000000", "EUR", "0.13"},
		{"100", "149.12345678", "JPY", "14912"},
		{"10", "0.38500000", "KWD", "3.850"},
	} {
		got, err := Convert(rat(c.amt), c.rate, c.ccy)
		if err != nil || Format(got, c.ccy) != c.want {
			t.Errorf("%s × %s %s = %v %v", c.amt, c.rate, c.ccy, got, err)
		}
	}
	if _, err := Convert(rat("1"), "1.3774", "SGD"); err == nil {
		t.Error("rate without 8 decimals accepted")
	}
	if _, err := ParseIn("1.001", "EUR"); err == nil {
		t.Error("too many decimals accepted")
	}
	if !Equal("135.67", "135.670") || Equal("1", "1.01") {
		t.Error("Equal")
	}
}

func TestPercentageFeeBothDirections(t *testing.T) {
	f := FeeFormula{Country: "MY", Currency: "MYR", Nominal: "1.00", Percentage: "0.005"}
	if err := f.Check(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1000", "3451.20", "0.01", "17"} {
		a, err := FromDestination(rat(want), "SGD", "MYR", "3.45120000", f)
		if err != nil {
			t.Fatal(err)
		}
		if rat(a.Credited).Cmp(rat(want)) < 0 {
			t.Errorf("credit %s < %s", a.Credited, want)
		}
		// One cent less at the source must not reach the target: the amount is the minimum.
		less := new(big.Rat).Sub(rat(a.SourceInterbank), rat("0.01"))
		if b, _ := FromSource(less, "SGD", "MYR", "3.45120000", f); rat(b.Credited).Cmp(rat(want)) >= 0 {
			t.Errorf("not minimal for %s: %s", want, a.SourceInterbank)
		}
		// The fee is exactly the formula on the settlement amount (what chaincode re-checks).
		if !Equal(a.DestinationFee, Format(f.Fee(rat(a.DestInterbank)), "MYR")) {
			t.Errorf("fee mismatch %+v", a)
		}
	}
	if (FeeFormula{Country: "MY", Currency: "MYR", Percentage: "1.5"}).Check() == nil {
		t.Error("150% fee accepted")
	}
}
