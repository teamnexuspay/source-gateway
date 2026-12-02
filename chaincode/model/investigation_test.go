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

func (w *world) statusRequest(at time.Duration, edits ...string) Result {
	w.t.Helper()
	r, err := RequestStatus(w.as(deIPS, at, map[string][]byte{"pacs028": []byte(edit(w.t, samplePacs(w.t, "pacs.028.001.06_inbound.xml"), edits...))}))
	w.must(err)
	return r
}

func (w *world) timers(at time.Duration) Result {
	w.t.Helper()
	r, err := ExpireDue(w.as(hubMSP, at, nil), 50)
	w.must(err)
	return r
}

func countKind(ev *Event, kind, to string) int {
	n := 0
	for _, d := range ev.Deliveries {
		if d.Kind == kind && d.To == to {
			n++
		}
	}
	return n
}

func TestStatusRequestFromTheSource(t *testing.T) {
	w := setup(t)
	// Unknown UETR: admi.002 AG09.
	if r := w.statusRequest(time.Second); r.Reason != "AG09" {
		t.Fatalf("%+v", r)
	}
	r, _ := w.submit(time.Second, w.pacs008())
	destMsg := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out)).MsgID
	open := w.statusRequest(2*time.Second, "20261128NXPS28100000001SIPSDEFFXXXX", "20261128NXPS28100000002SIPSDEFFXXXX")
	if st := iso.ReadPacs002(w.outbound(deIPS, only(t, open.Event, "pacs.002", deIPS), xsd.Pacs002Out)); st.Status != "PDNG" || st.OrgnlMsgID != "20261128NXPS08100000001SIPSDEFFXXXX" {
		t.Fatalf("%+v", st)
	}
	w.status(3*time.Second, destMsg)
	done := w.statusRequest(4*time.Second, "20261128NXPS28100000001SIPSDEFFXXXX", "20261128NXPS28100000003SIPSDEFFXXXX")
	if st := iso.ReadPacs002(w.outbound(deIPS, only(t, done.Event, "pacs.002", deIPS), xsd.Pacs002Out)); st.Status != "ACCC" || st.SettleDt == "" {
		t.Fatalf("%+v", st)
	}
	// A replayed Message ID: admi.002 FF02. Another IPS asking: AG09.
	if again := w.statusRequest(5*time.Second, "20261128NXPS28100000001SIPSDEFFXXXX", "20261128NXPS28100000003SIPSDEFFXXXX"); again.Reason != "FF02" {
		t.Fatalf("%+v", again)
	}
	other, err := RequestStatus(w.as(sgIPS, 5*time.Second, map[string][]byte{"pacs028": []byte(edit(t, samplePacs(t, "pacs.028.001.06_inbound.xml"),
		"20261128NXPS28100000001SIPSDEFFXXXX", "20261128NXPS28100000004DIPSSGSGXXXX"))}))
	w.must(err)
	if other.Reason != "AG09" {
		t.Fatalf("%+v", other)
	}
}

func TestInvestigationOfASilentNormalPayment(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008())
	destMsg := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out)).MsgID
	w.timers(61 * time.Second) // window passes: overdue, no pacs.028 yet
	if e := w.timers(3 * time.Minute); countKind(e.Event, "pacs.028", sgIPS) != 0 {
		t.Fatal("pacs.028 before 4 minutes")
	}
	// 4 minutes after receipt: first pacs.028 to the Destination IPS.
	e := w.timers(time.Second + 4*time.Minute)
	if countKind(e.Event, "pacs.028", sgIPS) != 1 {
		t.Fatalf("%+v", e.Event)
	}
	req := iso.ReadPacs028(w.outbound(sgIPS, only(t, e.Event, "pacs.028", sgIPS), xsd.Pacs028Out))
	if req.OrgnlUETR != uetr1 || !strings.HasSuffix(req.MsgID, "NXGWSGSGXXXX") {
		t.Fatalf("%+v", req)
	}
	// 1 hour of silence: Service Desk ticket for the Destination IPS.
	e = w.timers(time.Second + time.Hour)
	if len(e.Event.Tickets) != 1 || e.Event.Tickets[0].Reason != "NO_RESPONSE" || e.Event.Tickets[0].For != sgIPS {
		t.Fatalf("%+v", e.Event)
	}
	// It answers PDNG: no more NO_RESPONSE; still PDNG at 24 h: STILL_PENDING ticket.
	w.status(2*time.Hour, destMsg, "<TxSts>ACCC</TxSts>", "<TxSts>PDNG</TxSts>", "<FctvIntrBkSttlmDt>\n        <Dt>2026-11-28</Dt>\n      </FctvIntrBkSttlmDt>", "")
	sent := 1
	for _, at := range []time.Duration{6*time.Hour + 5*time.Minute, 12*time.Hour + 5*time.Minute, 18*time.Hour + 5*time.Minute} {
		sent += countKind(w.timers(at).Event, "pacs.028", sgIPS)
	}
	e = w.timers(24*time.Hour + 5*time.Minute)
	sent += countKind(e.Event, "pacs.028", sgIPS)
	if len(e.Event.Tickets) != 1 || e.Event.Tickets[0].Reason != "STILL_PENDING" {
		t.Fatalf("%+v", e.Event)
	}
	// No more pacs.028 after 30 hours; five were sent (4 min, then every 6 h).
	sent += countKind(w.timers(31*time.Hour).Event, "pacs.028", sgIPS)
	if sent != 5 {
		t.Fatalf("pacs.028 sent %d", sent)
	}
	p, _ := GetPayment(w.as(hubMSP, 0, nil), uetr1)
	if p.StatusRequests != 5 || !p.InvestigateAt.IsZero() || len(p.Tickets) != 2 {
		t.Fatalf("%+v", p)
	}
	tickets, err := ListTickets(w.as(sgIPS, 0, nil))
	w.must(err)
	if len(tickets) != 2 {
		t.Fatalf("%+v", tickets)
	}
	if mine, _ := ListTickets(w.as(deIPS, 0, nil)); len(mine) != 0 {
		t.Fatal("source IPS sees the destination's tickets")
	}
	// The final status finally arrives: investigation over.
	fin := w.status(32*time.Hour, destMsg, "20261128NXPS02100000001DIPSSGSGXXXX", "20261128NXPS02100000009DIPSSGSGXXXX")
	if fin.Status != string(Accepted) {
		t.Fatalf("%+v", fin)
	}
}

func TestFinalStatusStopsTheInvestigation(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008())
	destMsg := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out)).MsgID
	w.status(10*time.Second, destMsg)
	if e := w.timers(2 * time.Hour); countKind(e.Event, "pacs.028", sgIPS) != 0 || len(e.Event.Tickets) != 0 {
		t.Fatalf("%+v", e.Event)
	}
	if keys, _ := w.s.ByPartialKey("invest", nil, 0); len(keys) != 0 {
		t.Fatal("investigation key left")
	}
}

func TestCancellationResolution(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008("<InstrPrty>NORM</InstrPrty>", "<InstrPrty>HIGH</InstrPrty>"))
	_ = r
	resolve := func(at time.Duration, edits ...string) Result {
		t.Helper()
		res, err := RecordResolution(w.as(sgIPS, at, map[string][]byte{"camt029": []byte(edit(t, samplePacs(t, "camt.029.001.13_inbound.xml"), edits...))}))
		w.must(err)
		return res
	}
	// Before any camt.056: nothing to resolve.
	if res := resolve(10 * time.Second); res.Reason != "AG09" {
		t.Fatalf("%+v", res)
	}
	w.timers(61 * time.Second) // HIGH timeout: camt.056 DS24
	// The destination refuses to cancel: ticket for the IPSOs.
	res := resolve(70*time.Second, "20261128NXCA29100000001DIPSSGSGXXXX", "20261128NXCA29100000002DIPSSGSGXXXX", "<Conf>CNCL</Conf>", "<Conf>RJCR</Conf>")
	if res.Status != "RJCR" || len(res.Event.Tickets) != 1 || res.Event.Tickets[0].Reason != "CANCELLATION_REFUSED" {
		t.Fatalf("%+v", res)
	}
	// Answered: a second camt.029 does not correlate.
	if again := resolve(80*time.Second, "20261128NXCA29100000001DIPSSGSGXXXX", "20261128NXCA29100000003DIPSSGSGXXXX"); again.Reason != "AG09" {
		t.Fatalf("%+v", again)
	}
	p, _ := GetPayment(w.as(hubMSP, 0, nil), uetr1)
	if p.Cancellation != "RJCR" || p.Status != TimedOut {
		t.Fatalf("%+v", p)
	}
}

func TestReturnIsLinkedToTheOriginal(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008())
	destMsg := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out)).MsgID
	w.status(5*time.Second, destMsg)
	// The return goes SG → DE: reverse reference data.
	w.must(PutFXPAccount(w.as(hubMSP, 0, nil), FXPAccount{FXP: fxpMSP, Country: "SG", Currency: "SGD", SAP: iso.Agent{BIC: "DSTSSGSGXXX"},
		SAPMSP: "DestinationSAPMSP", Account: iso.Account{Other: "FXPSGD0001"}}))
	back := Corridor{SourceCountry: "SG", SourceCurrency: "SGD", DestinationCountry: "DE", DestinationCurrency: "EUR"}
	_, err := PublishRate(w.as(fxpMSP, 6*time.Second, nil), RateInput{Corridor: back, Rate: "0.72600000"})
	w.must(err)
	_, err = PutRelationship(w.as(hubMSP, 0, nil), RelationshipInput{FXP: fxpMSP, PSPCountry: "SG", PSP: iso.Agent{BIC: "DSTPSGSGXXX"}})
	w.must(err)
	resp, err := CreateQuotes(w.as(sgIPS, 7*time.Second, nil), QuoteRequest{Corridor: back, AmountCurrency: "SGD", Amount: "135.00", SourcePSP: iso.Agent{BIC: "DSTPSGSGXXX"}})
	w.must(err)
	q := resp.Quotes[0]
	// Build the return from the sample, mirrored.
	s := samplePacs(t, "pacs.008.001.13_inbound.xml")
	for _, e := range [][2]string{
		{"20261128NXPS08100000001SIPSDEFFXXXX", "20261128NXPS08100000009DIPSSGSGXXXX"},
		{uetr1, "5f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c"},
		{"<Cd>TIP</Cd>", "<Cd>FST</Cd>"},
		{"<InstrPrty>NORM</InstrPrty>", "<InstrPrty>NORM</InstrPrty>\n        <LclInstrm>\n          <Cd>RTR</Cd>\n        </LclInstrm>"},
		{`<IntrBkSttlmAmt Ccy="EUR">98.50</IntrBkSttlmAmt>`, `<IntrBkSttlmAmt Ccy="SGD">` + q.Amounts.SourceInterbank + `</IntrBkSttlmAmt>`},
		{"<UnitCcy>EUR</UnitCcy>", "<UnitCcy>SGD</UnitCcy>"}, {"<QtdCcy>SGD</QtdCcy>", "<QtdCcy>EUR</QtdCcy>"},
		{"<PreAgrdXchgRate>1.37740000</PreAgrdXchgRate>", "<PreAgrdXchgRate>" + q.Amounts.Rate + "</PreAgrdXchgRate>"},
		{"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", q.QuoteID},
		{"<Invoice 4711>", ""},
	} {
		s = strings.Replace(s, e[0], e[1], 1)
	}
	s = strings.Replace(s, "<Ustrd>Invoice 4711</Ustrd>", "<Ustrd>NexusOrgnlUETR:"+uetr1+"</Ustrd>", 1)
	// Swap the agents: SRCP↔DSTP, SRCS↔DSTS, accounts.
	s = strings.NewReplacer("SRCPDEFFXXX", "DSTPSGSGXXX", "DSTPSGSGXXX", "SRCPDEFFXXX", "SRCSDEFFXXX", "DSTSSGSGXXX", "DSTSSGSGXXX", "SRCSDEFFXXX",
		"FXPEUR0001", "FXPSGD0001", "FXPSGD0001", "FXPEUR0001").Replace(s)
	s = fixCharges(t, s, q)
	ret, err := SubmitPayment(w.as(sgIPS, 8*time.Second, map[string][]byte{"pacs008": []byte(s)}))
	w.must(err)
	if ret.Status != string(Forwarded) {
		t.Fatalf("return: %+v", ret)
	}
	tr, err := GetReturnTrace(w.as(deIPS, 0, nil), uetr1)
	w.must(err)
	if len(tr.Returns) != 1 || tr.Returns[0].ReturnOf != uetr1 || tr.Returns[0].SourceCountry != "SG" {
		t.Fatalf("%+v", tr)
	}
	if _, err := GetReturnTrace(w.as("OtherMSP", 0, nil), uetr1); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
}

// fixCharges sets the return's charges: the Source PSP fee (0) and the Destination PSP fee from
// the quote, in the right currencies.
func fixCharges(t *testing.T, s string, q Quote) string {
	t.Helper()
	i := strings.Index(s, "<ChrgsInf>")
	j := strings.LastIndex(s, "</ChrgsInf>") + len("</ChrgsInf>")
	if i < 0 || j < i {
		t.Fatal("no ChrgsInf")
	}
	ch := "<ChrgsInf>\n        <Amt Ccy=\"SGD\">0.00</Amt>\n        <Agt>\n          <FinInstnId>\n            <BICFI>DSTPSGSGXXX</BICFI>\n          </FinInstnId>\n        </Agt>\n      </ChrgsInf>\n" +
		"      <ChrgsInf>\n        <Amt Ccy=\"EUR\">" + q.Amounts.DestinationFee + "</Amt>\n        <Agt>\n          <FinInstnId>\n            <BICFI>SRCPDEFFXXX</BICFI>\n          </FinInstnId>\n        </Agt>\n      </ChrgsInf>"
	return s[:i] + ch + s[j:]
}
