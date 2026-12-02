// SPDX-License-Identifier: Apache-2.0

// Package ids builds and checks Nexus identifiers: the 35-character Message ID, UETRs and
// quote IDs (UUID v4), and UTC millisecond timestamps. Chaincode needs identifiers that every
// endorsing peer computes identically, so IDs can be derived from a seed (the transaction ID).
package ids

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
)

var (
	msgIDFormat = regexp.MustCompile(`^(\d{8})NX([A-Z0-9]{4})([123])([A-Z0-9]{8})([A-Z0-9]{11})X$`)
	uuidV4      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	senderID    = regexp.MustCompile(`^[A-Z0-9]{11}$`)
)

// Message types used in the Message ID.
const (
	TypePacs008 = "PS08"
	TypePacs002 = "PS02"
	TypePacs028 = "PS28"
	TypeAcmt023 = "AC23"
	TypeAcmt024 = "AC24"
	TypeCamt054 = "CA54"
	TypeCamt056 = "CA56"
	TypeCamt029 = "CA29"
)

// MessageID is YYYYMMDD + NX + type + purpose + sequence(8) + sender(11) + X.
type MessageID struct {
	Date     time.Time
	Type     string
	Purpose  byte // '1' default and proxy, '2' account verification
	Sequence string
	Sender   string
}

func (m MessageID) String() string {
	return m.Date.UTC().Format("20060102") + "NX" + m.Type + string(m.Purpose) + m.Sequence + m.Sender + "X"
}

// ParseMessageID checks the format and returns the parts.
func ParseMessageID(s string) (MessageID, error) {
	p := msgIDFormat.FindStringSubmatch(s)
	if p == nil {
		return MessageID{}, fmt.Errorf("message ID %q does not have the Nexus format", s)
	}
	d, err := time.Parse("20060102", p[1])
	if err != nil {
		return MessageID{}, fmt.Errorf("message ID %q: bad date", s)
	}
	return MessageID{Date: d, Type: p[2], Purpose: p[3][0], Sequence: p[4], Sender: p[5]}, nil
}

// DateAcceptable: the Message ID date must be today or yesterday (UTC).
func (m MessageID) DateAcceptable(now time.Time) bool {
	today := now.UTC().Format("20060102")
	yesterday := now.UTC().AddDate(0, 0, -1).Format("20060102")
	d := m.Date.Format("20060102")
	return d == today || d == yesterday
}

// NewMessageID builds a Message ID for sender, with an 8-character sequence derived from seed
// (deterministic: the same seed always gives the same ID).
func NewMessageID(now time.Time, typ string, purpose byte, sender string, seed ...string) (string, error) {
	if !senderID.MatchString(sender) {
		return "", fmt.Errorf("sender ID %q must be 11 upper-case letters or digits", sender)
	}
	return MessageID{Date: now, Type: typ, Purpose: purpose, Sequence: Sequence(seed...), Sender: sender}.String(), nil
}

// Sequence is an 8-character [A-Z0-9] value derived from the seed.
func Sequence(seed ...string) string {
	h := sha256.Sum256([]byte(strings.Join(seed, "\x00")))
	s := strings.ToUpper(new(big.Int).SetBytes(h[:]).Text(36))
	for len(s) < 8 {
		s = "0" + s
	}
	return s[:8]
}

// ValidUUID reports whether s is a lower-case UUID v4 (UETR, quote ID).
func ValidUUID(s string) bool { return uuidV4.MatchString(s) }

// UUIDFromSeed derives a UUID v4 from a seed (deterministic; for chaincode).
func UUIDFromSeed(seed ...string) string {
	h := sha256.Sum256([]byte(strings.Join(seed, "\x00")))
	b := h[:16]
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	x := hex.EncodeToString(b)
	return x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}

// Time formats a timestamp as Nexus requires: UTC, milliseconds, trailing Z.
func Time(t time.Time) string {
	return t.UTC().Truncate(time.Millisecond).Format("2006-01-02T15:04:05.000Z")
}

// ParseTime reads a Nexus timestamp (Z or no suffix, up to 3 fraction digits; offsets refused).
func ParseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if strings.ContainsAny(s[min(len(s), 19):], "+-") {
		return time.Time{}, fmt.Errorf("timestamp %q must be UTC", s)
	}
	t, err := time.Parse("2006-01-02T15:04:05.999999999", strings.TrimSuffix(s, "Z"))
	if err != nil {
		return time.Time{}, fmt.Errorf("timestamp %q: %v", s, err)
	}
	return t.UTC(), nil
}
