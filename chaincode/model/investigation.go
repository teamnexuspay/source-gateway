// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// Investigation timers (spec 11.4.4, "Nexus → Destination IPSO"). Values are the spec's examples.
const (
	InvestigationStart  = 4 * time.Minute // no final pacs.002 within 4 minutes: first pacs.028
	InvestigationRepeat = 6 * time.Hour   // then every 6 hours
	InvestigationMax    = 30 * time.Hour  // up to 30 hours
	SilenceTicket       = 1 * time.Hour   // no answer at all after 1 hour: Service Desk ticket
	PendingTicket       = 24 * time.Hour  // still PDNG after 24 hours: Service Desk ticket
)

func investigateKey(c *Ctx, t time.Time, uetr string) string {
	return c.key("invest", fmt.Sprintf("%016d", t.UnixMilli()), uetr)
}

func splitIndex(key, prefix string) (string, time.Time, error) {
	parts := strings.Split(strings.Trim(key, "\x00"), "\x00")
	if len(parts) == 4 && parts[0] == prefix && parts[1] == "demo" {
		parts = append(parts[:1], parts[2:]...)
	}
	if len(parts) != 3 || parts[0] != prefix {
		return "", time.Time{}, errBadKey
	}
	ms, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", time.Time{}, errBadKey
	}
	return parts[2], time.UnixMilli(ms).UTC(), nil
}

// investigate runs one investigation step for a payment that has no final status yet: a
// pacs.028 to the Destination IPS when one is due, tickets when the thresholds pass, and the
// next step's time.
func (c *Ctx) investigate(ev *Event, uetr string) error {
	var pay Payment
	ok, err := c.get(c.key("payment", uetr), &pay)
	if err != nil || !ok || pay.Status.Final() {
		return err
	}
	age := c.Now.Sub(pay.ReceivedAt)
	sendAt := func(n int) time.Duration { return InvestigationStart + time.Duration(n)*InvestigationRepeat }
	if pay.StatusRequests < 1+int((InvestigationMax-InvestigationStart)/InvestigationRepeat) && age >= sendAt(pay.StatusRequests) {
		dst, err := GetCountry(c, pay.DestinationCountry)
		if err != nil {
			return err
		}
		id, err := ids.NewMessageID(c.Now, ids.TypePacs028, '1', dst.GatewayID, c.TxID, "pacs.028", uetr)
		if err != nil {
			return err
		}
		x, err := iso.BuildPacs028(iso.StatusRequest{MsgID: id, Now: c.Now, UETR: uetr, EndToEndID: pay.EndToEndID,
			InstrID: pay.InstrID, TxID: pay.TxID})
		if err != nil {
			return err
		}
		if err := c.out(ev, pay.DestinationIPS, "destination", "pacs.028", id, uetr, x); err != nil {
			return err
		}
		pay.StatusRequests++
		pay.History = append(pay.History, Step{Status: "STATUS_REQUESTED", At: c.Now, MsgID: id, Hash: hash(x)})
	}
	ticket := func(reason string) error {
		for _, t := range pay.Tickets {
			if t == reason {
				return nil
			}
		}
		pay.Tickets = append(pay.Tickets, reason)
		t := Ticket{UETR: uetr, For: pay.DestinationIPS, Reason: reason, At: c.Now}
		ev.Tickets = append(ev.Tickets, t)
		return c.put(c.key("ticket", uetr, reason), t)
	}
	if pay.Status == Forwarded && age >= SilenceTicket {
		if err := ticket("NO_RESPONSE"); err != nil {
			return err
		}
	}
	if pay.Status == Pending && age >= PendingTicket {
		if err := ticket("STILL_PENDING"); err != nil {
			return err
		}
	}
	// Next step: the next pacs.028 or the next ticket threshold, whichever is first.
	var next time.Duration = -1
	consider := func(d time.Duration) {
		if d > age && (next < 0 || d < next) {
			next = d
		}
	}
	if n := sendAt(pay.StatusRequests); n <= InvestigationMax {
		consider(n)
	}
	if !has(pay.Tickets, "NO_RESPONSE") {
		consider(SilenceTicket)
	}
	if !has(pay.Tickets, "STILL_PENDING") {
		consider(PendingTicket)
	}
	pay.InvestigateAt = time.Time{}
	if next >= 0 {
		pay.InvestigateAt = pay.ReceivedAt.Add(next)
		if err := c.S.PutState(investigateKey(c, pay.InvestigateAt, uetr), []byte{1}); err != nil {
			return err
		}
	}
	return c.put(c.key("payment", uetr), pay)
}

func has(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// RequestStatus answers the Source IPS's pacs.028 (transient field "pacs028") from the ledger:
// a pacs.002 with the payment's current status (PDNG while it is open).
func RequestStatus(c *Ctx) (Result, error) {
	src, ok, err := c.countryOfIPS(c.Caller)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, fmt.Errorf("%w: %s is not an IPS operator", ErrForbidden, c.Caller)
	}
	data := c.Transient[transientPacs028]
	root, err := xsd.Validate(xsd.Pacs028In, data)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	r := iso.ReadPacs028(root)
	ev := &Event{Type: "status.requested", TxID: c.TxID, Demo: c.Demo}
	technical := func(reason, desc string) (Result, error) {
		x, err := iso.BuildAdmi002(iso.Reject{Ref: r.MsgID, Reason: reason, Now: c.Now, Description: desc})
		if err != nil {
			return Result{}, err
		}
		if err := c.out(ev, src.IPSMSP, "source", "admi.002", "admi002-"+ids.Sequence(c.TxID, "admi.002"), r.OrgnlUETR, x); err != nil {
			return Result{}, err
		}
		return Result{UETR: r.OrgnlUETR, Status: statusTechnical, Reason: reason, Event: ev}, nil
	}
	mid, err := ids.ParseMessageID(r.MsgID)
	if err != nil || mid.Type != ids.TypePacs028 || !mid.DateAcceptable(c.Now) {
		return technical("FF02", "GrpHdr/MsgId must be today's or yesterday's UTC date and type PS28")
	}
	if src.IPSAgent.BIC != "" && mid.Sender != src.IPSAgent.BIC {
		return technical("FF02", "GrpHdr/MsgId sender must be the BIC-11 of the sending IPS")
	}
	if b, err := c.S.GetState(c.key("msgid", mid.Sender, r.MsgID)); err != nil {
		return Result{}, err
	} else if b != nil {
		return technical("FF02", "GrpHdr/MsgId was already used")
	}
	var pay Payment
	found, err := c.get(c.key("payment", r.OrgnlUETR), &pay)
	if err != nil {
		return Result{}, err
	}
	if !found || pay.SourceIPS != c.Caller {
		return technical("AG09", "Correlation: OrgnlUETR matches no payment from this IPS")
	}
	if err := c.S.PutState(c.key("msgid", mid.Sender, r.MsgID), []byte(pay.UETR)); err != nil {
		return Result{}, err
	}
	sts, reason := "PDNG", ""
	switch pay.Status {
	case Accepted:
		sts = "ACCC"
	case Rejected, TimedOut:
		sts, reason = "RJCT", pay.Reason
	case Blocked:
		sts, reason = "BLCK", pay.Reason
	}
	id, err := ids.NewMessageID(c.Now, ids.TypePacs002, '1', src.GatewayID, c.TxID, "pacs.002", "status")
	if err != nil {
		return Result{}, err
	}
	settle := ""
	if sts == "ACCC" {
		settle = pay.SettleDate
	}
	x, err := iso.BuildPacs002(iso.StatusReport{MsgID: id, Now: c.Now, OrgnlMsgID: pay.SourceMsgID, OrgnlCreDtTm: pay.SourceCreDtTm,
		OrgnlInstrID: pay.InstrID, OrgnlEndToEndID: pay.EndToEndID, OrgnlTxID: pay.TxID, UETR: pay.UETR, Status: sts,
		Reason: reason, SettleDate: settle, InstgAgt: gatewayAgent(src), InstdAgt: pay.SourcePSP})
	if err != nil {
		return Result{}, err
	}
	if err := c.out(ev, src.IPSMSP, "source", "pacs.002", id, pay.UETR, x); err != nil {
		return Result{}, err
	}
	return Result{UETR: pay.UETR, Status: sts, Reason: reason, Event: ev}, nil
}

// RecordResolution takes the Destination IPS's camt.029 (transient field "camt029") answering
// the camt.056 Nexus sent when a HIGH payment timed out. CNCL confirms the cancellation; RJCR
// means the destination did not cancel (the Recipient may have been credited), which opens a
// Service Desk ticket so the IPSOs settle it bilaterally.
func RecordResolution(c *Ctx) (Result, error) {
	dst, ok, err := c.countryOfIPS(c.Caller)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, fmt.Errorf("%w: %s is not an IPS operator", ErrForbidden, c.Caller)
	}
	data := c.Transient[transientCamt029]
	root, err := xsd.Validate(xsd.Camt029In, data)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	r := iso.ReadCamt029(root)
	ev := &Event{Type: "cancellation.resolved", TxID: c.TxID, Demo: c.Demo}
	technical := func(reason, desc string) (Result, error) {
		x, err := iso.BuildAdmi002(iso.Reject{Ref: r.ID, Reason: reason, Now: c.Now, Description: desc})
		if err != nil {
			return Result{}, err
		}
		if err := c.out(ev, dst.IPSMSP, "destination", "admi.002", "admi002-"+ids.Sequence(c.TxID, "admi.002"), r.OrgnlUETR, x); err != nil {
			return Result{}, err
		}
		return Result{UETR: r.OrgnlUETR, Status: statusTechnical, Reason: reason, Event: ev}, nil
	}
	mid, err := ids.ParseMessageID(r.ID)
	if err != nil || mid.Type != ids.TypeCamt029 || !mid.DateAcceptable(c.Now) {
		return technical("FF02", "Assgnmt/Id must be today's or yesterday's UTC date and type CA29")
	}
	if dst.IPSAgent.BIC != "" && mid.Sender != dst.IPSAgent.BIC {
		return technical("FF02", "Assgnmt/Id sender must be the BIC-11 of the sending IPS")
	}
	if b, err := c.S.GetState(c.key("msgid", mid.Sender, r.ID)); err != nil {
		return Result{}, err
	} else if b != nil {
		return technical("FF02", "Assgnmt/Id was already used")
	}
	var pay Payment
	found, err := c.get(c.key("payment", r.OrgnlUETR), &pay)
	if err != nil {
		return Result{}, err
	}
	if !found || pay.DestinationIPS != c.Caller || pay.Status != TimedOut || pay.Cancellation == "CNCL" || pay.Cancellation == "RJCR" {
		return technical("AG09", "Correlation: OrgnlUETR matches no open cancellation request to this IPS")
	}
	switch r.Confirmation {
	case "CNCL", "RJCR", "PDCR":
	default:
		return technical("FF02", "Sts/Conf must be CNCL, RJCR or PDCR")
	}
	if err := c.S.PutState(c.key("msgid", mid.Sender, r.ID), []byte(pay.UETR)); err != nil {
		return Result{}, err
	}
	if err := c.keepIn(dst.IPSMSP, r.ID, data); err != nil {
		return Result{}, err
	}
	pay.Cancellation = r.Confirmation
	pay.History = append(pay.History, Step{Status: Status("CANCELLATION_" + r.Confirmation), At: c.Now, MsgID: r.ID, Hash: hash(data)})
	if r.Confirmation == "RJCR" {
		t := Ticket{UETR: pay.UETR, For: pay.DestinationIPS, Reason: "CANCELLATION_REFUSED", At: c.Now}
		pay.Tickets = append(pay.Tickets, t.Reason)
		ev.Tickets = append(ev.Tickets, t)
		if err := c.put(c.key("ticket", pay.UETR, t.Reason), t); err != nil {
			return Result{}, err
		}
	}
	if err := c.put(c.key("payment", pay.UETR), pay); err != nil {
		return Result{}, err
	}
	return Result{UETR: pay.UETR, Status: r.Confirmation, Event: ev}, nil
}

// linkReturn links a return (LclInstrm RTR with "NexusOrgnlUETR:<uetr>") to the original
// payment when it is an accepted payment in the opposite direction; otherwise the reference is
// kept on the return only. A return is never rejected for its reference: the reference is
// optional ("ideally", spec 11.4.4).
func (c *Ctx) linkReturn(p iso.Pacs008, pay *Payment, src, dst Country) error {
	if p.LocalInstrument != "RTR" || p.OriginalUETR == "" {
		return nil
	}
	var orig Payment
	ok, err := c.get(c.key("payment", p.OriginalUETR), &orig)
	if err != nil {
		return err
	}
	if !ok || orig.Status != Accepted || orig.SourceCountry != dst.Code || orig.DestinationCountry != src.Code {
		pay.History = append(pay.History, Step{Status: "RETURN_REFERENCE_UNMATCHED", At: c.Now, Reason: p.OriginalUETR})
		return nil
	}
	pay.ReturnOf = orig.UETR
	orig.Returns = append(orig.Returns, pay.UETR)
	return c.put(c.key("payment", orig.UETR), orig)
}

// ReturnTrace is a payment with its returns (or a return with its original), for one query
// showing both legs and the FX difference (spec 11.4.4, NexusPay note).
type ReturnTrace struct {
	Payment  Payment   `json:"payment"`
	Original *Payment  `json:"original,omitempty"`
	Returns  []Payment `json:"returns,omitempty"`
}

// GetReturnTrace returns a payment with its linked original or returns (parties and hub).
func GetReturnTrace(c *Ctx, uetr string) (ReturnTrace, error) {
	p, err := GetPayment(c, uetr)
	if err != nil {
		return ReturnTrace{}, err
	}
	t := ReturnTrace{Payment: p}
	if p.ReturnOf != "" {
		var o Payment
		if ok, err := c.get(c.key("payment", p.ReturnOf), &o); err != nil {
			return t, err
		} else if ok {
			t.Original = &o
		}
	}
	for _, r := range p.Returns {
		var x Payment
		if ok, err := c.get(c.key("payment", r), &x); err != nil {
			return t, err
		} else if ok {
			t.Returns = append(t.Returns, x)
		}
	}
	return t, nil
}

// ListTickets returns the Service Desk tickets: all of them to the hub, an IPS's own to it.
func ListTickets(c *Ctx) ([]Ticket, error) {
	prefix := []string(nil)
	if c.Demo {
		prefix = []string{"demo"}
	}
	kvs, err := c.S.ByPartialKey("ticket", prefix, 0)
	if err != nil {
		return nil, err
	}
	out := []Ticket{}
	for _, kv := range kvs {
		var t Ticket
		if err := jsonUnmarshal(kv.Value, &t); err != nil {
			return nil, err
		}
		if c.isHub() || t.For == c.Caller {
			out = append(out, t)
		}
	}
	return out, nil
}
