// SPDX-License-Identifier: Apache-2.0

package iso

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

func sampleTree(t *testing.T, m xsd.Message, name string) *xsd.Node {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "contracts", "samples", name))
	if err != nil {
		t.Fatal(err)
	}
	root, err := xsd.Validate(m, b)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// sameXML compares two documents after dropping CreDtTm (set to "now" by the builders).
func sameXML(t *testing.T, m xsd.Message, got []byte, want *xsd.Node) {
	t.Helper()
	g, err := xsd.Validate(m, got)
	if err != nil {
		t.Fatal(err)
	}
	strip := func(n *xsd.Node) string {
		s := string(xsd.Marshal(n, m.Namespace()))
		for _, tag := range []string{"CreDtTm"} {
			for {
				i := strings.Index(s, "<"+tag+">")
				if i < 0 {
					break
				}
				j := strings.Index(s[i:], "</"+tag+">")
				s = s[:i] + s[i+j+len(tag)+3:]
			}
		}
		return s
	}
	if a, b := strip(g), strip(want); a != b {
		t.Fatalf("got\n%s\nwant\n%s", a, b)
	}
}

func TestAcmt023ForwardMatchesSample(t *testing.T) {
	r := ReadAcmt023(sampleTree(t, xsd.Acmt023In, "acmt.023.001.04_inbound.xml"))
	if !r.Proxy() || r.ProxyType != "MBNO" || r.Country != "SG" || r.Assigner.BIC != "SRCPDEFFXXX" || r.AssignerCountry != "DE" ||
		r.VerificationID != "20261128SIPSDEFFXXXSRCPDEFFXXX00001" || r.PartyName != "" {
		t.Fatalf("%+v", r)
	}
	out, err := r.Destination(Forward{Now: now, MsgID: "20261128NXAC23100000001NXGWSGSGXXXX", Gateway: "NXGWSGSGXXX",
		Assignee: Agent{BIC: "DIPSSGSGXXX"}})
	if err != nil {
		t.Fatal(err)
	}
	sameXML(t, xsd.Acmt023Out, out, sampleTree(t, xsd.Acmt023Out, "acmt.023.001.04_outbound.xml"))

	// Account verification after resolution: the resolved account and PSP replace the proxy.
	out, err = r.Destination(Forward{Now: now, MsgID: "20261128NXAC23100000002NXGWSGSGXXXX", Gateway: "NXGWSGSGXXX",
		Assignee: Agent{BIC: "DSTPSGSGXXX"}, Account: &Account{Other: "1234567890"}, Agent: &Agent{BIC: "DSTPSGSGXXX"}})
	if err != nil {
		t.Fatal(err)
	}
	root, _ := xsd.Validate(xsd.Acmt023Out, out)
	v := ReadAcmt023(root)
	if v.Proxy() || v.Account.Other != "1234567890" || v.Agent.BIC != "DSTPSGSGXXX" || v.Country != "SG" || v.Assignee != "DSTPSGSGXXX" {
		t.Fatalf("%+v", v)
	}
}

func TestAcmt024(t *testing.T) {
	r := ReadAcmt024(sampleTree(t, xsd.Acmt024In, "acmt.024.001.04_inbound.xml"))
	if !r.Verified || r.OriginalID != "20261128SIPSDEFFXXXSRCPDEFFXXX00001" || r.Agent.BIC != "DSTPSGSGXXX" || r.Account.Other != "1234567890" || !r.HasPartyName {
		t.Fatalf("%+v", r)
	}
	out, err := r.Source(now, "20261128NXAC24100000001NXGWSGSGXXXX", "NXGWSGSGXXX", Agent{BIC: "SRCPDEFFXXX"})
	if err != nil {
		t.Fatal(err)
	}
	// The sample masks the real name; the spec (11.2.3 step 4) passes it unmasked to the Source
	// PSP for screening, and Nexus never changes names. Everything else matches the sample.
	want := sampleTree(t, xsd.Acmt024Out, "acmt.024.001.04_outbound.xml")
	want.Find("IdVrfctnRpt/Rpt/UpdtdPtyAndAcctId/Pty").Set("Nm", "Tan Wei Ling")
	sameXML(t, xsd.Acmt024Out, out, want)

	neg, err := BuildNegativeAcmt024(Negative{Now: now, MsgID: "20261128NXAC24100000002NXGWSGSGXXXX", Gateway: "NXGWSGSGXXX",
		SourcePSP: Agent{BIC: "SRCPDEFFXXX"}, OriginalID: r.OriginalID, Reason: "NORR"})
	if err != nil {
		t.Fatal(err)
	}
	root, _ := xsd.Validate(xsd.Acmt024Out, neg)
	if n := ReadAcmt024(root); n.Verified || n.Reason != "NORR" || n.Updated {
		t.Fatalf("%+v", n)
	}
	_ = time.Second
}

func TestInvestigationMessages(t *testing.T) {
	r := ReadPacs028(sampleTree(t, xsd.Pacs028In, "pacs.028.001.06_inbound.xml"))
	if r.OrgnlUETR != "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c" || r.MsgID != "20261128NXPS28100000001SIPSDEFFXXXX" {
		t.Fatalf("%+v", r)
	}
	out, err := BuildPacs028(StatusRequest{Now: now, MsgID: "20261128NXPS28100000001NXGWSGSGXXXX", UETR: r.OrgnlUETR, EndToEndID: "E2E-20261128-0001"})
	if err != nil {
		t.Fatal(err)
	}
	sameXML(t, xsd.Pacs028Out, out, sampleTree(t, xsd.Pacs028Out, "pacs.028.001.06_outbound.xml"))
	c := ReadCamt029(sampleTree(t, xsd.Camt029In, "camt.029.001.13_inbound.xml"))
	if c.Confirmation != "CNCL" || c.OrgnlUETR != r.OrgnlUETR || c.ID != "20261128NXCA29100000001DIPSSGSGXXXX" {
		t.Fatalf("%+v", c)
	}
	p := read008(t)
	if p.LocalInstrument != "" && p.LocalInstrument != "INST" {
		t.Fatal(p.LocalInstrument)
	}
}

func TestCamt054(t *testing.T) {
	day := time.Date(2026, 11, 27, 0, 0, 0, 0, time.FixedZone("SGT", 8*3600))
	e := Entry{Amount: "98.50", Currency: "EUR", Status: "ACCC", BookedAt: now, MsgID: "20261128NXPS08100000001SIPSDEFFXXXX",
		EndToEndID: "E2E-20261128-0001", UETR: "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", InstdAmount: "100.00", InstdCurrency: "EUR",
		SourceCurrency: "EUR", TargetCurrency: "SGD", Rate: "1.37740000",
		SourcePSPFee:  Charge{Amount: "1.50", Currency: "EUR", Agent: Agent{BIC: "SRCPDEFFXXX"}},
		DestPSPFee:    Charge{Amount: "0.67", Currency: "SGD", Agent: Agent{BIC: "DSTPSGSGXXX"}},
		DebtorAccount: Account{IBAN: "DE89370400440532013000"}, CreditorAccount: Account{Other: "1234567890"}}
	x, err := BuildCamt054(Report{MsgID: "20261128NXCA54100000001NXGWDEFFXXXX", NotificationID: "NXRECON-SIPSDEFF-20261127", Now: now,
		From: day, To: day.Add(24*time.Hour - time.Millisecond), Account: "SIPSDEFFXXX", Entries: []Entry{e, e}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(x), "<Sum>197</Sum>") || !strings.Contains(string(x), "<FrDtTm>2026-11-26T16:00:00.000Z</FrDtTm>") {
		t.Fatalf("%s", x)
	}
	empty, err := BuildCamt054(Report{MsgID: "20261128NXCA54100000002NXGWDEFFXXXX", NotificationID: "NXRECON-SIPSDEFF-20261127", Now: now,
		From: day, To: day.Add(24*time.Hour - time.Millisecond), Account: "SIPSDEFFXXX"})
	if err != nil || !strings.Contains(string(empty), "<NbOfNtries>0</NbOfNtries>") {
		t.Fatalf("%v %s", err, empty)
	}
}
