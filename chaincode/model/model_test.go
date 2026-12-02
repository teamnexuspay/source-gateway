// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/money"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

const (
	hubMSP = "NexusPayMSP"
	deIPS  = "SourceIPSMSP"
	sgIPS  = "DestinationIPSMSP"
	fxpMSP = "FXPMSP"
	uetr1  = "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c"
)

// t0 is the sample messages' time: AccptncDtTm 2026-11-28T09:30:00.123Z.
var t0 = time.Date(2026, 11, 28, 9, 30, 1, 0, time.UTC)

type world struct {
	t     *testing.T
	s     *memStore
	n     int
	quote Quote
}

func (w *world) as(msp string, at time.Duration, transient map[string][]byte) *Ctx {
	w.n++
	return &Ctx{S: w.s, Now: t0.Add(at), TxID: "tx" + strings.Repeat("0", 3) + string(rune('a'+w.n%26)) + time.Duration(w.n).String(), Caller: msp, Transient: transient}
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// setup builds the worked example's network: Germany (TIPS, EUR) → Singapore (FAST, SGD).
func setup(t *testing.T) *world {
	w := &world{t: t, s: newMem()}
	_, err := Configure(w.as(hubMSP, 0, nil))
	w.must(err)
	w.must(PutCountry(w.as(hubMSP, 0, nil), Country{Code: "DE", Currencies: []string{"EUR"}, IPSMSP: deIPS,
		IPSAgent: iso.Agent{BIC: "SIPSDEFFXXX"}, ClearingSystem: "TIP", GatewayID: "NXGWDEFFXXX",
		MaxAmount: map[string]string{"EUR": "100000"}, HighPriority: true,
		Fees: map[string]money.FeeFormula{"EUR": {Country: "DE", Currency: "EUR", Nominal: "0.50"}}}))
	w.must(PutCountry(w.as(hubMSP, 0, nil), Country{Code: "SG", Currencies: []string{"SGD"}, IPSMSP: sgIPS,
		IPSAgent: iso.Agent{BIC: "DIPSSGSGXXX"}, ClearingSystem: "FST", GatewayID: "NXGWSGSGXXX", HighPriority: true,
		MaxAmount: map[string]string{"SGD": "200000"},
		Fees:      map[string]money.FeeFormula{"SGD": {Country: "SG", Currency: "SGD", Nominal: "0.67"}}}))
	w.must(PutFXP(w.as(hubMSP, 0, nil), FXP{MSP: fxpMSP, Agent: iso.Agent{BIC: "FXPRGB2LXXX"}, Name: "Demo FX"}))
	w.must(PutFXPAccount(w.as(hubMSP, 0, nil), FXPAccount{FXP: fxpMSP, Country: "DE", Currency: "EUR",
		SAP: iso.Agent{BIC: "SRCSDEFFXXX"}, SAPMSP: "SourceSAPMSP", Account: iso.Account{Other: "FXPEUR0001"}}))
	w.must(PutFXPAccount(w.as(hubMSP, 0, nil), FXPAccount{FXP: fxpMSP, Country: "SG", Currency: "SGD",
		SAP: iso.Agent{BIC: "DSTSSGSGXXX"}, SAPMSP: "DestinationSAPMSP", Account: iso.Account{Other: "FXPSGD0001"}}))
	w.must(PutPSP(w.as(deIPS, 0, nil), PSP{Country: "DE", Agent: iso.Agent{BIC: "SRCPDEFFXXX"}, Active: true}))
	w.must(PutPSP(w.as(sgIPS, 0, nil), PSP{Country: "SG", Agent: iso.Agent{BIC: "DSTPSGSGXXX"}, Active: true}))
	_, err = PutRelationship(w.as(hubMSP, 0, nil), RelationshipInput{FXP: fxpMSP, PSPCountry: "DE", PSP: iso.Agent{BIC: "SRCPDEFFXXX"}})
	w.must(err)
	_, err = PublishRate(w.as(fxpMSP, 0, nil), RateInput{Corridor: corridor, Rate: "1.37740000"})
	w.must(err)
	resp, err := CreateQuotes(w.as(deIPS, 0, nil), QuoteRequest{Corridor: corridor, AmountCurrency: "EUR", Amount: "98.50",
		SourcePSP: iso.Agent{BIC: "SRCPDEFFXXX"}})
	w.must(err)
	if len(resp.Quotes) != 1 {
		t.Fatalf("quotes: %+v", resp)
	}
	w.quote = resp.Quotes[0]
	return w
}

var corridor = Corridor{SourceCountry: "DE", SourceCurrency: "EUR", DestinationCountry: "SG", DestinationCurrency: "SGD"}

func samplePacs(t *testing.T, name string) string {
	b, err := os.ReadFile(filepath.Join("..", "..", "contracts", "samples", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// pacs008 is the sample source pacs.008 using the world's quote, with optional edits.
func (w *world) pacs008(edits ...string) []byte {
	s := samplePacs(w.t, "pacs.008.001.13_inbound.xml")
	for i := 0; i+1 < len(edits); i += 2 {
		if !strings.Contains(s, edits[i]) {
			w.t.Fatalf("edit target %q not in sample", edits[i])
		}
		s = strings.Replace(s, edits[i], edits[i+1], 1)
	}
	return []byte(strings.Replace(s, "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", w.quote.QuoteID, 1))
}

func (w *world) submit(at time.Duration, xml []byte) (Result, *Ctx) {
	w.t.Helper()
	c := w.as(deIPS, at, map[string][]byte{"pacs008": xml})
	r, err := SubmitPayment(c)
	w.must(err)
	return r, c
}

func (w *world) status(at time.Duration, destMsgID string, edits ...string) Result {
	w.t.Helper()
	s := strings.Replace(samplePacs(w.t, "pacs.002.001.15_inbound.xml"), "20261128NXPS08100000001NXGWSGSGXXXX", destMsgID, 1)
	for i := 0; i+1 < len(edits); i += 2 {
		s = strings.Replace(s, edits[i], edits[i+1], 1)
	}
	r, err := RecordStatus(w.as(sgIPS, at, map[string][]byte{"pacs002": []byte(s)}))
	w.must(err)
	return r
}

func (w *world) outbound(msp string, d Delivery, m xsd.Message) *xsd.Node {
	w.t.Helper()
	b, err := GetOutbound(w.as(msp, 0, nil), d.Key)
	w.must(err)
	root, err := xsd.Validate(m, b)
	w.must(err)
	return root
}

func only(t *testing.T, ev *Event, kind, to string) Delivery {
	t.Helper()
	for _, d := range ev.Deliveries {
		if d.Kind == kind && d.To == to {
			return d
		}
	}
	t.Fatalf("no %s for %s in %+v", kind, to, ev.Deliveries)
	return Delivery{}
}

func TestQuoteForTheWorkedExample(t *testing.T) {
	w := setup(t)
	q := w.quote
	if q.Amounts.DestInterbank != "135.67" || q.Amounts.DestinationFee != "0.67" || q.Amounts.Credited != "135.00" ||
		!q.Expiry.Equal(t0.Add(QuoteValidity)) || q.IntrmyAgt2Acct.Other != "FXPSGD0001" || q.FXPAgent.BIC != "FXPRGB2LXXX" {
		t.Fatalf("%+v", q)
	}
	// FXPs cannot list quotes; only the source country's IPS may ask.
	if _, err := CreateQuotes(w.as(fxpMSP, 0, nil), QuoteRequest{Corridor: corridor, AmountCurrency: "EUR", Amount: "1",
		SourcePSP: iso.Agent{BIC: "SRCPDEFFXXX"}}); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	if _, err := CreateQuotes(w.as(sgIPS, 0, nil), QuoteRequest{Corridor: corridor, AmountCurrency: "EUR", Amount: "1",
		SourcePSP: iso.Agent{BIC: "SRCPDEFFXXX"}}); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	// Amount to receive: S$135 credited needs EUR 98.50.
	r, err := CreateQuotes(w.as(deIPS, 0, nil), QuoteRequest{Corridor: corridor, AmountCurrency: "SGD", Amount: "135",
		SourcePSP: iso.Agent{BIC: "SRCPDEFFXXX"}})
	w.must(err)
	if r.Quotes[0].Amounts.SourceInterbank != "98.50" {
		t.Fatalf("%+v", r.Quotes[0].Amounts)
	}
	// Capped at the source maximum.
	r, err = CreateQuotes(w.as(deIPS, 0, nil), QuoteRequest{Corridor: corridor, AmountCurrency: "EUR", Amount: "250000",
		SourcePSP: iso.Agent{BIC: "SRCPDEFFXXX"}})
	w.must(err)
	if !r.Quotes[0].Capped || r.Quotes[0].Amounts.SourceInterbank != "100000.00" {
		t.Fatalf("%+v", r.Quotes[0])
	}
}

func TestRates(t *testing.T) {
	w := setup(t)
	if _, err := PublishRate(w.as(deIPS, 0, nil), RateInput{Corridor: corridor, Rate: "1.37740000"}); !errors.Is(err, ErrForbidden) {
		t.Fatal("non-FXP published a rate")
	}
	if _, err := PublishRate(w.as(fxpMSP, 0, nil), RateInput{Corridor: corridor, Rate: "1.3774"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("rate without 8 decimals accepted")
	}
	r2, err := PublishRate(w.as(fxpMSP, time.Second, nil), RateInput{Corridor: corridor, Rate: "1.38000000"})
	w.must(err)
	hist, _ := w.s.ByPartialKey("ratehist", nil, 0)
	if len(hist) != 2 {
		t.Fatalf("history %d", len(hist))
	}
	// The earlier quote stays valid after the rate changes.
	r, _ := w.submit(2*time.Second, w.pacs008())
	if r.Status != string(Forwarded) {
		t.Fatalf("%+v", r)
	}
	if _, err := WithdrawRate(w.as(fxpMSP, 3*time.Second, nil), corridor); err != nil {
		t.Fatal(err)
	}
	resp, _ := CreateQuotes(w.as(deIPS, 4*time.Second, nil), QuoteRequest{Corridor: corridor, AmountCurrency: "EUR", Amount: "10", SourcePSP: iso.Agent{BIC: "SRCPDEFFXXX"}})
	if len(resp.Quotes) != 0 || r2.Rate != "1.38000000" {
		t.Fatal("withdrawn rate still quoted")
	}
}

func TestHappyPathNormalPriority(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008())
	if r.Status != string(Forwarded) {
		t.Fatalf("%+v", r)
	}
	d := only(t, r.Event, "pacs.008", sgIPS)
	out := iso.ReadPacs008(w.outbound(sgIPS, d, xsd.Pacs008Out))
	if out.Amount != "135.67" || out.Currency != "SGD" || out.InstgAgt.BIC != "DSTSSGSGXXX" || out.ClrSys != "FST" {
		t.Fatalf("%+v", out)
	}
	// The destination IPS cannot read the source IPS's collection, and vice versa.
	if _, err := GetOutbound(w.as(deIPS, 0, nil), d.Key); !errors.Is(err, ErrNotFound) {
		t.Fatal("source IPS read the destination message")
	}
	// No personal data in public state.
	for k, v := range w.s.state {
		if strings.Contains(string(v), "Anna Schmidt") || strings.Contains(string(v), "Tan Wei Ling") || strings.Contains(string(v), "DE89370400440532013000") {
			t.Fatalf("personal data in public state under %q", k)
		}
	}
	st := w.status(5*time.Second, out.MsgID)
	if st.Status != string(Accepted) {
		t.Fatalf("%+v", st)
	}
	sd := only(t, st.Event, "pacs.002", deIPS)
	ps := iso.ReadPacs002(w.outbound(deIPS, sd, xsd.Pacs002Out))
	if ps.Status != "ACCC" || ps.OrgnlMsgID != "20261128NXPS08100000001SIPSDEFFXXXX" || ps.InstdAgt.BIC != "SRCPDEFFXXX" || ps.InstgAgt.BIC != "NXGWDEFFXXX" {
		t.Fatalf("%+v", ps)
	}
	if len(st.Event.Notifications) != 1 || st.Event.Notifications[0].FXP != fxpMSP || st.Event.Notifications[0].DestinationAmount != "135.67" {
		t.Fatalf("%+v", st.Event.Notifications)
	}
	// First response wins: a second answer is a correlation failure.
	again := w.status(6*time.Second, out.MsgID, "20261128NXPS02100000001DIPSSGSGXXXX", "20261128NXPS02100000002DIPSSGSGXXXX", "ACCC", "RJCT")
	if again.Status != statusTechnical || again.Reason != "AG09" {
		t.Fatalf("%+v", again)
	}
	p, err := GetPayment(w.as(fxpMSP, 0, nil), uetr1)
	if err != nil || p.Status != Accepted || len(p.History) != 3 {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := GetPayment(w.as("OtherMSP", 0, nil), uetr1); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
}

func TestHighPriorityTimesOutAfter60Seconds(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008("<InstrPrty>NORM</InstrPrty>", "<InstrPrty>HIGH</InstrPrty>"))
	destMsg := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out)).MsgID
	if _, err := ExpireDue(w.as(deIPS, 70*time.Second, nil), 10); !errors.Is(err, ErrForbidden) {
		t.Fatal("non-hub ran the timers")
	}
	early, err := ExpireDue(w.as(hubMSP, 30*time.Second, nil), 10)
	w.must(err)
	if early.Status != "0" {
		t.Fatal("expired before the deadline")
	}
	// Deadline = AccptncDtTm (09:30:00.123) + 60 s; t0 is 09:30:01.
	ex, err := ExpireDue(w.as(hubMSP, 60*time.Second, nil), 10)
	w.must(err)
	if ex.Status != "1" {
		t.Fatalf("%+v", ex)
	}
	cx := w.outbound(sgIPS, only(t, ex.Event, "camt.056", sgIPS), xsd.Camt056Out)
	if cx.Value("FIToFIPmtCxlReq/Undrlyg/TxInf/CxlRsnInf/Rsn/Cd") != "DS24" || cx.Value("FIToFIPmtCxlReq/Undrlyg/TxInf/OrgnlGrpInf/OrgnlMsgId") != destMsg {
		t.Fatalf("camt.056 %q %q want %q", cx.Value("FIToFIPmtCxlReq/Undrlyg/TxInf/CxlRsnInf/Rsn/Cd"), cx.Value("FIToFIPmtCxlReq/Undrlyg/TxInf/OrgnlMsgId"), destMsg)
	}
	rj := iso.ReadPacs002(w.outbound(deIPS, only(t, ex.Event, "pacs.002", deIPS), xsd.Pacs002Out))
	if rj.Status != "RJCT" || rj.Reason != "AB05" {
		t.Fatalf("%+v", rj)
	}
	// A late ACWP does not count.
	late := w.status(65*time.Second, destMsg, "ACCC", "ACWP")
	if late.Reason != "AG09" {
		t.Fatalf("%+v", late)
	}
	p, _ := GetPayment(w.as(hubMSP, 0, nil), uetr1)
	if p.Status != TimedOut {
		t.Fatal(p.Status)
	}
}

func TestHighPriorityAcceptedInTimeIsConfirmedToBothSides(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008("<InstrPrty>NORM</InstrPrty>", "<InstrPrty>HIGH</InstrPrty>"))
	destMsg := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out)).MsgID
	st := w.status(10*time.Second, destMsg, "ACCC", "ACWP")
	src := iso.ReadPacs002(w.outbound(deIPS, only(t, st.Event, "pacs.002", deIPS), xsd.Pacs002Out))
	dst := iso.ReadPacs002(w.outbound(sgIPS, only(t, st.Event, "pacs.002", sgIPS), xsd.Pacs002Out))
	if src.Status != "ACCC" || dst.Status != "ACCC" || dst.InstdAgt.BIC != "DSTPSGSGXXX" || dst.OrgnlMsgID != destMsg {
		t.Fatalf("%+v %+v", src, dst)
	}
	if res, _ := ExpireDue(w.as(hubMSP, 120*time.Second, nil), 10); res.Status != "0" {
		t.Fatal("timer not stopped")
	}
}

func TestNormalPriorityPendingThenOverdue(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008())
	destMsg := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out)).MsgID
	p := w.status(5*time.Second, destMsg, "<TxSts>ACCC</TxSts>", "<TxSts>PDNG</TxSts>", "<FctvIntrBkSttlmDt>\n        <Dt>2026-11-28</Dt>\n      </FctvIntrBkSttlmDt>", "")
	if p.Status != string(Pending) || len(p.Event.Deliveries) != 0 {
		t.Fatalf("PDNG must be recorded, not forwarded: %+v", p)
	}
	ex, _ := ExpireDue(w.as(hubMSP, 70*time.Second, nil), 10)
	if len(ex.Event.Overdue) != 1 || len(ex.Event.Deliveries) != 0 {
		t.Fatalf("%+v", ex.Event)
	}
	// The final status may still arrive (investigation, phase 4).
	fin := w.status(80*time.Second, destMsg, "20261128NXPS02100000001DIPSSGSGXXXX", "20261128NXPS02100000003DIPSSGSGXXXX")
	if fin.Status != string(Accepted) {
		t.Fatalf("%+v", fin)
	}
}

func TestRejections(t *testing.T) {
	cases := map[string]struct {
		edits []string
		at    time.Duration
		code  string
	}{
		"charge bearer":   {[]string{"<ChrgBr>DEBT</ChrgBr>", "<ChrgBr>SHAR</ChrgBr>"}, time.Second, "BE19"},
		"rate":            {[]string{"<PreAgrdXchgRate>1.37740000", "<PreAgrdXchgRate>1.37750000"}, time.Second, "AM09"},
		"amount":          {[]string{`<IntrBkSttlmAmt Ccy="EUR">98.50`, `<IntrBkSttlmAmt Ccy="EUR">98.51`}, time.Second, "AM09"},
		"destination fee": {[]string{`<Amt Ccy="SGD">0.67`, `<Amt Ccy="SGD">0.50`}, time.Second, "AM09"},
		"currency":        {[]string{`<IntrBkSttlmAmt Ccy="EUR">`, `<IntrBkSttlmAmt Ccy="USD">`}, time.Second, "CURR"},
		"intermediary":    {[]string{"<Id>FXPSGD0001</Id>", "<Id>FXPSGD9999</Id>"}, time.Second, "RC11"},
		"fx agent":        {[]string{"<BICFI>FXPRGB2LXXX</BICFI>", "<BICFI>FXPXGB2LXXX</BICFI>"}, time.Second, "AGNT"},
		"unknown PSP":     {[]string{"<CdtrAgt>\n        <FinInstnId>\n          <BICFI>DSTPSGSGXXX", "<CdtrAgt>\n        <FinInstnId>\n          <BICFI>UNKNSGSGXXX"}, time.Second, "CNOR"},
		"expired quote":   {nil, 11 * time.Minute, "DS04"},
		"window passed":   {[]string{"<AccptncDtTm>2026-11-28T09:30:00.123Z", "<AccptncDtTm>2026-11-28T09:28:00.123Z"}, time.Second, "AB06"},
		"no quote":        {[]string{"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "00000000-0000-4000-8000-000000000000"}, time.Second, "FF02"},
	}
	for name, c := range cases {
		w := setup(t)
		r, err := SubmitPayment(w.as(deIPS, c.at, map[string][]byte{"pacs008": w.pacs008(c.edits...)}))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if r.Status != string(Rejected) || r.Reason != c.code {
			t.Errorf("%s: %+v", name, r)
			continue
		}
		rj := iso.ReadPacs002(w.outbound(deIPS, only(t, r.Event, "pacs.002", deIPS), xsd.Pacs002Out))
		if rj.Status != "RJCT" || rj.Reason != c.code {
			t.Errorf("%s: %+v", name, rj)
		}
	}
}

func TestReplaysAndFormatRules(t *testing.T) {
	w := setup(t)
	w.submit(time.Second, w.pacs008())
	dup, _ := w.submit(2*time.Second, w.pacs008())
	if dup.Reason != "DUPL" {
		t.Fatalf("%+v", dup)
	}
	dupUETR, _ := w.submit(2*time.Second, w.pacs008("20261128NXPS08100000001SIPSDEFFXXXX", "20261128NXPS08100000009SIPSDEFFXXXX"))
	if dupUETR.Reason != "DUPL" {
		t.Fatalf("%+v", dupUETR)
	}
	// Wrong sender in the Message ID, rate with 10 decimals: technical (admi.002 FF02).
	for _, e := range [][]string{
		{"20261128NXPS08100000001SIPSDEFFXXXX", "20261128NXPS08100000001OTHRDEFFXXXX"},
		{"<PreAgrdXchgRate>1.37740000", "<PreAgrdXchgRate>1.3774000000"},
		{"<Cd>TIP</Cd>", "<Cd>FST</Cd>"},
	} {
		r, _ := w.submit(3*time.Second, w.pacs008(e...))
		if r.Status != statusTechnical || r.Reason != "FF02" || r.Event.Deliveries[0].Kind != "admi.002" {
			t.Errorf("%v: %+v", e, r)
		}
	}
	// Only an IPS may submit; a malformed message fails the transaction.
	if _, err := SubmitPayment(w.as(fxpMSP, 0, map[string][]byte{"pacs008": w.pacs008()})); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	if _, err := SubmitPayment(w.as(deIPS, 0, map[string][]byte{"pacs008": []byte("<x/>")})); err == nil {
		t.Fatal("malformed message accepted")
	}
}

func TestHighToCountryWithoutHighPriority(t *testing.T) {
	w := setup(t)
	k, _ := GetCountry(w.as(hubMSP, 0, nil), "SG")
	k.HighPriority = false
	w.must(PutCountry(w.as(hubMSP, 0, nil), k))
	r, _ := w.submit(time.Second, w.pacs008("<InstrPrty>NORM</InstrPrty>", "<InstrPrty>HIGH</InstrPrty>"))
	if r.Reason != "AG02" {
		t.Fatalf("%+v", r)
	}
}

func TestStatusRules(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008("<InstrPrty>NORM</InstrPrty>", "<InstrPrty>HIGH</InstrPrty>"))
	destMsg := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out)).MsgID
	pd := w.status(5*time.Second, destMsg, "<TxSts>ACCC</TxSts>", "<TxSts>PDNG</TxSts>", "<FctvIntrBkSttlmDt>\n        <Dt>2026-11-28</Dt>\n      </FctvIntrBkSttlmDt>", "")
	if pd.Reason != "FF02" {
		t.Fatalf("PDNG on HIGH: %+v", pd)
	}
	// The correlated, broken pacs.002 also ends the payment for the source: RJCT DS28.
	if rj := iso.ReadPacs002(w.outbound(deIPS, only(t, pd.Event, "pacs.002", deIPS), xsd.Pacs002Out)); rj.Status != "RJCT" || rj.Reason != "DS28" {
		t.Fatalf("%+v", rj)
	}
	only(t, pd.Event, "admi.002", sgIPS)
	wrongMsg := w.status(5*time.Second, "20261128NXPS08100000001NXGWSGSGXXXX", "20261128NXPS02100000001DIPSSGSGXXXX", "20261128NXPS02100000004DIPSSGSGXXXX")
	if wrongMsg.Reason != "AG09" {
		t.Fatalf("%+v", wrongMsg)
	}
	if _, err := RecordStatus(w.as(deIPS, 5*time.Second, map[string][]byte{"pacs002": []byte(samplePacs(t, "pacs.002.001.15_inbound.xml"))})); err != nil {
		t.Fatal(err)
	}
}

func TestReferenceDataRules(t *testing.T) {
	w := setup(t)
	if _, err := Configure(w.as("OtherMSP", 0, nil)); !errors.Is(err, ErrForbidden) {
		t.Fatal("reconfigured")
	}
	if err := PutCountry(w.as(deIPS, 0, nil), Country{}); !errors.Is(err, ErrForbidden) {
		t.Fatal("non-hub changed a country")
	}
	if err := PutPSP(w.as(sgIPS, 0, nil), PSP{Country: "DE", Agent: iso.Agent{BIC: "XXXXDEFFXXX"}, Active: true}); !errors.Is(err, ErrForbidden) {
		t.Fatal("foreign IPS onboarded a PSP")
	}
	k, _ := GetCountry(w.as(hubMSP, 0, nil), "SG")
	k.Code = "MY"
	if err := PutCountry(w.as(hubMSP, 0, nil), k); !errors.Is(err, ErrConflict) && !errors.Is(err, ErrInvalid) {
		t.Fatalf("one IPS for two countries: %v", err)
	}
	f, err := FeeFormula(w.as(deIPS, 0, nil), "SG", "SGD")
	if err != nil || f.Nominal != "0.67" {
		t.Fatal(f, err)
	}
	b, _ := json.Marshal(w.quote)
	if strings.Contains(string(b), "Anna") {
		t.Fatal("quote holds personal data")
	}
}
