// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

var srcPSP = iso.Agent{BIC: "SRCPDEFFXXX"}

func (w *world) quote98(at time.Duration, amount string) Quote {
	w.t.Helper()
	resp, err := CreateQuotes(w.as(deIPS, at, nil), QuoteRequest{Corridor: corridor, AmountCurrency: "EUR", Amount: amount, SourcePSP: srcPSP})
	w.must(err)
	if len(resp.Quotes) != 1 {
		w.t.Fatalf("%+v", resp)
	}
	return resp.Quotes[0]
}

func TestRatesByIAAccountAndID(t *testing.T) {
	w := setup(t)
	r, err := PublishRate(w.as(fxpMSP, time.Second, nil), RateInput{Rate: "1.37750000",
		SourceIA:      &IAAccount{AddressTypeCode: "ACCT", Fields: map[string]string{"accountNumber": "FXPEUR0001", "finInstId": "SRCSDEFFXXX"}},
		DestinationIA: &IAAccount{AddressTypeCode: "ACCT", Fields: map[string]string{"accountNumber": "FXPSGD0001"}}})
	w.must(err)
	if r.Corridor != corridor {
		t.Fatalf("%+v", r.Corridor)
	}
	if _, err := PublishRate(w.as(fxpMSP, 0, nil), RateInput{Rate: "1.37750000",
		SourceIA:      &IAAccount{AddressTypeCode: "ACCT", Fields: map[string]string{"accountNumber": "NOTMINE"}},
		DestinationIA: &IAAccount{AddressTypeCode: "ACCT", Fields: map[string]string{"accountNumber": "FXPSGD0001"}}}); !errors.Is(err, ErrInvalid) {
		t.Fatal("unknown IA account accepted")
	}
	live, err := ListRates(w.as(fxpMSP, 2*time.Second, nil), false)
	w.must(err)
	all, _ := ListRates(w.as(fxpMSP, 2*time.Second, nil), true)
	if len(live) != 1 || live[0].ID != r.ID || len(all) != 2 || all[1].ExpiredAt.IsZero() {
		t.Fatalf("live %+v all %+v", live, all)
	}
	if _, err := WithdrawRateByID(w.as(fxpMSP, 3*time.Second, nil), all[1].ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("withdrew an expired rate")
	}
	if _, err := WithdrawRateByID(w.as("OtherMSP", 3*time.Second, nil), r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("another org withdrew the rate")
	}
	wd, err := WithdrawRateByID(w.as(fxpMSP, 3*time.Second, nil), r.ID)
	w.must(err)
	if !wd.Withdrawn {
		t.Fatal("not withdrawn")
	}
}

func TestTiersAndPSPImprovement(t *testing.T) {
	w := setup(t)
	// Spec 11.10: tier 5 bps for amounts ≥ threshold plus PSP improvement 3 bps = 8 bps.
	t1, err := PutTier(w.as(fxpMSP, 0, nil), TierInput{SourceCurrency: "EUR", Threshold: "50", ImprovementBps: 5})
	w.must(err)
	_, err = PutTier(w.as(fxpMSP, 0, nil), TierInput{SourceCurrency: "EUR", Threshold: "1000", ImprovementBps: 9})
	w.must(err)
	_, err = SetPSPImprovement(w.as(fxpMSP, 0, nil), RelationshipInput{PSP: srcPSP, ImprovementBps: 3})
	w.must(err)
	q := w.quote98(time.Second, "98.50")
	if q.BaseRate != "1.37740000" || q.TierBps != 5 || q.PSPBps != 3 || q.Amounts.Rate != "1.37850192" {
		t.Fatalf("%+v %s", q, q.Amounts.Rate) // 1.3774 × 1.0008 = 1.37850192
	}
	// Below the lowest threshold only the PSP improvement applies.
	if q := w.quote98(time.Second, "10"); q.TierBps != 0 || q.Amounts.Rate != "1.37781322" {
		t.Fatalf("%+v", q.Amounts)
	}
	// Replacing a tier with the same threshold expires the old one; withdrawing removes it.
	t2, err := PutTier(w.as(fxpMSP, 2*time.Second, nil), TierInput{SourceCurrency: "EUR", Threshold: "50.00", ImprovementBps: 2})
	w.must(err)
	old, _ := GetTier(w.as(fxpMSP, 0, nil), t1.ID)
	if old.ExpiredAt.IsZero() {
		t.Fatal("old tier still live")
	}
	if tiers, _ := ListTiers(w.as(fxpMSP, 0, nil), false); len(tiers) != 2 {
		t.Fatalf("%+v", tiers)
	}
	w.must(func() error { _, err := WithdrawTier(w.as(fxpMSP, 3*time.Second, nil), t2.ID); return err }())
	if q := w.quote98(4*time.Second, "98.50"); q.TierBps != 0 {
		t.Fatalf("withdrawn tier applied: %+v", q)
	}
	if _, err := PutTier(w.as(deIPS, 0, nil), TierInput{SourceCurrency: "EUR", Threshold: "1", ImprovementBps: 1}); !errors.Is(err, ErrForbidden) {
		t.Fatal("non-FXP tier")
	}
	// A quoted, improved rate is what the payment must carry.
	q = w.quote98(5*time.Second, "98.50")
	w.quote = q
	r, _ := w.submit(6*time.Second, w.pacs008())
	if r.Status != string(Rejected) || r.Reason != "AM09" {
		t.Fatalf("base rate accepted for an improved quote: %+v", r)
	}
}

func TestRelationshipsGateQuotes(t *testing.T) {
	w := setup(t)
	if _, err := PutRelationship(w.as(fxpMSP, 0, nil), RelationshipInput{FXP: fxpMSP, PSPCountry: "DE", PSP: srcPSP}); !errors.Is(err, ErrForbidden) {
		t.Fatal("FXP created a relationship")
	}
	rels, err := ListRelationships(w.as(fxpMSP, 0, nil), "")
	w.must(err)
	if len(rels) != 1 || rels[0].PSPID != "SRCPDEFFXXX" || rels[0].FXPID != "FXPRGB2LXXX" {
		t.Fatalf("%+v", rels)
	}
	w.must(EndRelationship(w.as(hubMSP, 0, nil), RelationshipInput{FXP: fxpMSP, PSP: srcPSP}))
	resp, err := CreateQuotes(w.as(deIPS, time.Second, nil), QuoteRequest{Corridor: corridor, AmountCurrency: "EUR", Amount: "98.50", SourcePSP: srcPSP})
	w.must(err)
	if len(resp.Quotes) != 0 {
		t.Fatal("quoted without a relationship")
	}
	// The quote issued before the relationship ended is still honoured.
	if r, _ := w.submit(2*time.Second, w.pacs008()); r.Status != string(Forwarded) {
		t.Fatalf("%+v", r)
	}
}

// ownFX turns the sample into a payment where the Source PSP is its own FXP.
func (w *world) ownFX(edits ...string) []byte {
	s := samplePacs(w.t, "pacs.008.001.13_inbound.xml")
	s = edit(w.t, s, "<QtId>a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d</QtId>", "",
		"<IntrmyAgt1>\n        <FinInstnId>\n          <BICFI>SRCSDEFFXXX</BICFI>", "<IntrmyAgt1>\n        <FinInstnId>\n          <BICFI>SRCPDEFFXXX</BICFI>",
		"<BICFI>FXPRGB2LXXX</BICFI>", "<BICFI>SRCPDEFFXXX</BICFI>", "<Id>FXPEUR0001</Id>", "<Id>PSPNEXUS001</Id>",
		"<Id>FXPSGD0001</Id>", "<Id>PSPSGD0001</Id>")
	return []byte(edit(w.t, s, edits...))
}

func TestPSPOwnFX(t *testing.T) {
	w := setup(t)
	if strings.Contains(string(w.ownFX()), "<QtId>") {
		t.Fatal("QtId kept")
	}
	// Without a registered account the payment is refused: RC11.
	r, _ := w.submit(time.Second, w.ownFX())
	if r.Reason != "RC11" {
		t.Fatalf("%+v", r)
	}
	w.must(PutOwnFXAccount(w.as(deIPS, 0, nil), OwnFXAccount{PSPCountry: "DE", PSP: srcPSP, DestinationCountry: "SG", Currency: "SGD",
		SAP: iso.Agent{BIC: "DSTSSGSGXXX"}, SAPMSP: "DestinationSAPMSP", Account: iso.Account{Other: "PSPSGD0001"}}))
	if err := PutOwnFXAccount(w.as(sgIPS, 0, nil), OwnFXAccount{PSPCountry: "DE", PSP: srcPSP, DestinationCountry: "SG", Currency: "SGD"}); !errors.Is(err, ErrForbidden) {
		t.Fatal("foreign IPS registered an own-FX account")
	}
	// The amounts the PSP would compute with GET /fees-and-amounts.
	a, err := FeesAndAmounts(w.as(deIPS, 0, nil), FeesAndAmountsRequest{Corridor: corridor, AmountCurrency: "EUR", Amount: "98.50",
		Rate: "1.3774", SourcePSP: srcPSP})
	w.must(err)
	if a.DestInterbank != "135.67" || a.DestinationFee != "0.67" || a.Credited != "135.00" || a.Rate != "1.37740000" {
		t.Fatalf("%+v", a)
	}
	r, _ = w.submit(2*time.Second, w.ownFX("20261128NXPS08100000001SIPSDEFFXXXX", "20261128NXPS08100000002SIPSDEFFXXXX",
		"3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", "4f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c"))
	if r.Status != string(Forwarded) {
		t.Fatalf("%+v", r)
	}
	out := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out))
	if out.Amount != "135.67" || out.IntrmyAgt2.BIC != "DSTSSGSGXXX" || out.IntrmyAgt2Acct.Other != "PSPSGD0001" || out.QuoteID != "" || out.FXAgent.BIC != "SRCPDEFFXXX" {
		t.Fatalf("%+v", out)
	}
	// Accepted: no FXP notification (the PSP was its own FXP).
	st := w.status(5*time.Second, out.MsgID, "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", "4f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c")
	if st.Status != string(Accepted) || len(st.Event.Notifications) != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestDirectoryData(t *testing.T) {
	w := setup(t)
	types := []AddressType{{ID: "SGMBNO", Code: "MBNO", Countries: []string{"SG"}, DisplayOrder: 1, Inputs: []AddressInput{
		{ID: "1", Label: &InputLabel{Code: "MBNO", Title: map[string]string{"en": "Mobile phone number, including the country code"}},
			Attributes: InputAttributes{Name: "accountOrProxyId", Type: "tel", Pattern: `^\+(?:[0-9] ?){6,14}[0-9]$`, Required: true},
			XPath:      map[string]string{"acmt023": "/Document/IdVrfctnReq/Vrfctn/PtyAndAcctId/Acct/Prxy/Id"}},
		{ID: "2", Attributes: InputAttributes{Name: "addressTypeCode", Type: "hidden", Value: "MBNO", Required: true}},
	}}}
	if err := PutAddressTypes(w.as(deIPS, 0, nil), AddressTypesInput{Country: "SG", Types: types}); !errors.Is(err, ErrForbidden) {
		t.Fatal("foreign IPS set address types")
	}
	w.must(PutAddressTypes(w.as(sgIPS, 0, nil), AddressTypesInput{Country: "SG", Types: types}))
	got, err := AddressTypes(w.as(deIPS, 0, nil), "SG")
	w.must(err)
	if len(got) != 1 || got[0].Inputs[1].Label != nil {
		t.Fatalf("%+v", got)
	}
	// Address types now decide which proxy types a lookup may use.
	if r := w.lookup(time.Second, "<Cd>MBNO</Cd>", "<Cd>EMAL</Cd>"); negativeReason(t, w, r) != "FF01" {
		t.Fatal("EMAL accepted")
	}
	w.must(PutSAP(w.as(hubMSP, 0, nil), SAP{MSP: "DestinationSAPMSP", Country: "SG", Agent: iso.Agent{BIC: "DSTSSGSGXXX"}, Name: "Destination SAP"}))
	w.must(PutSAP(w.as(hubMSP, 0, nil), SAP{MSP: "SourceSAPMSP", Country: "DE", Agent: iso.Agent{BIC: "SRCPDEFFXXX"}, Name: "Source PSP AG"}))
	in, err := Institutions(w.as(deIPS, 0, nil))
	w.must(err)
	byBIC := map[string]Institution{}
	for _, x := range in {
		byBIC[x.FinInstID.BICFI[0]] = x
	}
	if got := byBIC["SRCPDEFFXXX"]; strings.Join(got.Roles, ",") != "psp,sap" || got.Country != "DE" {
		t.Fatalf("%+v", got)
	}
	if got := byBIC["FXPRGB2LXXX"]; strings.Join(got.Roles, ",") != "fxp" {
		t.Fatalf("%+v", got)
	}
	if in[0].Country > in[len(in)-1].Country {
		t.Fatal("not ordered by country")
	}
}
