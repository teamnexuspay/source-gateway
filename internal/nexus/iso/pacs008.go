// SPDX-License-Identifier: Apache-2.0

package iso

import (
	"fmt"
	"strings"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// Charge is one ChrgsInf line.
type Charge struct {
	Amount, Currency string
	Agent            Agent
}

// Pacs008 is the view of a Nexus pacs.008 the rules need. Root is the full message.
type Pacs008 struct {
	Root *xsd.Node

	MsgID, CreDtTm, NbOfTxs, SttlmMtd, ClrSys string
	UETR, EndToEndID, InstrID, TxID           string
	Priority                                  string // HIGH or NORM (empty = NORM)
	Amount, Currency                          string // IntrBkSttlmAmt
	SettleDate, AcceptedAt                    string
	InstdAmount, InstdCurrency                string
	Rate, UnitCcy, QtdCcy, QuoteID            string
	ChargeBearer                              string
	Charges                                   []Charge
	InstgAgt, InstdAgt, DbtrAgt, CdtrAgt      Agent
	IntrmyAgt1, IntrmyAgt2, FXAgent           Agent
	IntrmyAgt1Acct, IntrmyAgt2Acct, CdtrAcct  Account
	DbtrAcct                                  Account
	DebtorName, CreditorName                  string // personal data: never written to shared ledger state
	LocalInstrument                           string // PmtTpInf/LclInstrm/Cd: INST, RTR (a return) or POS
	OriginalUETR                              string // a return's "NexusOrgnlUETR:<uuid>" reference, if any
}

// returnRef finds "NexusOrgnlUETR:<uuid>" in the remittance information (spec 11.4.4).
func returnRef(t *xsd.Node) string {
	var texts []string
	r := t.Child("RmtInf")
	if r == nil {
		return ""
	}
	texts = append(texts, r.Value("Ustrd"))
	for _, s := range r.All("Strd") {
		for _, a := range s.All("AddtlRmtInf") {
			texts = append(texts, a.Text)
		}
	}
	for _, x := range texts {
		if i := strings.Index(x, "NexusOrgnlUETR:"); i >= 0 {
			v := strings.TrimSpace(x[i+len("NexusOrgnlUETR:"):])
			if f := strings.Fields(v); len(f) > 0 {
				return strings.ToLower(f[0])
			}
		}
	}
	return ""
}

func tx008(root *xsd.Node) *xsd.Node { return root.Find("FIToFICstmrCdtTrf/CdtTrfTxInf") }

// ReadPacs008 extracts the fields from a validated pacs.008 tree (inbound or outbound profile).
func ReadPacs008(root *xsd.Node) Pacs008 {
	g := root.Find("FIToFICstmrCdtTrf/GrpHdr")
	t := tx008(root)
	p := Pacs008{Root: root,
		MsgID: g.Value("MsgId"), CreDtTm: g.Value("CreDtTm"), NbOfTxs: g.Value("NbOfTxs"),
		SttlmMtd: g.Value("SttlmInf/SttlmMtd"), ClrSys: g.Value("SttlmInf/ClrSys/Cd"),
		UETR: t.Value("PmtId/UETR"), EndToEndID: t.Value("PmtId/EndToEndId"), InstrID: t.Value("PmtId/InstrId"), TxID: t.Value("PmtId/TxId"),
		Priority: t.Value("PmtTpInf/InstrPrty"),
		Amount:   t.Value("IntrBkSttlmAmt"), Currency: t.Find("IntrBkSttlmAmt").Attr("Ccy"),
		SettleDate: t.Value("IntrBkSttlmDt"), AcceptedAt: t.Value("AddtlDtTm/AccptncDtTm"),
		InstdAmount: t.Value("InstdAmt"), InstdCurrency: t.Find("InstdAmt").Attr("Ccy"),
		Rate: t.Value("AgrdRate/PreAgrdXchgRate"), UnitCcy: t.Value("AgrdRate/UnitCcy"), QtdCcy: t.Value("AgrdRate/QtdCcy"),
		QuoteID: t.Value("AgrdRate/QtId"), FXAgent: ReadAgent(t.Find("AgrdRate/FXAgt")),
		ChargeBearer: t.Value("ChrgBr"),
		InstgAgt:     ReadAgent(t.Child("InstgAgt")), InstdAgt: ReadAgent(t.Child("InstdAgt")),
		DbtrAgt: ReadAgent(t.Child("DbtrAgt")), CdtrAgt: ReadAgent(t.Child("CdtrAgt")),
		IntrmyAgt1: ReadAgent(t.Child("IntrmyAgt1")), IntrmyAgt2: ReadAgent(t.Child("IntrmyAgt2")),
		IntrmyAgt1Acct: ReadAccount(t.Child("IntrmyAgt1Acct")), IntrmyAgt2Acct: ReadAccount(t.Child("IntrmyAgt2Acct")),
		CdtrAcct: ReadAccount(t.Child("CdtrAcct")), DbtrAcct: ReadAccount(t.Child("DbtrAcct")),
		DebtorName: t.Value("Dbtr/Nm"), CreditorName: t.Value("Cdtr/Nm"),
		LocalInstrument: t.Value("PmtTpInf/LclInstrm/Cd"), OriginalUETR: returnRef(t),
	}
	for _, c := range t.All("ChrgsInf") {
		p.Charges = append(p.Charges, Charge{Amount: c.Value("Amt"), Currency: c.Find("Amt").Attr("Ccy"), Agent: ReadAgent(c.Child("Agt"))})
	}
	return p
}

// High reports whether the payment is high priority (time-critical).
func (p Pacs008) High() bool { return p.Priority == "HIGH" }

// Transform carries what the destination-leg pacs.008 needs from the ledger.
type Transform struct {
	Now          time.Time
	MsgID        string // new Message ID, sender = destination gateway
	DestClrSys   string // destination IPS clearing system code, e.g. FST
	DestAmount   string // IntrBkSttlmAmt in the destination currency
	DestCurrency string
	QuoteID      string
	QuoteIssued  time.Time
	FXAgent      Agent
	SourceSAP    Agent // moves to PrvsInstgAgt1
	SourceAcct   Account
	DestSAP      Agent // IntrmyAgt2 and the new InstgAgt
	DestAcct     Account
}

// Destination builds the destination-leg pacs.008 (Nexus to Destination IPS), as the Nexus
// Message Specifications describe: new Message ID and creation time, destination clearing
// system, amount converted to the destination currency, AgrdRate completed from the quote, the
// Source SAP and FXP account moved to PrvsInstgAgt1, and the agents moved to Destination SAP →
// Destination PSP. Returns the XML, validated against the outbound XSD.
func (p Pacs008) Destination(t Transform) ([]byte, error) {
	root := p.Root.Clone()
	g := root.Find("FIToFICstmrCdtTrf/GrpHdr")
	g.Set("MsgId", t.MsgID)
	g.Set("CreDtTm", ids.Time(t.Now))
	g.Set("SttlmInf/ClrSys/Cd", t.DestClrSys)

	tx := tx008(root)
	amt := tx.Set("IntrBkSttlmAmt", t.DestAmount)
	amt.Attrs = []xsd.Attr{{Name: "Ccy", Value: t.DestCurrency}}

	r := tx.Ensure("AgrdRate")
	if r.Child("UnitCcy") == nil {
		r.Set("UnitCcy", p.Currency)
	}
	if r.Child("QtdCcy") == nil {
		r.Set("QtdCcy", t.DestCurrency)
	}
	if r.Child("QtnDtTm") == nil && !t.QuoteIssued.IsZero() {
		r.Set("QtnDtTm", ids.Time(t.QuoteIssued))
	}
	if r.Child("QtId") == nil && t.QuoteID != "" {
		r.Set("QtId", t.QuoteID)
	}
	if r.Child("FXAgt") == nil && !t.FXAgent.Empty() {
		put(r, t.FXAgent.Node("FXAgt"))
	}

	tx.Remove("IntrmyAgt1")
	tx.Remove("IntrmyAgt1Acct")
	put(tx, t.SourceSAP.Node("PrvsInstgAgt1"))
	put(tx, t.SourceAcct.Node("PrvsInstgAgt1Acct"))
	put(tx, t.DestSAP.Node("IntrmyAgt2"))
	put(tx, t.DestAcct.Node("IntrmyAgt2Acct"))
	put(tx, t.DestSAP.Node("InstgAgt"))
	put(tx, rename(tx.Child("CdtrAgt"), "InstdAgt"))

	xsd.Prune(xsd.Pacs008Out, root) // fields the outbound profile marks Not Used are removed
	xsd.Canonicalize(xsd.Pacs008Out, root)
	return checked(xsd.Pacs008Out, root)
}

func checked(m xsd.Message, root *xsd.Node) ([]byte, error) {
	b := xsd.Marshal(root, m.Namespace())
	if _, err := xsd.Validate(m, b); err != nil {
		return nil, fmt.Errorf("built %s is invalid: %w", m, err)
	}
	return b, nil
}
