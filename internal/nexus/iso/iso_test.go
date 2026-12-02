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

var now = time.Date(2026, 11, 28, 9, 30, 2, 0, time.UTC)

func read008(t *testing.T) Pacs008 {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "contracts", "samples", "pacs.008.001.13_inbound.xml"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := xsd.Validate(xsd.Pacs008In, b)
	if err != nil {
		t.Fatal(err)
	}
	return ReadPacs008(root)
}

func TestReadPacs008(t *testing.T) {
	p := read008(t)
	if p.UETR != "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c" || p.Amount != "98.50" || p.Currency != "EUR" ||
		p.Rate != "1.37740000" || len(p.Charges) != 2 || p.Charges[1].Amount != "0.67" || p.IntrmyAgt2.BIC != "DSTSSGSGXXX" ||
		p.IntrmyAgt1Acct.Other != "FXPEUR0001" || p.CdtrAgt.BIC != "DSTPSGSGXXX" || p.High() {
		t.Fatalf("%+v", p)
	}
}

func TestDestinationTransform(t *testing.T) {
	p := read008(t)
	out, err := p.Destination(Transform{Now: now, MsgID: "20261128NXPS08100000001NXGWSGSGXXXX", DestClrSys: "FST",
		DestAmount: "135.67", DestCurrency: "SGD", QuoteID: p.QuoteID, QuoteIssued: now.Add(-time.Minute),
		FXAgent: Agent{BIC: "FXPRGB2LXXX"}, SourceSAP: Agent{BIC: "SRCSDEFFXXX"}, SourceAcct: Account{Other: "FXPEUR0001"},
		DestSAP: Agent{BIC: "DSTSSGSGXXX"}, DestAcct: Account{Other: "FXPSGD0001"}})
	if err != nil {
		t.Fatal(err)
	}
	root, err := xsd.Validate(xsd.Pacs008Out, out)
	if err != nil {
		t.Fatal(err)
	}
	d := ReadPacs008(root)
	if d.Amount != "135.67" || d.Currency != "SGD" || d.ClrSys != "FST" || d.InstgAgt.BIC != "DSTSSGSGXXX" ||
		d.InstdAgt.BIC != "DSTPSGSGXXX" || d.UETR != p.UETR || d.MsgID == p.MsgID {
		t.Fatalf("%+v", d)
	}
	tx := root.Find("FIToFICstmrCdtTrf/CdtTrfTxInf")
	if tx.Child("IntrmyAgt1") != nil || tx.Value("PrvsInstgAgt1/FinInstnId/BICFI") != "SRCSDEFFXXX" ||
		tx.Value("PrvsInstgAgt1Acct/Id/Othr/Id") != "FXPEUR0001" || tx.Value("AgrdRate/QtnDtTm") == "" {
		t.Fatal(string(out))
	}
	// The source message is untouched.
	if p.Root.Find("FIToFICstmrCdtTrf/CdtTrfTxInf/IntrmyAgt1") == nil {
		t.Fatal("source tree modified")
	}
}

func TestBuilders(t *testing.T) {
	gw, src := Agent{BIC: "NXGWSGSGXXX"}, Agent{BIC: "SRCPDEFFXXX"}
	ok, err := BuildPacs002(StatusReport{MsgID: "20261128NXPS02100000001NXGWDEFFXXXX", Now: now,
		OrgnlMsgID: "20261128NXPS08100000001SIPSDEFFXXXX", OrgnlEndToEndID: "E2E-20261128-0001",
		UETR: "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", Status: "ACCC", SettleDate: "2026-11-28", InstgAgt: gw, InstdAgt: src})
	if err != nil || !strings.Contains(string(ok), "<TxSts>ACCC</TxSts>") {
		t.Fatal(err)
	}
	rj, err := BuildPacs002(StatusReport{MsgID: "20261128NXPS02100000002NXGWDEFFXXXX", Now: now,
		OrgnlMsgID: "20261128NXPS08100000001SIPSDEFFXXXX", OrgnlEndToEndID: "E2E-20261128-0001",
		UETR: "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", Status: "RJCT", Reason: "AB05", SettleDate: "2026-11-28", InstgAgt: gw, InstdAgt: src})
	if err != nil || strings.Contains(string(rj), "FctvIntrBkSttlmDt") || !strings.Contains(string(rj), "AB05") {
		t.Fatalf("%v\n%s", err, rj)
	}
	if _, err := BuildCamt056(Cancellation{ID: "20261128NXCA56100000001NXGWSGSGXXXX", Now: now, Assignor: gw,
		Assignee: Agent{BIC: "DIPSSGSGXXX"}, OrgnlMsgID: "20261128NXPS08100000001NXGWSGSGXXXX", OrgnlCreDtTm: "2026-11-28T09:30:01.000Z", EndToEndID: "E2E-20261128-0001",
		UETR: "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", Amount: "135.67", Currency: "SGD", SettleDate: "2026-11-28", Reason: "DS24"}); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildAdmi002(Reject{Ref: "20261128NXPS02100000001DIPSSGSGXXXX", Reason: "AG09", Now: now,
		Description: "no outstanding pacs.008 for this UETR"}); err != nil {
		t.Fatal(err)
	}
	// A builder refuses to produce an invalid message.
	if _, err := BuildPacs002(StatusReport{MsgID: "bad", Now: now}); err == nil {
		t.Fatal("invalid pacs.002 built")
	}
}
