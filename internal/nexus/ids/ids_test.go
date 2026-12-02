// SPDX-License-Identifier: Apache-2.0

package ids

import (
	"testing"
	"time"
)

func TestMessageIDs(t *testing.T) {
	now := time.Date(2026, 11, 28, 9, 30, 0, 0, time.UTC)
	id, err := NewMessageID(now, TypePacs008, '1', "NXGWSGSGXXX", "tx1")
	if err != nil || len(id) != 35 {
		t.Fatal(id, err)
	}
	again, _ := NewMessageID(now, TypePacs008, '1', "NXGWSGSGXXX", "tx1")
	other, _ := NewMessageID(now, TypePacs008, '1', "NXGWSGSGXXX", "tx2")
	if id != again || id == other {
		t.Fatal("sequence must be deterministic and seed-dependent")
	}
	p, err := ParseMessageID("20261128NXPS08100000001SIPSDEFFXXXX")
	if err != nil || p.Sender != "SIPSDEFFXXX" || p.Type != "PS08" || !p.DateAcceptable(now) || p.DateAcceptable(now.AddDate(0, 0, 2)) {
		t.Fatal(p, err)
	}
	if _, err := ParseMessageID("20261128NXPS08100000001SIPSDEFFXXX"); err == nil {
		t.Fatal("34 characters accepted")
	}
}

func TestUUIDsAndTime(t *testing.T) {
	u := UUIDFromSeed("tx", "0")
	if !ValidUUID(u) || u == UUIDFromSeed("tx", "1") || u != UUIDFromSeed("tx", "0") {
		t.Fatal(u)
	}
	ts, err := ParseTime("2026-11-28T09:30:00.123Z")
	if err != nil || Time(ts) != "2026-11-28T09:30:00.123Z" {
		t.Fatal(ts, err)
	}
	if _, err := ParseTime("2026-11-28T15:00:00.000+05:30"); err == nil {
		t.Fatal("offset accepted")
	}
}
