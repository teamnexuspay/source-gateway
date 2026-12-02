// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDemoLedgerRecordsAreIsolatedFromLiveRecords(t *testing.T) {
	s := newMem()
	live := &Ctx{S: s, Caller: hubMSP, Now: t0}
	if _, err := Configure(live); err != nil {
		t.Fatal(err)
	}
	livePay := Payment{UETR: uetr1}
	if err := live.put(live.key("payment", uetr1), livePay); err != nil {
		t.Fatal(err)
	}
	demo := &Ctx{S: s, Caller: hubMSP, Now: t0, Demo: true}
	demoPay := Payment{UETR: uetr1, Demo: true}
	if err := demo.put(demo.key("payment", uetr1), demoPay); err != nil {
		t.Fatal(err)
	}
	liveQuote := Quote{QuoteID: "shared-id"}
	demoQuote := Quote{QuoteID: "shared-id", Demo: true}
	if err := live.put(live.key("quote", liveQuote.QuoteID), liveQuote); err != nil {
		t.Fatal(err)
	}
	if err := demo.put(demo.key("quote", demoQuote.QuoteID), demoQuote); err != nil {
		t.Fatal(err)
	}
	liveLookup := Lookup{ID: "shared-id"}
	demoLookup := Lookup{ID: "shared-id", Demo: true}
	if err := live.put(live.key("lookup", liveLookup.ID), liveLookup); err != nil {
		t.Fatal(err)
	}
	if err := demo.put(demo.key("lookup", demoLookup.ID), demoLookup); err != nil {
		t.Fatal(err)
	}

	gotLive, err := GetPayment(live, uetr1)
	if err != nil {
		t.Fatal(err)
	}
	gotDemo, err := GetPayment(demo, uetr1)
	if err != nil {
		t.Fatal(err)
	}
	if gotLive.Demo || !gotDemo.Demo {
		t.Fatalf("mode mix-up: live=%+v demo=%+v", gotLive, gotDemo)
	}
	gotLiveQuote, err := GetQuote(live, "shared-id")
	if err != nil {
		t.Fatal(err)
	}
	gotDemoQuote, err := GetQuote(demo, "shared-id")
	if err != nil {
		t.Fatal(err)
	}
	if gotLiveQuote.Demo || !gotDemoQuote.Demo {
		t.Fatalf("quote mode mix-up: live=%+v demo=%+v", gotLiveQuote, gotDemoQuote)
	}
	gotLiveLookup, err := GetLookup(live, "shared-id")
	if err != nil {
		t.Fatal(err)
	}
	gotDemoLookup, err := GetLookup(demo, "shared-id")
	if err != nil {
		t.Fatal(err)
	}
	if gotLiveLookup.Demo || !gotDemoLookup.Demo {
		t.Fatalf("lookup mode mix-up: live=%+v demo=%+v", gotLiveLookup, gotDemoLookup)
	}

	var oldPayment Payment
	if err := json.Unmarshal([]byte(`{"uetr":"`+uetr1+`"}`), &oldPayment); err != nil {
		t.Fatal(err)
	}
	if oldPayment.Demo {
		t.Fatal("an existing record without demo must be treated as live")
	}
}

func TestDemoIndexesAreSeparateAndTransientModeIsValidated(t *testing.T) {
	s := newMem()
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	live := &Ctx{S: s, Now: at}
	demo := &Ctx{S: s, Now: at, Demo: true}
	if err := s.PutState(dayKey(live, at, uetr1), []byte{1}); err != nil {
		t.Fatal(err)
	}

	if err := s.PutState(dayKey(demo, at, uetr1), []byte{1}); err != nil {
		t.Fatal(err)
	}
	liveRows, err := s.ByPartialKey("pday", []string{NexusDay(at)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	demoRows, err := s.ByPartialKey("pday", []string{"demo", NexusDay(at)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(liveRows) != 1 || len(demoRows) != 1 {
		t.Fatalf("live index rows=%d, demo index rows=%d", len(liveRows), len(demoRows))
	}
	if got, err := DemoFromTransient(map[string][]byte{"demo": []byte("true")}); err != nil || !got {
		t.Fatalf("DemoFromTransient(true) = %t, %v", got, err)
	}
	if _, err := DemoFromTransient(map[string][]byte{"demo": []byte("yes")}); err == nil {
		t.Fatal("invalid transient demo value was accepted")
	}
}

func TestHubQueriesRetainParticipantVisibility(t *testing.T) {
	s := newMem()
	hub := &Ctx{S: s, Caller: hubMSP, Now: t0}
	if _, err := Configure(hub); err != nil {
		t.Fatal(err)
	}
	day := NexusDay(t0)
	payments := []Payment{
		{UETR: uetr1, ReceivedAt: t0, SourceIPS: "SourceIPSMSP", DestinationIPS: "DestinationIPSMSP"},
		{UETR: "4f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0d", ReceivedAt: t0, SourceIPS: "OtherIPSMSP", DestinationIPS: "DestinationIPSMSP"},
	}
	for _, p := range payments {
		if err := hub.put(hub.key("payment", p.UETR), p); err != nil {
			t.Fatal(err)
		}
		if err := s.PutState(dayKey(hub, p.ReceivedAt, p.UETR), []byte{1}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ListTransactionsForParty(hub, day, day, "SourceIPSMSP")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].UETR != uetr1 {
		t.Fatalf("participant query exposed unexpected payments: %+v", got)
	}
	if _, err := GetPaymentForParty(hub, "4f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0d", "SourceIPSMSP"); err == nil {
		t.Fatal("hub returned a payment to a participant that is not a party")
	}
}
