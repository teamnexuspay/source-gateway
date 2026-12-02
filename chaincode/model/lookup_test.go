// SPDX-License-Identifier: Apache-2.0

package model

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

const vid1 = "20261128SIPSDEFFXXXSRCPDEFFXXX00001"

func edit(t *testing.T, s string, edits ...string) string {
	t.Helper()
	for i := 0; i+1 < len(edits); i += 2 {
		if !strings.Contains(s, edits[i]) {
			t.Fatalf("edit target %q not found", edits[i])
		}
		s = strings.Replace(s, edits[i], edits[i+1], 1)
	}
	return s
}

func (w *world) lookup(at time.Duration, edits ...string) Result {
	w.t.Helper()
	r, err := SubmitLookup(w.as(deIPS, at, map[string][]byte{"acmt023": []byte(edit(w.t, samplePacs(w.t, "acmt.023.001.04_inbound.xml"), edits...))}))
	w.must(err)
	return r
}

func (w *world) report(at time.Duration, edits ...string) Result {
	w.t.Helper()
	r, err := RecordLookupReport(w.as(sgIPS, at, map[string][]byte{"acmt024": []byte(edit(w.t, samplePacs(w.t, "acmt.024.001.04_inbound.xml"), edits...))}))
	w.must(err)
	return r
}

// accountRequest turns the sample proxy lookup into an account lookup at the given PSP.
var proxyBlock = regexp.MustCompile(`(?s)<Prxy>.*</Prxy>`)

func (w *world) accountLookup(at time.Duration, bic string) Result {
	w.t.Helper()
	s := samplePacs(w.t, "acmt.023.001.04_inbound.xml")
	s = proxyBlock.ReplaceAllString(s, "<Id><Othr><Id>1234567890</Id></Othr></Id>")
	s = strings.Replace(s, "<Agt>\n          <FinInstnId>\n            <PstlAdr>\n              <Ctry>SG", "<Agt>\n          <FinInstnId>\n            <BICFI>"+bic+"</BICFI>\n            <PstlAdr>\n              <Ctry>SG", 1)
	r, err := SubmitLookup(w.as(deIPS, at, map[string][]byte{"acmt023": []byte(s)}))
	w.must(err)
	return r
}

func negativeReason(t *testing.T, w *world, r Result) string {
	t.Helper()
	x := iso.ReadAcmt024(w.outbound(deIPS, only(t, r.Event, "acmt.024", deIPS), xsd.Acmt024Out))
	if x.Verified {
		t.Fatalf("expected a negative acmt.024: %+v", x)
	}
	return x.Reason
}

func TestProxyLookup(t *testing.T) {
	w := setup(t)
	r := w.lookup(time.Second)
	if r.Status != AwaitDirectory {
		t.Fatalf("%+v", r)
	}
	req := iso.ReadAcmt023(w.outbound(sgIPS, only(t, r.Event, "acmt.023", sgIPS), xsd.Acmt023Out))
	if req.Assignee != "DIPSSGSGXXX" || req.ProxyID != "+65-91234567" || req.Country != "SG" {
		t.Fatalf("%+v", req)
	}
	rep := w.report(3 * time.Second)
	if rep.Status != "VERIFIED" {
		t.Fatalf("%+v", rep)
	}
	got := iso.ReadAcmt024(w.outbound(deIPS, only(t, rep.Event, "acmt.024", deIPS), xsd.Acmt024Out))
	if !got.Verified || got.Assignee != "SRCPDEFFXXX" || got.Agent.BIC != "DSTPSGSGXXX" || got.OriginalID != vid1 {
		t.Fatalf("%+v", got)
	}
	l, err := GetLookup(w.as(sgIPS, 0, nil), vid1)
	w.must(err)
	if l.Stage != LookupDone || !l.Verified || l.AccountHash == "" || l.Kind != "proxy" {
		t.Fatalf("%+v", l)
	}
	for k, v := range w.s.state {
		if strings.Contains(string(v), "Tan Wei Ling") || strings.Contains(string(v), "91234567") || strings.Contains(string(v), "1234567890") {
			t.Fatalf("personal data in public state under %q", k)
		}
	}
	// The same Verification ID again: DUPL, no new lookup.
	dup := w.lookup(4*time.Second, "20261128NXAC23100000001SIPSDEFFXXXX", "20261128NXAC23100000002SIPSDEFFXXXX")
	if negativeReason(t, w, dup) != "DUPL" {
		t.Fatal("DUPL")
	}
	for _, d := range dup.Event.Deliveries {
		if d.To == sgIPS {
			t.Fatal("duplicate forwarded")
		}
	}
	// A second report for a finished lookup: AG09.
	if again := w.report(5*time.Second, "20261128NXAC24100000001DIPSSGSGXXXX", "20261128NXAC24100000002DIPSSGSGXXXX"); again.Reason != "AG09" {
		t.Fatalf("%+v", again)
	}
}

func TestProxyThenAccountVerification(t *testing.T) {
	w := setup(t)
	w.must(PutPSP(w.as(sgIPS, 0, nil), PSP{Country: "SG", Agent: iso.Agent{BIC: "DSTPSGSGXXX"}, Active: true, AccountResolution: true}))
	w.lookup(time.Second)
	// The directory resolves the proxy; the PSP verifies accounts, so it is asked next.
	dir := w.report(2 * time.Second)
	if dir.Status != AwaitPSP {
		t.Fatalf("%+v", dir)
	}
	req := iso.ReadAcmt023(w.outbound(sgIPS, only(t, dir.Event, "acmt.023", sgIPS), xsd.Acmt023Out))
	if req.Proxy() || req.Assignee != "DSTPSGSGXXX" || req.Account.Other != "1234567890" || req.Agent.BIC != "DSTPSGSGXXX" ||
		req.Root.Value("IdVrfctnReq/Assgnmt/FrstAgt/FinInstnId/BICFI") != "SRCPDEFFXXX" ||
		req.Root.Value("IdVrfctnReq/Assgnmt/Assgne/Agt/FinInstnId/PstlAdr/Ctry") != "DE" {
		t.Fatalf("%+v", req)
	}
	if only(t, dir.Event, "acmt.023", sgIPS).Key == "" {
		t.Fatal("no message")
	}
	// No answer reaches the source yet.
	for _, d := range dir.Event.Deliveries {
		if d.To == deIPS {
			t.Fatal("answered before the PSP")
		}
	}
	psp := w.report(4*time.Second, "20261128NXAC24100000001DIPSSGSGXXXX", "20261128NXAC24100000002DIPSSGSGXXXX")
	if psp.Status != "VERIFIED" {
		t.Fatalf("%+v", psp)
	}
	only(t, psp.Event, "acmt.024", deIPS)
}

func TestLookupNegatives(t *testing.T) {
	w := setup(t)
	n := 0
	fresh := func(edits ...string) []string { // a new MsgId and Verification ID each time
		n++
		seq := string(rune('A' + n))
		return append([]string{"20261128NXAC23100000001SIPSDEFFXXXX", "20261128NXAC2310000000" + seq + "SIPSDEFFXXXX",
			vid1, "20261128SIPSDEFFXXXSRCPDEFFXXX0000" + seq}, edits...)
	}
	// Source PSP not onboarded: RC03 (its BIC is also in the Verification ID).
	r := w.lookup(time.Second, "20261128NXAC23100000001SIPSDEFFXXXX", "20261128NXAC23100000009SIPSDEFFXXXX",
		vid1, "20261128SIPSDEFFXXXOTHRDEFFXXX00001", "<BICFI>SRCPDEFFXXX</BICFI>", "<BICFI>OTHRDEFFXXX</BICFI>")
	if negativeReason(t, w, r) != "RC03" {
		t.Fatal("RC03")
	}
	// Unknown destination country: AGNT.
	if negativeReason(t, w, w.lookup(time.Second, fresh("<Ctry>SG</Ctry>", "<Ctry>MY</Ctry>")...)) != "AGNT" {
		t.Fatal("AGNT")
	}
	// Account at an unknown PSP, an inactive one, one that does not verify accounts.
	w.must(PutPSP(w.as(sgIPS, 0, nil), PSP{Country: "SG", Agent: iso.Agent{BIC: "OFFLSGSGXXX"}, Active: false}))
	for bic, want := range map[string]string{"NONESGSGXXX": "RC04", "OFFLSGSGXXX": "BNOR", "DSTPSGSGXXX": "AB08"} {
		n++
		seq := string(rune('A' + n))
		s := edit(t, samplePacs(t, "acmt.023.001.04_inbound.xml"), "20261128NXAC23100000001SIPSDEFFXXXX", "20261128NXAC2310000000"+seq+"SIPSDEFFXXXX",
			vid1, "20261128SIPSDEFFXXXSRCPDEFFXXX0000"+seq)
		s = proxyBlock.ReplaceAllString(s, "<Id><Othr><Id>1234567890</Id></Othr></Id>")
		s = strings.Replace(s, "<PstlAdr>\n              <Ctry>SG", "<BICFI>"+bic+"</BICFI>\n            <PstlAdr>\n              <Ctry>SG", 1)
		r, err := SubmitLookup(w.as(deIPS, time.Second, map[string][]byte{"acmt023": []byte(s)}))
		w.must(err)
		if got := negativeReason(t, w, r); got != want {
			t.Fatalf("%s: %s, want %s", bic, got, want)
		}
	}
	// Proxy type the destination does not accept: FF01.
	sg, _ := GetCountry(w.as(hubMSP, 0, nil), "SG")
	sg.ProxyTypes = []string{"EMAL"}
	w.must(PutCountry(w.as(hubMSP, 0, nil), sg))
	if negativeReason(t, w, w.lookup(time.Second, fresh()...)) != "FF01" {
		t.Fatal("FF01")
	}
}

func TestLookupFormatRulesAndTimeout(t *testing.T) {
	w := setup(t)
	// Wrong sender in the Message ID, a name to compare: admi.002 to the Source IPS.
	for _, e := range [][]string{
		{"SIPSDEFFXXXX</MsgId>", "SIPSXXXXXXXX</MsgId>"},
		{"<Pty/>", "<Pty><Nm>Tan</Nm></Pty>"},
	} {
		r := w.lookup(time.Second, e...)
		if r.Status != statusTechnical || r.Reason != "FF02" {
			t.Fatalf("%v: %+v", e, r)
		}
		only(t, r.Event, "admi.002", deIPS)
	}
	// Nobody answers within the window (60 s): negative acmt.024, NORR.
	w.lookup(time.Second, "20261128NXAC23100000001SIPSDEFFXXXX", "20261128NXAC23100000005SIPSDEFFXXXX")
	if res, _ := ExpireDue(w.as(hubMSP, 30*time.Second, nil), 10); res.Status != "0" {
		t.Fatal("expired early")
	}
	res, err := ExpireDue(w.as(hubMSP, 62*time.Second, nil), 10)
	w.must(err)
	if res.Status != "1" || negativeReason(t, w, res) != "NORR" {
		t.Fatalf("%+v", res)
	}
	// The late report is a correlation failure.
	if late := w.report(63 * time.Second); late.Reason != "AG09" {
		t.Fatalf("%+v", late)
	}
}

func TestBrokenReportEndsTheLookup(t *testing.T) {
	w := setup(t)
	w.lookup(time.Second)
	// Vrfctn true with a reason code breaks the usage rules: admi.002 FF02 to the destination,
	// negative acmt.024 DS28 to the source.
	r := w.report(2*time.Second, "<Vrfctn>true</Vrfctn>", "<Vrfctn>true</Vrfctn>\n      <Rsn>\n        <Cd>AC01</Cd>\n      </Rsn>")
	if r.Reason != "FF02" {
		t.Fatalf("%+v", r)
	}
	only(t, r.Event, "admi.002", sgIPS)
	if negativeReason(t, w, r) != "DS28" {
		t.Fatal("DS28")
	}
}
