// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/money"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// Status of a payment on the ledger.
type Status string

const (
	Forwarded Status = "FORWARDED" // checked, transformed and released to the Destination IPS (steps 4–6)
	Pending   Status = "PENDING"   // destination answered PDNG (NORM only)
	Accepted  Status = "ACCEPTED"  // destination answered ACCC or ACWP (step 13)
	Rejected  Status = "REJECTED"  // rejected by Nexus rules or by the destination
	Blocked   Status = "BLOCKED"   // destination answered BLCK
	TimedOut  Status = "TIMED_OUT" // HIGH priority window passed: camt.056 to the destination, RJCT to the source
)

// Final reports whether no further status may follow.
func (s Status) Final() bool { return s == Accepted || s == Rejected || s == Blocked || s == TimedOut }

// Step is one recorded status change.
type Step struct {
	Status Status    `json:"status"`
	At     time.Time `json:"at"`
	Reason string    `json:"reason,omitempty"`
	MsgID  string    `json:"msgId,omitempty"`
	Hash   string    `json:"hash,omitempty"` // SHA-256 of the message, hex
}

// Payment is the public ledger record of one payment, keyed by UETR. It holds no personal data:
// names, accounts and addresses stay in the two IPSs' private data collections.
type Payment struct {
	UETR               string    `json:"uetr"`
	Demo               bool      `json:"demo,omitempty"`
	Status             Status    `json:"status"`
	Priority           string    `json:"priority"`
	Reason             string    `json:"reason,omitempty"`
	SourceCountry      string    `json:"sourceCountry"`
	DestinationCountry string    `json:"destinationCountry,omitempty"`
	SourceIPS          string    `json:"sourceIps"`
	DestinationIPS     string    `json:"destinationIps,omitempty"`
	FXP                string    `json:"fxp,omitempty"`
	QuoteID            string    `json:"quoteId,omitempty"`
	RateID             string    `json:"rateId,omitempty"`
	Rate               string    `json:"rate,omitempty"`
	SourceCurrency     string    `json:"sourceCurrency"`
	SourceAmount       string    `json:"sourceAmount"`
	DestCurrency       string    `json:"destinationCurrency,omitempty"`
	DestAmount         string    `json:"destinationAmount,omitempty"`
	DestFee            string    `json:"destinationFee,omitempty"`
	SourcePSP          iso.Agent `json:"sourcePsp"`
	DestinationPSP     iso.Agent `json:"destinationPsp"`
	SourceSAPMSP       string    `json:"sourceSapMsp,omitempty"`
	DestSAPMSP         string    `json:"destinationSapMsp,omitempty"`
	SourceMsgID        string    `json:"sourceMsgId"`
	SourceCreDtTm      string    `json:"sourceCreDtTm"`
	DestMsgID          string    `json:"destinationMsgId,omitempty"`
	DestCreDtTm        string    `json:"destinationCreDtTm,omitempty"`
	EndToEndID         string    `json:"endToEndId"`
	InstrID            string    `json:"instrId,omitempty"`
	TxID               string    `json:"txId,omitempty"`
	SettleDate         string    `json:"settlementDate,omitempty"`
	AcceptedAt         time.Time `json:"acceptedAt"` // AccptncDtTm at the Source IPS: the window starts here
	ReceivedAt         time.Time `json:"receivedAt"`
	Deadline           time.Time `json:"deadline"`
	Overdue            bool      `json:"overdue,omitempty"`
	// Investigation (spec 11.4.4): pacs.028 chasing, Service Desk tickets, camt.029 outcome.
	InvestigateAt  time.Time `json:"nextInvestigation,omitempty"`
	StatusRequests int       `json:"statusRequestsSent,omitempty"`
	Tickets        []string  `json:"tickets,omitempty"`
	Cancellation   string    `json:"cancellation,omitempty"` // camt.029 Sts/Conf: CNCL, RJCR, PDCR
	// Returns (spec 11.4.4): a return is a new pacs.008 (LclInstrm RTR) linked to the original.
	ReturnOf string   `json:"returnOf,omitempty"`
	Returns  []string `json:"returns,omitempty"`
	History  []Step   `json:"history"`
}

func (p *Payment) step(s Status, at time.Time, reason, msgID string, data []byte) {
	p.Status, p.Reason = s, reason
	st := Step{Status: s, At: at, Reason: reason, MsgID: msgID}
	if data != nil {
		st.Hash = hash(data)
	}
	p.History = append(p.History, st)
}

func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Result is what a payment transaction returns to the gateway (no personal data).
type Result struct {
	UETR   string `json:"uetr,omitempty"`
	Status string `json:"status"` // the payment status, or REJECTED / TECHNICAL_REJECT / IGNORED
	Reason string `json:"reason,omitempty"`
	Event  *Event `json:"event,omitempty"`
}

const (
	transientPacs008 = "pacs008"
	transientPacs002 = "pacs002"
	transientAcmt023 = "acmt023"
	transientAcmt024 = "acmt024"
	transientPacs028 = "pacs028"
	transientCamt029 = "camt029"
	statusTechnical  = "TECHNICAL_REJECT"
)

// TransientKey names the transient field a submission carries its XML in.
func TransientKey(kind string) string {
	switch kind {
	case "pacs.002":
		return transientPacs002
	case "acmt.023":
		return transientAcmt023
	case "acmt.024":
		return transientAcmt024
	case "pacs.028":
		return transientPacs028
	case "camt.029":
		return transientCamt029
	}
	return transientPacs008
}

// out stores an outgoing message in the recipient's private data collection and lists it.
func (c *Ctx) out(ev *Event, to, role, kind, msgID, uetr string, xml []byte) error {
	ev.Demo = c.Demo
	if err := c.S.PutPrivateData(Collection(to), c.key("msg", msgID), xml); err != nil {
		return err
	}
	ev.Deliveries = append(ev.Deliveries, Delivery{To: to, Role: role, Kind: kind, Key: msgID, UETR: uetr})
	return nil
}

func (c *Ctx) keepIn(owner, msgID string, xml []byte) error {
	return c.S.PutPrivateData(Collection(owner), c.key("msg", msgID), xml)
}

func gatewayAgent(k Country) iso.Agent { return iso.Agent{BIC: k.GatewayID} }

func deadlineKey(c *Ctx, t time.Time, uetr string) string {
	return c.key("deadline", fmt.Sprintf("%016d", t.UnixMilli()), uetr)
}

// ---- step 4: the source pacs.008 ----

// SubmitPayment takes the Source IPS's pacs.008 (transient field "pacs008"), applies the Nexus
// rules and either releases the transformed pacs.008 to the Destination IPS or rejects it with
// a pacs.002 RJCT to the Source IPS. Only a malformed message or a caller that is not an IPS
// makes the transaction fail.
func SubmitPayment(c *Ctx) (Result, error) {
	src, ok, err := c.countryOfIPS(c.Caller)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, fmt.Errorf("%w: %s is not an IPS operator", ErrForbidden, c.Caller)
	}
	data := c.Transient[transientPacs008]
	root, err := xsd.Validate(xsd.Pacs008In, data)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	p := iso.ReadPacs008(root)
	ev := &Event{Type: "payment.submitted", TxID: c.TxID, Demo: c.Demo}

	technical := func(reason, desc string) (Result, error) {
		x, err := iso.BuildAdmi002(iso.Reject{Ref: p.MsgID, Reason: reason, Now: c.Now, Description: desc})
		if err != nil {
			return Result{}, err
		}
		id := "admi002-" + ids.Sequence(c.TxID, "admi.002") // admi.002 has no Message ID of its own
		if err := c.out(ev, src.IPSMSP, "source", "admi.002", id, p.UETR, x); err != nil {
			return Result{}, err
		}
		return Result{UETR: p.UETR, Status: statusTechnical, Reason: reason, Event: ev}, nil
	}

	// Runtime format rules (admi.002 FF02).
	mid, err := ids.ParseMessageID(p.MsgID)
	if err != nil || mid.Type != ids.TypePacs008 || !mid.DateAcceptable(c.Now) {
		return technical("FF02", "GrpHdr/MsgId must be today's or yesterday's UTC date and type PS08")
	}
	if src.IPSAgent.BIC != "" && mid.Sender != src.IPSAgent.BIC {
		return technical("FF02", "GrpHdr/MsgId sender must be the BIC-11 of the sending IPS")
	}
	if p.ClrSys != src.ClearingSystem {
		return technical("FF02", "GrpHdr/SttlmInf/ClrSys/Cd must be the clearing system of the sending IPS")
	}
	if !money.ValidRate(p.Rate) {
		return technical("FF02", "AgrdRate/PreAgrdXchgRate must have exactly 8 decimals")
	}
	if !ids.ValidUUID(p.UETR) {
		return technical("FF02", "PmtId/UETR must be a lower-case UUID v4")
	}

	reject := func(code string, record bool) (Result, error) {
		id, err := ids.NewMessageID(c.Now, ids.TypePacs002, '1', src.GatewayID, c.TxID, "pacs.002")
		if err != nil {
			return Result{}, err
		}
		x, err := iso.BuildPacs002(iso.StatusReport{MsgID: id, Now: c.Now, OrgnlMsgID: p.MsgID, OrgnlCreDtTm: p.CreDtTm,
			OrgnlInstrID: p.InstrID, OrgnlEndToEndID: p.EndToEndID, OrgnlTxID: p.TxID, UETR: p.UETR, Status: "RJCT",
			Reason: code, InstgAgt: gatewayAgent(src), InstdAgt: p.DbtrAgt})
		if err != nil {
			return Result{}, err
		}
		if err := c.keepIn(src.IPSMSP, p.MsgID, data); err != nil {
			return Result{}, err
		}
		if err := c.out(ev, src.IPSMSP, "source", "pacs.002", id, p.UETR, x); err != nil {
			return Result{}, err
		}
		if record { // keeps the UETR and Message ID used, so they cannot be replayed
			pay := Payment{UETR: p.UETR, Priority: priority(p), SourceCountry: src.Code, SourceIPS: src.IPSMSP,
				SourceCurrency: p.Currency, SourceAmount: p.Amount, SourcePSP: p.DbtrAgt, DestinationPSP: p.CdtrAgt,
				SourceMsgID: p.MsgID, SourceCreDtTm: p.CreDtTm, EndToEndID: p.EndToEndID, InstrID: p.InstrID, TxID: p.TxID,
				QuoteID: p.QuoteID, ReceivedAt: c.Now, Demo: c.Demo}
			pay.step(Rejected, c.Now, code, p.MsgID, data)
			if err := c.put(c.key("payment", p.UETR), pay); err != nil {
				return Result{}, err
			}
			if err := c.S.PutState(dayKey(c, c.Now, p.UETR), []byte{1}); err != nil {
				return Result{}, err
			}
			if err := c.S.PutState(c.key("msgid", mid.Sender, p.MsgID), []byte(p.UETR)); err != nil {
				return Result{}, err
			}
		}
		ev.Type = "payment.rejected"
		return Result{UETR: p.UETR, Status: string(Rejected), Reason: code, Event: ev}, nil
	}

	// Replays: the Message ID (per sender) and the UETR must be new.
	if b, err := c.S.GetState(c.key("msgid", mid.Sender, p.MsgID)); err != nil {
		return Result{}, err
	} else if b != nil {
		return reject("DUPL", false)
	}
	if b, err := c.S.GetState(c.key("payment", p.UETR)); err != nil {
		return Result{}, err
	} else if b != nil {
		return reject("DUPL", false)
	}

	// Business rules (pacs.002 RJCT), in the order of the Nexus Message Specifications.
	if p.ChargeBearer != "DEBT" {
		return reject("BE19", true)
	}
	if !src.has(p.Currency) {
		return reject("CURR", true)
	}
	var q Quote // the quote used, or for a PSP doing its own FX the equivalent terms
	var dst Country
	if p.QuoteID == "" {
		// The Source PSP is its own FXP (spec 11.4.3): its rate is applied as given; IntrmyAgt1
		// is the PSP itself and IntrmyAgt2 must be an account registered to it.
		if p.QtdCcy == "" || (p.UnitCcy != "" && p.UnitCcy != p.Currency) {
			return reject("CURR", true)
		}
		own, ok, err := c.ownFXAccount(src.Code, p.DbtrAgt, p.QtdCcy, p.IntrmyAgt2, p.IntrmyAgt2Acct)
		if err != nil {
			return Result{}, err
		}
		if !ok || (!p.IntrmyAgt1.Empty() && p.IntrmyAgt1 != p.DbtrAgt) || p.IntrmyAgt1Acct.Empty() {
			return reject("RC11", true)
		}
		if !p.FXAgent.Empty() && p.FXAgent != p.DbtrAgt {
			return reject("AGNT", true)
		}
		if dst, err = GetCountry(c, own.DestinationCountry); err != nil {
			return Result{}, err
		}
		amt, err := money.ParseIn(p.Amount, p.Currency)
		if err != nil {
			return reject("AM09", true)
		}
		amounts, err := money.FromSource(amt, p.Currency, p.QtdCcy, p.Rate, dst.Fees[p.QtdCcy])
		if err != nil {
			return reject("AM09", true)
		}
		q = Quote{Corridor: Corridor{SourceCountry: src.Code, SourceCurrency: p.Currency, DestinationCountry: dst.Code,
			DestinationCurrency: p.QtdCcy}, FXPAgent: p.DbtrAgt, Amounts: amounts, IntrmyAgt1: p.DbtrAgt,
			IntrmyAgt1Acct: p.IntrmyAgt1Acct, IntrmyAgt2: own.SAP, IntrmyAgt2Acct: own.Account, SAP2MSP: own.SAPMSP}
	} else {
		if ok, err := c.get(c.key("quote", p.QuoteID), &q); err != nil {
			return Result{}, err
		} else if !ok || q.SourceCountry != src.Code {
			return reject("FF02", true)
		}
		if c.Now.After(q.Expiry) {
			return reject("DS04", true)
		}
		if dst, err = GetCountry(c, q.DestinationCountry); err != nil {
			return Result{}, err
		}
		if p.Currency != q.SourceCurrency || (p.UnitCcy != "" && p.UnitCcy != q.SourceCurrency) ||
			(p.QtdCcy != "" && p.QtdCcy != q.DestinationCurrency) {
			return reject("CURR", true)
		}
		if p.Rate != q.Amounts.Rate || !money.Equal(p.Amount, q.Amounts.SourceInterbank) {
			return reject("AM09", true)
		}
		if !p.FXAgent.Empty() && p.FXAgent != q.FXPAgent {
			return reject("AGNT", true)
		}
		if (!p.IntrmyAgt1.Empty() && p.IntrmyAgt1 != q.IntrmyAgt1) || (!p.IntrmyAgt1Acct.Empty() && p.IntrmyAgt1Acct != q.IntrmyAgt1Acct) ||
			(!p.IntrmyAgt2.Empty() && p.IntrmyAgt2 != q.IntrmyAgt2) || (!p.IntrmyAgt2Acct.Empty() && p.IntrmyAgt2Acct != q.IntrmyAgt2Acct) {
			return reject("RC11", true)
		}
	}
	if !within(p.Amount, src.MinAmount[p.Currency], src.MaxAmount[p.Currency]) ||
		!within(q.Amounts.DestInterbank, dst.MinAmount[q.DestinationCurrency], dst.MaxAmount[q.DestinationCurrency]) {
		return reject("AM02", true)
	}
	// The Destination PSP fee is recomputed from the formula on the ledger (spec 11.8.3).
	destFee := ""
	for _, ch := range p.Charges {
		if ch.Currency == q.DestinationCurrency {
			destFee = ch.Amount
		}
	}
	if destFee == "" || !money.Equal(destFee, q.Amounts.DestinationFee) {
		return reject("AM09", true)
	}
	if ok, err := c.activePSP(src.Code, p.DbtrAgt); err != nil {
		return Result{}, err
	} else if !ok {
		return reject("DNOR", true)
	}
	if ok, err := c.activePSP(dst.Code, p.CdtrAgt); err != nil {
		return Result{}, err
	} else if !ok {
		return reject("CNOR", true)
	}
	if p.High() && !dst.HighPriority {
		return reject("AG02", true)
	}
	accepted, err := ids.ParseTime(p.AcceptedAt)
	if err != nil {
		return technical("FF02", "AddtlDtTm/AccptncDtTm must be a UTC timestamp")
	}
	deadline := accepted.Add(dst.Timeout(p.High()))
	if !deadline.After(c.Now) {
		return reject("AB06", true)
	}

	// Step 5: the transformation (a chaincode function, spec 11.6.2).
	destID, err := ids.NewMessageID(c.Now, ids.TypePacs008, '1', dst.GatewayID, c.TxID, "pacs.008")
	if err != nil {
		return Result{}, err
	}
	outXML, err := p.Destination(iso.Transform{Now: c.Now, MsgID: destID, DestClrSys: dst.ClearingSystem,
		DestAmount: q.Amounts.DestInterbank, DestCurrency: q.DestinationCurrency, QuoteID: q.QuoteID, QuoteIssued: q.Issued,
		FXAgent: q.FXPAgent, SourceSAP: q.IntrmyAgt1, SourceAcct: q.IntrmyAgt1Acct, DestSAP: q.IntrmyAgt2, DestAcct: q.IntrmyAgt2Acct})
	if err != nil {
		return Result{}, fmt.Errorf("transforming the payment: %w", err)
	}
	settle := p.SettleDate
	if settle == "" {
		settle = c.Now.Format("2006-01-02")
	}
	pay := Payment{UETR: p.UETR, Demo: c.Demo, Priority: priority(p), SourceCountry: src.Code, DestinationCountry: dst.Code,
		SourceIPS: src.IPSMSP, DestinationIPS: dst.IPSMSP, FXP: q.FXP, QuoteID: q.QuoteID, RateID: q.RateID, Rate: q.Amounts.Rate,
		SourceCurrency: p.Currency, SourceAmount: q.Amounts.SourceInterbank, DestCurrency: q.DestinationCurrency,
		DestAmount: q.Amounts.DestInterbank, DestFee: q.Amounts.DestinationFee, SourcePSP: p.DbtrAgt, DestinationPSP: p.CdtrAgt,
		SourceSAPMSP: q.SAP1MSP, DestSAPMSP: q.SAP2MSP, SourceMsgID: p.MsgID, SourceCreDtTm: p.CreDtTm, DestMsgID: destID,
		DestCreDtTm: ids.Time(c.Now), EndToEndID: p.EndToEndID, InstrID: p.InstrID, TxID: p.TxID, SettleDate: settle,
		AcceptedAt: accepted, ReceivedAt: c.Now, Deadline: deadline}
	pay.History = append(pay.History, Step{Status: "RECEIVED", At: c.Now, MsgID: p.MsgID, Hash: hash(data)})
	pay.step(Forwarded, c.Now, "", destID, outXML)
	pay.InvestigateAt = c.Now.Add(InvestigationStart)

	for _, w := range []func() error{
		func() error { return c.linkReturn(p, &pay, src, dst) },
		func() error { return c.keepIn(src.IPSMSP, p.MsgID, data) },
		func() error { return c.out(ev, dst.IPSMSP, "destination", "pacs.008", destID, p.UETR, outXML) },
		func() error { return c.put(c.key("payment", p.UETR), pay) },
		func() error { return c.S.PutState(dayKey(c, c.Now, p.UETR), []byte{1}) },
		func() error { return c.S.PutState(investigateKey(c, pay.InvestigateAt, p.UETR), []byte{1}) },
		func() error { return c.S.PutState(c.key("msgid", mid.Sender, p.MsgID), []byte(p.UETR)) },
		func() error { return c.S.PutState(deadlineKey(c, deadline, p.UETR), []byte{1}) },
	} {
		if err := w(); err != nil {
			return Result{}, err
		}
	}
	ev.Type = "payment.forwarded"
	return Result{UETR: p.UETR, Status: string(Forwarded), Event: ev}, nil
}

func priority(p iso.Pacs008) string {
	if p.High() {
		return "HIGH"
	}
	return "NORM"
}

func within(amount, min, max string) bool {
	if min != "" && !leq(min, amount) {
		return false
	}
	return max == "" || leq(amount, max)
}

// ---- step 13: the destination pacs.002 ----

// RecordStatus takes the Destination IPS's pacs.002 (transient field "pacs002"). The first final
// status for a UETR wins; anything else is answered with admi.002 to the Destination IPS.
func RecordStatus(c *Ctx) (Result, error) {
	dst, ok, err := c.countryOfIPS(c.Caller)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, fmt.Errorf("%w: %s is not an IPS operator", ErrForbidden, c.Caller)
	}
	data := c.Transient[transientPacs002]
	root, err := xsd.Validate(xsd.Pacs002In, data)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	s := iso.ReadPacs002(root)
	ev := &Event{Type: "status.received", TxID: c.TxID, Demo: c.Demo}
	technical := func(reason, desc string) (Result, error) {
		x, err := iso.BuildAdmi002(iso.Reject{Ref: s.MsgID, Reason: reason, Now: c.Now, Description: desc})
		if err != nil {
			return Result{}, err
		}
		if err := c.out(ev, dst.IPSMSP, "destination", "admi.002", "admi002-"+ids.Sequence(c.TxID, "admi.002"), s.OrgnlUETR, x); err != nil {
			return Result{}, err
		}
		ev.Type = "status.rejected"
		return Result{UETR: s.OrgnlUETR, Status: statusTechnical, Reason: reason, Event: ev}, nil
	}

	mid, err := ids.ParseMessageID(s.MsgID)
	if err != nil || mid.Type != ids.TypePacs002 || !mid.DateAcceptable(c.Now) {
		return technical("FF02", "GrpHdr/MsgId must be today's or yesterday's UTC date and type PS02")
	}
	if dst.IPSAgent.BIC != "" && mid.Sender != dst.IPSAgent.BIC {
		return technical("FF02", "GrpHdr/MsgId sender must be the BIC-11 of the sending IPS")
	}
	if b, err := c.S.GetState(c.key("msgid", mid.Sender, s.MsgID)); err != nil {
		return Result{}, err
	} else if b != nil {
		return technical("FF02", "GrpHdr/MsgId was already used")
	}
	var pay Payment
	found, err := c.get(c.key("payment", s.OrgnlUETR), &pay)
	if err != nil {
		return Result{}, err
	}
	if !found || pay.DestinationIPS != c.Caller || pay.DestMsgID != s.OrgnlMsgID || pay.Status.Final() {
		return technical("AG09", "Correlation: OrgnlUETR / OrgnlMsgId match no outstanding pacs.008")
	}
	src, err := GetCountry(c, pay.SourceCountry)
	if err != nil {
		return Result{}, err
	}
	// A correlated pacs.002 that breaks a usage rule is refused (admi.002 FF02) and also ends the
	// payment for the Source IPS: pacs.002 RJCT DS28 (spec 11.6.1).
	bad := func(desc string) (Result, error) {
		res, err := technical("FF02", desc)
		if err != nil {
			return Result{}, err
		}
		pay.step(Rejected, c.Now, "DS28", s.MsgID, data)
		if err := c.finish(ev, &pay, src, dst, "RJCT", "DS28"); err != nil {
			return Result{}, err
		}
		if err := c.put(c.key("payment", pay.UETR), pay); err != nil {
			return Result{}, err
		}
		return res, nil
	}
	switch s.Status {
	case "ACCC", "ACWP", "PDNG", "RJCT", "BLCK":
	default:
		return bad("TxSts must be ACCC, ACWP, PDNG, RJCT or BLCK")
	}
	if s.Status == "PDNG" && pay.Priority == "HIGH" {
		return bad("TxSts PDNG is allowed only for NORM priority")
	}
	if s.Status == "RJCT" && s.Reason == "" {
		return bad("StsRsnInf/Rsn is required for RJCT")
	}
	accept := s.Status == "ACCC" || s.Status == "ACWP"
	if accept && s.SettleDt == "" {
		return bad("FctvIntrBkSttlmDt is required for ACCC and ACWP")
	}
	if s.Status == "RJCT" && s.SettleDt != "" {
		return bad("FctvIntrBkSttlmDt must be absent for RJCT")
	}
	if err := c.S.PutState(c.key("msgid", mid.Sender, s.MsgID), []byte(pay.UETR)); err != nil {
		return Result{}, err
	}
	if err := c.keepIn(dst.IPSMSP, s.MsgID, data); err != nil {
		return Result{}, err
	}
	// The 60-second rule: an acceptance of a HIGH payment after its deadline does not count.
	if pay.Priority == "HIGH" && accept && c.Now.After(pay.Deadline) {
		if err := c.expire(ev, &pay); err != nil {
			return Result{}, err
		}
		ev.Type = "payment.timed_out"
		return Result{UETR: pay.UETR, Status: string(TimedOut), Reason: "AB05", Event: ev}, nil
	}

	switch s.Status {
	case "PDNG":
		pay.step(Pending, c.Now, s.Reason, s.MsgID, data) // recorded, not forwarded (spec 11.4)
	case "ACCC", "ACWP":
		pay.step(Accepted, c.Now, "", s.MsgID, data)
	case "RJCT":
		pay.step(Rejected, c.Now, s.Reason, s.MsgID, data)
	case "BLCK":
		pay.step(Blocked, c.Now, s.Reason, s.MsgID, data)
	}
	if pay.Status.Final() {
		if err := c.finish(ev, &pay, src, dst, s.Status, s.Reason); err != nil {
			return Result{}, err
		}
	}
	if err := c.put(c.key("payment", pay.UETR), pay); err != nil {
		return Result{}, err
	}
	ev.Type = "payment." + toLower(string(pay.Status))
	return Result{UETR: pay.UETR, Status: string(pay.Status), Reason: pay.Reason, Event: ev}, nil
}

// finish sends the final status to the source side (and, for HIGH, Nexus's confirmation to the
// destination side), notifies the FXP and stops the timer.
func (c *Ctx) finish(ev *Event, pay *Payment, src, dst Country, txSts, reason string) error {
	srcSts := txSts
	if srcSts == "ACWP" {
		srcSts = "ACCC" // the source side sees ACWP as ACCC (spec 11.6.4)
	}
	id, err := ids.NewMessageID(c.Now, ids.TypePacs002, '1', src.GatewayID, c.TxID, "pacs.002", "source")
	if err != nil {
		return err
	}
	settle := ""
	if srcSts == "ACCC" {
		settle = pay.SettleDate
	}
	x, err := iso.BuildPacs002(iso.StatusReport{MsgID: id, Now: c.Now, OrgnlMsgID: pay.SourceMsgID, OrgnlCreDtTm: pay.SourceCreDtTm,
		OrgnlInstrID: pay.InstrID, OrgnlEndToEndID: pay.EndToEndID, OrgnlTxID: pay.TxID, UETR: pay.UETR, Status: srcSts,
		Reason: reason, SettleDate: settle, InstgAgt: gatewayAgent(src), InstdAgt: pay.SourcePSP})
	if err != nil {
		return err
	}
	if err := c.out(ev, src.IPSMSP, "source", "pacs.002", id, pay.UETR, x); err != nil {
		return err
	}
	if pay.Priority == "HIGH" && srcSts == "ACCC" {
		cid, err := ids.NewMessageID(c.Now, ids.TypePacs002, '1', dst.GatewayID, c.TxID, "pacs.002", "destination")
		if err != nil {
			return err
		}
		cx, err := iso.BuildPacs002(iso.StatusReport{MsgID: cid, Now: c.Now, OrgnlMsgID: pay.DestMsgID, OrgnlCreDtTm: pay.DestCreDtTm,
			OrgnlInstrID: pay.InstrID, OrgnlEndToEndID: pay.EndToEndID, OrgnlTxID: pay.TxID, UETR: pay.UETR, Status: "ACCC",
			SettleDate: pay.SettleDate, InstgAgt: gatewayAgent(dst), InstdAgt: pay.DestinationPSP})
		if err != nil {
			return err
		}
		if err := c.out(ev, dst.IPSMSP, "destination", "pacs.002", cid, pay.UETR, cx); err != nil {
			return err
		}
	}
	if pay.Status == Accepted && pay.FXP != "" { // no FXP to notify when the PSP did its own FX
		ev.Notifications = append(ev.Notifications, notification(*pay, c.Now))
	}
	if !pay.InvestigateAt.IsZero() {
		if err := c.S.DelState(investigateKey(c, pay.InvestigateAt, pay.UETR)); err != nil {
			return err
		}
		pay.InvestigateAt = time.Time{}
	}
	return c.S.DelState(deadlineKey(c, pay.Deadline, pay.UETR))
}

// expire ends a HIGH payment whose window passed: camt.056 (DS24) to the Destination IPS and
// pacs.002 RJCT (AB05) to the Source IPS, so both sides get the same outcome (spec 11.4.2).
func (c *Ctx) expire(ev *Event, pay *Payment) error {
	src, err := GetCountry(c, pay.SourceCountry)
	if err != nil {
		return err
	}
	dst, err := GetCountry(c, pay.DestinationCountry)
	if err != nil {
		return err
	}
	cid, err := ids.NewMessageID(c.Now, ids.TypeCamt056, '1', dst.GatewayID, c.TxID, "camt.056", pay.UETR)
	if err != nil {
		return err
	}
	cx, err := iso.BuildCamt056(iso.Cancellation{ID: cid, Now: c.Now, Assignor: gatewayAgent(dst), Assignee: dst.IPSAgent,
		OrgnlMsgID: pay.DestMsgID, OrgnlCreDtTm: pay.DestCreDtTm, EndToEndID: pay.EndToEndID, UETR: pay.UETR,
		Amount: pay.DestAmount, Currency: pay.DestCurrency, SettleDate: pay.SettleDate, Reason: "DS24"})
	if err != nil {
		return err
	}
	if err := c.out(ev, dst.IPSMSP, "destination", "camt.056", cid, pay.UETR, cx); err != nil {
		return err
	}
	pay.step(TimedOut, c.Now, "AB05", cid, cx)
	if err := c.finish(ev, pay, src, dst, "RJCT", "AB05"); err != nil {
		return err
	}
	return c.put(c.key("payment", pay.UETR), *pay)
}

func notification(p Payment, now time.Time) FXPNotification {
	return FXPNotification{FXP: p.FXP, UETR: p.UETR, QuoteID: p.QuoteID, RateID: p.RateID, Rate: p.Rate,
		SourceCurrency: p.SourceCurrency, SourceAmount: p.SourceAmount, SourcePSP: p.SourcePSP.ID(),
		DestinationCurrency: p.DestCurrency, DestinationAmount: p.DestAmount, DestinationPSP: p.DestinationPSP.ID(),
		CompletedAt: ids.Time(now)}
}

func toLower(s string) string {
	b := []byte(s)
	for i, ch := range b {
		if ch >= 'A' && ch <= 'Z' {
			b[i] = ch + 32
		}
	}
	return string(b)
}

// ---- timers ----

// ExpireDue processes payments whose window has passed, oldest first, up to limit (hub only;
// the destination gateway calls it every second). HIGH payments are timed out; NORM payments
// are flagged overdue for the investigation process (phase 4).
func ExpireDue(c *Ctx, limit int) (Result, error) {
	if err := c.requireHub(); err != nil {
		return Result{}, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var modePrefix []string
	if c.Demo {
		modePrefix = []string{"demo"}
	}
	kvs, err := c.S.ByPartialKey("deadline", modePrefix, limit)
	if err != nil {
		return Result{}, err
	}
	ev := &Event{Type: "timers.expired", TxID: c.TxID, Demo: c.Demo}
	n := 0
	// Fabric reads see committed state only, so a payment changed earlier in this transaction
	// must not be read again here: its investigation waits for the next call.
	touched := map[string]bool{}
	for _, kv := range kvs {
		if !c.Demo && isDemoKey(kv.Key) {
			continue // demo keys belong to the demo pass; never touch them here
		}
		var pay Payment
		uetr, at, err := splitDeadline(kv.Key)
		if err != nil {
			return Result{}, err
		}
		if at.After(c.Now) {
			break // keys are in deadline order
		}
		if ok, err := c.get(c.key("payment", uetr), &pay); err != nil {
			return Result{}, err
		} else if !ok || pay.Status.Final() {
			if err := c.S.DelState(kv.Key); err != nil {
				return Result{}, err
			}
			continue
		}
		touched[pay.UETR] = true
		if pay.Priority == "HIGH" {
			if err := c.expire(ev, &pay); err != nil {
				return Result{}, err
			}
		} else {
			pay.Overdue = true
			ev.Overdue = append(ev.Overdue, pay.UETR)
			if err := c.put(c.key("payment", pay.UETR), pay); err != nil {
				return Result{}, err
			}
			if err := c.S.DelState(kv.Key); err != nil {
				return Result{}, err
			}
		}
		n++
	}
	// Investigations of payments without a final status: pacs.028 and tickets.
	if n < limit {
		ikvs, err := c.S.ByPartialKey("invest", modePrefix, limit-n)
		if err != nil {
			return Result{}, err
		}
		for _, kv := range ikvs {
			if !c.Demo && isDemoKey(kv.Key) {
				continue // demo keys belong to the demo pass; never touch them here
			}
			uetr, at, err := splitIndex(kv.Key, "invest")
			if err != nil {
				return Result{}, err
			}
			if at.After(c.Now) {
				break
			}
			if touched[uetr] {
				continue
			}
			if err := c.S.DelState(kv.Key); err != nil {
				return Result{}, err
			}
			if err := c.investigate(ev, uetr); err != nil {
				return Result{}, err
			}
			n++
		}
	}
	// Lookups nobody answered in time: negative acmt.024, NORR.
	if n < limit {
		lkvs, err := c.S.ByPartialKey("ldeadline", modePrefix, limit-n)
		if err != nil {
			return Result{}, err
		}
		for _, kv := range lkvs {
			if !c.Demo && isDemoKey(kv.Key) {
				continue // demo keys belong to the demo pass; never touch them here
			}
			id, at, err := splitLookupDeadline(kv.Key)
			if err != nil {
				return Result{}, err
			}
			if at.After(c.Now) {
				break
			}
			if err := c.expireLookup(ev, id); err != nil {
				return Result{}, err
			}
			if err := c.S.DelState(kv.Key); err != nil {
				return Result{}, err
			}
			n++
		}
	}
	return Result{Status: fmt.Sprintf("%d", n), Event: ev}, nil
}

// ---- reads ----

// GetOutbound returns a message waiting for the caller in its own private data collection.
func GetOutbound(c *Ctx, msgID string) ([]byte, error) {
	return GetOutboundFor(c, c.Caller, msgID)
}

// GetOutboundFor allows the hub identity to read an organisation's outbound private message.
func GetOutboundFor(c *Ctx, owner, msgID string) ([]byte, error) {
	if owner != c.Caller && !c.isHub() {
		return nil, fmt.Errorf("%w: cannot read messages for %s", ErrForbidden, owner)
	}
	b, err := c.S.GetPrivateData(Collection(owner), c.key("msg", msgID))
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, fmt.Errorf("%w: message %s for %s", ErrNotFound, msgID, owner)
	}
	return b, nil
}

// GetPayment returns a payment's public record to the hub and the parties to it.
func GetPayment(c *Ctx, uetr string) (Payment, error) {
	var p Payment
	ok, err := c.get(c.key("payment", uetr), &p)
	if err != nil {
		return p, err
	}
	if !ok {
		return p, fmt.Errorf("%w: payment %s", ErrNotFound, uetr)
	}
	if c.isHub() || c.Caller == p.SourceIPS || c.Caller == p.DestinationIPS || c.Caller == p.FXP {
		return p, nil
	}
	return Payment{}, fmt.Errorf("%w: not a party to %s", ErrForbidden, uetr)
}

// GetPaymentForParty reads a payment on behalf of a ledger participant, with party checks.
func GetPaymentForParty(c *Ctx, uetr, party string) (Payment, error) {
	p, err := GetPayment(c, uetr)
	if err != nil {
		return Payment{}, err
	}
	if party == p.SourceIPS || party == p.DestinationIPS || (p.FXP != "" && party == p.FXP) {
		return p, nil
	}
	return Payment{}, fmt.Errorf("%w: not a party to %s", ErrForbidden, uetr)
}

var errBadKey = errors.New("bad deadline key")
