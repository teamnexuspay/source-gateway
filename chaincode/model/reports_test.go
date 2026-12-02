// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

func TestTransactionsAndReports(t *testing.T) {
	w := setup(t)
	r, _ := w.submit(time.Second, w.pacs008())
	destMsg := iso.ReadPacs008(w.outbound(sgIPS, only(t, r.Event, "pacs.008", sgIPS), xsd.Pacs008Out)).MsgID
	w.status(5*time.Second, destMsg)
	// A rejected one the same day (BE19).
	w.submit(6*time.Second, w.pacs008("20261128NXPS08100000001SIPSDEFFXXXX", "20261128NXPS08100000002SIPSDEFFXXXX",
		uetr1, "6f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", "<ChrgBr>DEBT</ChrgBr>", "<ChrgBr>SHAR</ChrgBr>"))
	day := NexusDay(t0) // 2026-11-28 17:30 SGT
	for msp, want := range map[string]int{deIPS: 2, sgIPS: 1, fxpMSP: 1, hubMSP: 2, "OtherMSP": 0} {
		got, err := ListTransactions(w.as(msp, 0, nil), day, day)
		w.must(err)
		if len(got) != want {
			t.Fatalf("%s sees %d, want %d", msp, len(got), want)
		}
	}
	if _, err := ListTransactions(w.as(hubMSP, 0, nil), "20261001", "20261128"); !errors.Is(err, ErrInvalid) {
		t.Fatal("range too wide accepted")
	}
	// The day is not over yet.
	if _, err := CloseDay(w.as(hubMSP, time.Hour, nil), CloseDayInput{Day: day, Participant: deIPS}); err == nil || !strings.Contains(err.Error(), "BE902") {
		t.Fatal(err)
	}
	after := 10 * time.Hour // past 23:59:59.999 SGT
	m, err := CloseDay(w.as(hubMSP, after, nil), CloseDayInput{Day: day, Participant: deIPS})
	w.must(err)
	if m.CloseVersion != 1 || m.TotalRecords != 2 || m.Totals["ACCC"] != 1 || m.Totals["RJCT"] != 1 || m.Totals["PDNG"] != 0 ||
		!strings.HasPrefix(m.Files[0].Name, "NEXUS_CAMT054_SIPSDEFFXXX_"+day+"_v1") {
		t.Fatalf("%+v", m)
	}
	f, err := GetReportFile(w.as(deIPS, 0, nil), m.Files[0].Name)
	w.must(err)
	root, err := xsd.Validate(xsd.Camt054Out, f)
	w.must(err)
	if root.Value("BkToCstmrDbtCdtNtfctn/Ntfctn/TxsSummry/TtlDbtNtries/NbOfNtries") != "2" || !strings.Contains(string(f), "<IBAN>DE89370400440532013000</IBAN>") {
		t.Fatalf("%s", f)
	}
	if _, err := GetReportFile(w.as(sgIPS, 0, nil), m.Files[0].Name); !errors.Is(err, ErrNotFound) {
		t.Fatal("another IPS read the report")
	}
	// Closing again without changes keeps version 1; the destination and the FXP get their own.
	again, err := CloseDay(w.as(hubMSP, after+time.Minute, nil), CloseDayInput{Day: day, Participant: deIPS})
	w.must(err)
	if again.CloseVersion != 1 {
		t.Fatalf("%+v", again)
	}
	md, err := CloseDay(w.as(hubMSP, after, nil), CloseDayInput{Day: day, Participant: sgIPS})
	w.must(err)
	fd, _ := GetReportFile(w.as(sgIPS, 0, nil), md.Files[0].Name)
	if md.TotalRecords != 1 || !strings.Contains(string(fd), "<CdtDbtInd>CRDT</CdtDbtInd>") || !strings.Contains(string(fd), `<Amt Ccy="SGD">135.67</Amt>`) {
		t.Fatalf("%+v %s", md, fd)
	}
	mf, err := CloseDay(w.as(hubMSP, after, nil), CloseDayInput{Day: day, Participant: fxpMSP})
	w.must(err)
	if mf.ReportType != "FXPTXN" || mf.TotalRecords != 1 || mf.Totals["ACCC"] != 1 || len(mf.Totals) != 1 {
		t.Fatalf("%+v", mf)
	}
	if got, err := GetManifest(w.as(deIPS, 0, nil), "CAMT054", deIPS, day); err != nil || got.CloseVersion != 1 {
		t.Fatal(err)
	}
	if _, err := GetManifest(w.as(sgIPS, 0, nil), "CAMT054", deIPS, day); !errors.Is(err, ErrForbidden) {
		t.Fatal("foreign manifest")
	}
	if _, err := GetManifest(w.as(deIPS, 0, nil), "CAMT054", deIPS, "20261101"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestServiceRequests(t *testing.T) {
	w := setup(t)
	req := ServiceRequest{IdempotencyKey: "8f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", Category: "PARTICIPANT_SUPPORT_AND_REQUESTS",
		RequestCode: "PAYMENT_RECALL", PayloadVersion: "1.0", Recipient: Recipient{Type: "IPSO", IPSOID: "DIPSSGSGXXX.SGD"},
		Subject: "Recall of duplicate payment", Description: "Sent twice by the Source PSP.", Payload: json.RawMessage(`{"uetr":"` + uetr1 + `"}`)}
	rc, err := SubmitServiceRequest(w.as(deIPS, 0, nil), req)
	w.must(err)
	again, err := SubmitServiceRequest(w.as(deIPS, time.Second, nil), req)
	w.must(err)
	if again.RequestID != rc.RequestID || rc.Status != "ACCEPTED" {
		t.Fatal("replay gave a new receipt")
	}
	req.Subject = "changed"
	if _, err := SubmitServiceRequest(w.as(deIPS, 0, nil), req); !errors.Is(err, ErrConflict) {
		t.Fatal("BE912 expected")
	}
	bad := req
	bad.IdempotencyKey, bad.Payload = "9f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", json.RawMessage(`{}`)
	if _, err := SubmitServiceRequest(w.as(deIPS, 0, nil), bad); !errors.Is(err, ErrInvalid) {
		t.Fatal("recall without UETR")
	}
	fx := req
	fx.IdempotencyKey = "af2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c"
	if _, err := SubmitServiceRequest(w.as(fxpMSP, 0, nil), fx); !errors.Is(err, ErrForbidden) {
		t.Fatal("FXP addressed an IPSO")
	}
}
