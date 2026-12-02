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

// Lookup stages.
const (
	AwaitDirectory = "AWAITING_DIRECTORY" // proxy sent to the destination's proxy directory
	AwaitPSP       = "AWAITING_PSP"       // account sent to the Destination PSP for verification
	LookupDone     = "COMPLETED"
)

// Lookup is the public record of a proxy or account resolution (spec 11.2.3): who asked, where
// it went and how it ended. No proxy value, name or account: only a hash of the resolved account.
type Lookup struct {
	ID                 string    `json:"verificationId"`
	Demo               bool      `json:"demo,omitempty"`
	Kind               string    `json:"kind"` // proxy or account
	ProxyType          string    `json:"proxyType,omitempty"`
	SourceCountry      string    `json:"sourceCountry"`
	DestinationCountry string    `json:"destinationCountry"`
	SourceIPS          string    `json:"sourceIps"`
	DestinationIPS     string    `json:"destinationIps"`
	SourcePSP          iso.Agent `json:"sourcePsp"`
	Stage              string    `json:"stage"`
	Verified           bool      `json:"verified"`
	Reason             string    `json:"reason,omitempty"`
	RequestMsgID       string    `json:"requestMsgId"`
	DestMsgID          string    `json:"destinationMsgId,omitempty"` // the acmt.023 now outstanding
	DirectoryMsgID     string    `json:"directoryReportMsgId,omitempty"`
	AccountHash        string    `json:"accountHash,omitempty"` // SHA-256 of the resolved PSP and account
	Created            time.Time `json:"createdDateTime"`
	Deadline           time.Time `json:"deadline"`
	Completed          time.Time `json:"completedDateTime,omitempty"`
}

func lookupDeadlineKey(c *Ctx, t time.Time, id string) string {
	return c.key("ldeadline", fmt.Sprintf("%016d", t.UnixMilli()), id)
}

// SubmitLookup takes the Source IPS's acmt.023 (transient field "acmt023") and sends it to the
// destination's proxy directory (proxy) or the Destination PSP (account, if it verifies
// accounts), or answers at once with a negative acmt.024.
func SubmitLookup(c *Ctx) (Result, error) {
	src, ok, err := c.countryOfIPS(c.Caller)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, fmt.Errorf("%w: %s is not an IPS operator", ErrForbidden, c.Caller)
	}
	data := c.Transient[transientAcmt023]
	root, err := xsd.Validate(xsd.Acmt023In, data)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	r := iso.ReadAcmt023(root)
	ev := &Event{Type: "lookup.submitted", TxID: c.TxID, Demo: c.Demo}
	technical := func(desc string) (Result, error) {
		x, err := iso.BuildAdmi002(iso.Reject{Ref: r.MsgID, Reason: "FF02", Now: c.Now, Description: desc})
		if err != nil {
			return Result{}, err
		}
		if err := c.out(ev, src.IPSMSP, "source", "admi.002", "admi002-"+ids.Sequence(c.TxID, "admi.002"), "", x); err != nil {
			return Result{}, err
		}
		ev.Type = "lookup.rejected"
		return Result{Status: statusTechnical, Reason: "FF02", Event: ev}, nil
	}

	// Format rules (admi.002 FF02).
	mid, err := ids.ParseMessageID(r.MsgID)
	if err != nil || mid.Type != ids.TypeAcmt023 || !mid.DateAcceptable(c.Now) {
		return technical("Assgnmt/MsgId must be today's or yesterday's UTC date and type AC23")
	}
	if src.IPSAgent.BIC != "" && mid.Sender != src.IPSAgent.BIC {
		return technical("Assgnmt/MsgId sender must be the BIC-11 of the sending IPS")
	}
	if b, err := c.S.GetState(c.key("msgid", mid.Sender, r.MsgID)); err != nil {
		return Result{}, err
	} else if b != nil {
		return technical("Assgnmt/MsgId was already used")
	}
	vid := r.VerificationID
	if len(vid) != 35 || (src.IPSAgent.BIC != "" && vid[8:19] != src.IPSAgent.BIC) || (r.Assigner.BIC != "" && vid[19:30] != r.Assigner.BIC) {
		return technical("Vrfctn/Id must be YYYYMMDD + sending IPS BIC-11 + PSP BIC-11 + 5-character sequence")
	}
	if r.Country == "" {
		return technical("Vrfctn/PtyAndAcctId/Agt/FinInstnId/PstlAdr/Ctry (destination country) is required")
	}
	if r.PartyName != "" {
		return technical("Vrfctn/PtyAndAcctId/Pty: name comparison is not supported")
	}
	if !r.Proxy() && r.Account.IBAN == "" && r.Agent.Empty() {
		return technical("Vrfctn/PtyAndAcctId/Agt: a non-IBAN account needs a financial institution identifier")
	}
	if err := c.S.PutState(c.key("msgid", mid.Sender, r.MsgID), []byte(vid)); err != nil {
		return Result{}, err
	}
	if err := c.keepIn(src.IPSMSP, r.MsgID, data); err != nil {
		return Result{}, err
	}

	l := Lookup{ID: vid, Demo: c.Demo, Kind: "account", ProxyType: r.ProxyType, SourceCountry: src.Code, DestinationCountry: r.Country,
		SourceIPS: src.IPSMSP, SourcePSP: r.Assigner, RequestMsgID: r.MsgID, Created: c.Now}
	if r.Proxy() {
		l.Kind = "proxy"
	}
	gateway := src.GatewayID
	negative := func(reason string) (Result, error) {
		if err := c.answer(ev, &l, src, gateway, reason); err != nil {
			return Result{}, err
		}
		return Result{Status: "NEGATIVE", Reason: reason, Event: ev}, nil
	}
	// Duplicates: the original answer stands, no new lookup (spec 11.6.3).
	if b, err := c.S.GetState(c.key("lookup", vid)); err != nil {
		return Result{}, err
	} else if b != nil {
		if err := c.answerOnly(ev, l, src, gateway, "DUPL"); err != nil {
			return Result{}, err
		}
		return Result{Status: "NEGATIVE", Reason: "DUPL", Event: ev}, nil
	}
	if ok, err := c.activePSP(src.Code, r.Assigner); err != nil {
		return Result{}, err
	} else if !ok {
		return negative("RC03")
	}
	dst, err := GetCountry(c, r.Country)
	if err != nil || dst.Code == src.Code {
		return negative("AGNT")
	}
	gateway = dst.GatewayID
	l.DestinationIPS = dst.IPSMSP
	l.Deadline = c.Now.Add(dst.Timeout(false))

	fwd := iso.Forward{Now: c.Now, Gateway: dst.GatewayID}
	switch {
	case r.Proxy():
		if ok, err := c.proxyAccepted(dst, r.ProxyType); err != nil {
			return Result{}, err
		} else if !ok {
			return negative("FF01")
		}
		fwd.Assignee = dst.Directory()
		l.Stage = AwaitDirectory
	case !r.Agent.Empty():
		p, found, err := c.psp(dst.Code, r.Agent)
		if err != nil {
			return Result{}, err
		}
		switch {
		case !found:
			return negative("RC04")
		case !p.Active:
			return negative("BNOR")
		case !p.AccountResolution:
			return negative("AB08") // Offline Creditor Agent: it does not verify accounts
		}
		fwd.Assignee = p.Agent
		l.Stage = AwaitPSP
	default: // IBAN without an institution: the Destination IPS routes it
		fwd.Assignee = dst.IPSAgent
		l.Stage = AwaitPSP
	}
	if err := c.forwardLookup(ev, &l, r, dst, fwd); err != nil {
		return Result{}, err
	}
	ev.Type = "lookup.forwarded"
	return Result{Status: l.Stage, Event: ev}, nil
}

func (c *Ctx) forwardLookup(ev *Event, l *Lookup, r iso.Acmt023, dst Country, fwd iso.Forward) error {
	id, err := ids.NewMessageID(c.Now, ids.TypeAcmt023, '1', dst.GatewayID, c.TxID, "acmt.023", l.ID)
	if err != nil {
		return err
	}
	fwd.MsgID = id
	x, err := r.Destination(fwd)
	if err != nil {
		return err
	}
	if err := c.out(ev, dst.IPSMSP, "destination", "acmt.023", id, "", x); err != nil {
		return err
	}
	l.DestMsgID = id
	if err := c.S.PutState(lookupDeadlineKey(c, l.Deadline, l.ID), []byte{0}); err != nil {
		return err
	}
	return c.put(c.key("lookup", l.ID), *l)
}

// answer closes a lookup with a negative acmt.024 to the Source IPS.
func (c *Ctx) answer(ev *Event, l *Lookup, src Country, gateway, reason string) error {
	if err := c.answerOnly(ev, *l, src, gateway, reason); err != nil {
		return err
	}
	if !l.Deadline.IsZero() && l.Stage != LookupDone {
		if err := c.S.DelState(lookupDeadlineKey(c, l.Deadline, l.ID)); err != nil {
			return err
		}
	}
	l.Stage, l.Verified, l.Reason, l.Completed = LookupDone, false, reason, c.Now
	return c.put(c.key("lookup", l.ID), *l)
}

func (c *Ctx) answerOnly(ev *Event, l Lookup, src Country, gateway, reason string) error {
	id, err := ids.NewMessageID(c.Now, ids.TypeAcmt024, '1', gateway, c.TxID, "acmt.024", l.ID)
	if err != nil {
		return err
	}
	x, err := iso.BuildNegativeAcmt024(iso.Negative{Now: c.Now, MsgID: id, Gateway: gateway, SourcePSP: l.SourcePSP,
		OriginalID: l.ID, Reason: reason})
	if err != nil {
		return err
	}
	return c.out(ev, src.IPSMSP, "source", "acmt.024", id, "", x)
}

// RecordLookupReport takes the Destination IPS's acmt.024 (transient field "acmt024"). A
// directory's positive answer is sent on to the Destination PSP for verification when that PSP
// verifies accounts; otherwise the answer goes back to the Source IPS.
func RecordLookupReport(c *Ctx) (Result, error) {
	dst, ok, err := c.countryOfIPS(c.Caller)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, fmt.Errorf("%w: %s is not an IPS operator", ErrForbidden, c.Caller)
	}
	data := c.Transient[transientAcmt024]
	root, err := xsd.Validate(xsd.Acmt024In, data)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	r := iso.ReadAcmt024(root)
	ev := &Event{Type: "lookup.report", TxID: c.TxID, Demo: c.Demo}
	var l Lookup
	found, err := c.get(c.key("lookup", r.OriginalID), &l)
	if err != nil {
		return Result{}, err
	}
	correlated := found && l.DestinationIPS == c.Caller && l.Stage != LookupDone
	technical := func(reason, desc string) (Result, error) {
		x, err := iso.BuildAdmi002(iso.Reject{Ref: r.MsgID, Reason: reason, Now: c.Now, Description: desc})
		if err != nil {
			return Result{}, err
		}
		if err := c.out(ev, dst.IPSMSP, "destination", "admi.002", "admi002-"+ids.Sequence(c.TxID, "admi.002"), "", x); err != nil {
			return Result{}, err
		}
		ev.Type = "lookup.report_rejected"
		// A correlated report that fails a technical check also ends the lookup for the Source
		// IPS: negative acmt.024, DS28 (spec 11.6.1).
		if correlated && reason == "FF02" {
			src, err := GetCountry(c, l.SourceCountry)
			if err != nil {
				return Result{}, err
			}
			if err := c.answer(ev, &l, src, dst.GatewayID, "DS28"); err != nil {
				return Result{}, err
			}
		}
		return Result{Status: statusTechnical, Reason: reason, Event: ev}, nil
	}
	mid, err := ids.ParseMessageID(r.MsgID)
	if err != nil || mid.Type != ids.TypeAcmt024 || !mid.DateAcceptable(c.Now) {
		return technical("FF02", "Assgnmt/MsgId must be today's or yesterday's UTC date and type AC24")
	}
	if dst.IPSAgent.BIC != "" && mid.Sender != dst.IPSAgent.BIC {
		return technical("FF02", "Assgnmt/MsgId sender must be the BIC-11 of the sending IPS")
	}
	if b, err := c.S.GetState(c.key("msgid", mid.Sender, r.MsgID)); err != nil {
		return Result{}, err
	} else if b != nil {
		correlated = false // a replay must not end the lookup
		return technical("FF02", "Assgnmt/MsgId was already used")
	}
	if !correlated {
		return technical("AG09", "Correlation: Rpt/OrgnlId matches no outstanding acmt.023 to this IPS")
	}
	if r.Verified && (r.Reason != "" || !r.Updated) {
		return technical("FF02", "Rpt: Vrfctn true needs UpdtdPtyAndAcctId and no Rsn")
	}
	if !r.Verified && r.Reason == "" {
		return technical("FF02", "Rpt/Rsn/Cd is required when Vrfctn is false")
	}
	if err := c.S.PutState(c.key("msgid", mid.Sender, r.MsgID), []byte(l.ID)); err != nil {
		return Result{}, err
	}
	if err := c.keepIn(dst.IPSMSP, r.MsgID, data); err != nil {
		return Result{}, err
	}
	src, err := GetCountry(c, l.SourceCountry)
	if err != nil {
		return Result{}, err
	}

	if r.Verified && l.Stage == AwaitDirectory {
		// Step 3: the directory gave an account; ask its PSP if it verifies accounts.
		p, found, err := c.psp(dst.Code, r.Agent)
		if err != nil {
			return Result{}, err
		}
		switch {
		case !found:
			if err := c.answer(ev, &l, src, dst.GatewayID, "RC04"); err != nil {
				return Result{}, err
			}
			return Result{Status: "NEGATIVE", Reason: "RC04", Event: ev}, nil
		case !p.Active:
			if err := c.answer(ev, &l, src, dst.GatewayID, "BNOR"); err != nil {
				return Result{}, err
			}
			return Result{Status: "NEGATIVE", Reason: "BNOR", Event: ev}, nil
		case p.AccountResolution:
			req, err := GetOutbound(&Ctx{S: c.S, Caller: dst.IPSMSP}, l.DestMsgID)
			if err != nil {
				return Result{}, err
			}
			root, err := xsd.Validate(xsd.Acmt023Out, req)
			if err != nil {
				return Result{}, err
			}
			orig := iso.ReadAcmt023(root)
			// Rebuilt from the destination-leg request: keep the Source PSP as First Agent and
			// the requesting country on the Assignee.
			orig.Assigner, orig.AssignerCountry = l.SourcePSP, l.SourceCountry
			if err := c.S.DelState(lookupDeadlineKey(c, l.Deadline, l.ID)); err != nil {
				return Result{}, err
			}
			l.DirectoryMsgID = r.MsgID
			l.Stage = AwaitPSP
			l.AccountHash = hash([]byte(r.Agent.Key() + "|" + r.Account.Key()))
			acct, agt := r.Account, r.Agent
			if err := c.forwardLookup(ev, &l, orig, dst, iso.Forward{Now: c.Now, Gateway: dst.GatewayID, Assignee: p.Agent,
				Account: &acct, Agent: &agt}); err != nil {
				return Result{}, err
			}
			ev.Type = "lookup.forwarded"
			return Result{Status: l.Stage, Event: ev}, nil
		}
	}

	// Steps 4–5: the answer goes back to the Source IPS.
	id, err := ids.NewMessageID(c.Now, ids.TypeAcmt024, '1', dst.GatewayID, c.TxID, "acmt.024", l.ID)
	if err != nil {
		return Result{}, err
	}
	x, err := r.Source(c.Now, id, dst.GatewayID, l.SourcePSP)
	if err != nil {
		return Result{}, err
	}
	if err := c.out(ev, src.IPSMSP, "source", "acmt.024", id, "", x); err != nil {
		return Result{}, err
	}
	if err := c.S.DelState(lookupDeadlineKey(c, l.Deadline, l.ID)); err != nil {
		return Result{}, err
	}
	l.Stage, l.Verified, l.Reason, l.Completed = LookupDone, r.Verified, r.Reason, c.Now
	if r.Verified && r.Updated {
		l.AccountHash = hash([]byte(r.Agent.Key() + "|" + r.Account.Key()))
	}
	if err := c.put(c.key("lookup", l.ID), l); err != nil {
		return Result{}, err
	}
	ev.Type = "lookup.completed"
	status := "VERIFIED"
	if !r.Verified {
		status = "NEGATIVE"
	}
	return Result{Status: status, Reason: r.Reason, Event: ev}, nil
}

// expireLookup answers a lookup nobody answered in time: negative acmt.024, NORR.
func (c *Ctx) expireLookup(ev *Event, id string) error {
	var l Lookup
	ok, err := c.get(c.key("lookup", id), &l)
	if err != nil || !ok || l.Stage == LookupDone {
		return err
	}
	src, err := GetCountry(c, l.SourceCountry)
	if err != nil {
		return err
	}
	dst, err := GetCountry(c, l.DestinationCountry)
	if err != nil {
		return err
	}
	return c.answer(ev, &l, src, dst.GatewayID, "NORR")
}

// GetLookup returns a lookup's public record to the hub and the two IPSs.
func GetLookup(c *Ctx, id string) (Lookup, error) {
	var l Lookup
	ok, err := c.get(c.key("lookup", id), &l)
	if err != nil {
		return l, err
	}
	if !ok {
		return l, fmt.Errorf("%w: lookup %s", ErrNotFound, id)
	}
	if c.isHub() || c.Caller == l.SourceIPS || c.Caller == l.DestinationIPS {
		return l, nil
	}
	return l, fmt.Errorf("%w: lookup %s", ErrForbidden, id)
}

// splitLookupDeadline reads "\x00ldeadline\x00<ms>\x00<id>\x00".
func splitLookupDeadline(key string) (string, time.Time, error) {
	parts := strings.Split(strings.Trim(key, "\x00"), "\x00")
	if len(parts) == 4 && parts[0] == "ldeadline" && parts[1] == "demo" {
		parts = append(parts[:1], parts[2:]...)
	}
	if len(parts) != 3 || parts[0] != "ldeadline" {
		return "", time.Time{}, errBadKey
	}
	ms, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", time.Time{}, errBadKey
	}
	return parts[2], time.UnixMilli(ms).UTC(), nil
}
