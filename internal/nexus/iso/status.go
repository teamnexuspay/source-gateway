// SPDX-License-Identifier: Apache-2.0

package iso

import (
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// Pacs002 is the view of a pacs.002 status report.
type Pacs002 struct {
	Root                                          *xsd.Node
	MsgID, CreDtTm                                string
	OrgnlMsgID, OrgnlMsgNmID, OrgnlCreDtTm        string
	OrgnlInstrID, OrgnlEndToEndID, OrgnlTxID      string
	OrgnlUETR, Status, Reason, AddtlInf, SettleDt string
	InstgAgt, InstdAgt                            Agent
}

// ReadPacs002 extracts the fields from a validated pacs.002 tree.
func ReadPacs002(root *xsd.Node) Pacs002 {
	r := root.Child("FIToFIPmtStsRpt")
	t := r.Child("TxInfAndSts")
	return Pacs002{Root: root, MsgID: r.Value("GrpHdr/MsgId"), CreDtTm: r.Value("GrpHdr/CreDtTm"),
		OrgnlMsgID: t.Value("OrgnlGrpInf/OrgnlMsgId"), OrgnlMsgNmID: t.Value("OrgnlGrpInf/OrgnlMsgNmId"),
		OrgnlCreDtTm: t.Value("OrgnlGrpInf/OrgnlCreDtTm"), OrgnlInstrID: t.Value("OrgnlInstrId"),
		OrgnlEndToEndID: t.Value("OrgnlEndToEndId"), OrgnlTxID: t.Value("OrgnlTxId"), OrgnlUETR: t.Value("OrgnlUETR"),
		Status: t.Value("TxSts"), Reason: t.Value("StsRsnInf/Rsn/Cd"), AddtlInf: t.Value("StsRsnInf/AddtlInf"),
		SettleDt: t.Value("FctvIntrBkSttlmDt/Dt"),
		InstgAgt: ReadAgent(t.Child("InstgAgt")), InstdAgt: ReadAgent(t.Child("InstdAgt"))}
}

// StatusReport is what a Nexus pacs.002 (outbound) carries.
type StatusReport struct {
	MsgID           string
	Now             time.Time
	OrgnlMsgID      string // the pacs.008 this reports on, as the receiving IPS knows it
	OrgnlCreDtTm    string
	OrgnlInstrID    string
	OrgnlEndToEndID string
	OrgnlTxID       string
	UETR            string
	Status          string // ACCC, ACWP, PDNG, RJCT, BLCK
	Reason          string // ISO reason code, required for RJCT
	SettleDate      string // only for booked (accepted) payments
	InstgAgt        Agent  // the gateway
	InstdAgt        Agent  // Source PSP (leg 4) or Destination PSP (leg 5)
}

// BuildPacs002 builds an outbound pacs.002, validated against the Nexus XSD.
func BuildPacs002(s StatusReport) ([]byte, error) {
	root := &xsd.Node{Name: "Document"}
	r := root.Ensure("FIToFIPmtStsRpt")
	r.Set("GrpHdr/MsgId", s.MsgID)
	r.Set("GrpHdr/CreDtTm", ids.Time(s.Now))
	t := r.Ensure("TxInfAndSts")
	t.Set("OrgnlGrpInf/OrgnlMsgId", s.OrgnlMsgID)
	t.Set("OrgnlGrpInf/OrgnlMsgNmId", "pacs.008.001.13")
	if s.OrgnlCreDtTm != "" {
		t.Set("OrgnlGrpInf/OrgnlCreDtTm", s.OrgnlCreDtTm)
	}
	if s.OrgnlInstrID != "" {
		t.Set("OrgnlInstrId", s.OrgnlInstrID)
	}
	t.Set("OrgnlEndToEndId", s.OrgnlEndToEndID)
	if s.OrgnlTxID != "" {
		t.Set("OrgnlTxId", s.OrgnlTxID)
	}
	t.Set("OrgnlUETR", s.UETR)
	t.Set("TxSts", s.Status)
	if s.Reason != "" {
		t.Set("StsRsnInf/Rsn/Cd", s.Reason)
	}
	if s.SettleDate != "" && (s.Status == "ACCC" || s.Status == "ACWP") {
		t.Set("FctvIntrBkSttlmDt/Dt", s.SettleDate)
	}
	put(t, s.InstgAgt.Node("InstgAgt"))
	put(t, s.InstdAgt.Node("InstdAgt"))
	xsd.Canonicalize(xsd.Pacs002Out, root)
	return checked(xsd.Pacs002Out, root)
}

// Cancellation is what a Nexus camt.056 carries (sent when a high-priority payment times out).
type Cancellation struct {
	ID           string // Assgnmt/Id, a Nexus Message ID of type CA56
	Now          time.Time
	Assignor     Agent // the gateway
	Assignee     Agent // the Destination IPS
	OrgnlMsgID   string
	OrgnlCreDtTm string // required by the camt.056 XSD
	EndToEndID   string
	UETR         string
	Amount       string
	Currency     string
	SettleDate   string
	Reason       string // DS24 for a timeout
}

// BuildCamt056 builds an outbound camt.056, validated against the Nexus XSD.
func BuildCamt056(c Cancellation) ([]byte, error) {
	root := &xsd.Node{Name: "Document"}
	q := root.Ensure("FIToFIPmtCxlReq")
	a := q.Ensure("Assgnmt")
	a.Set("Id", c.ID)
	put(a.Ensure("Assgnr"), c.Assignor.Node("Agt"))
	put(a.Ensure("Assgne"), c.Assignee.Node("Agt"))
	a.Set("CreDtTm", ids.Time(c.Now))
	t := q.Ensure("Undrlyg/TxInf")
	t.Set("OrgnlGrpInf/OrgnlMsgId", c.OrgnlMsgID)
	t.Set("OrgnlGrpInf/OrgnlMsgNmId", "pacs.008.001.13")
	if c.OrgnlCreDtTm != "" {
		t.Set("OrgnlGrpInf/OrgnlCreDtTm", c.OrgnlCreDtTm)
	}
	t.Set("OrgnlEndToEndId", c.EndToEndID)
	t.Set("OrgnlUETR", c.UETR)
	amt := t.Set("OrgnlIntrBkSttlmAmt", c.Amount)
	amt.Attrs = []xsd.Attr{{Name: "Ccy", Value: c.Currency}}
	if c.SettleDate != "" {
		t.Set("OrgnlIntrBkSttlmDt", c.SettleDate)
	}
	t.Set("CxlRsnInf/Rsn/Cd", c.Reason)
	xsd.Canonicalize(xsd.Camt056Out, root)
	return checked(xsd.Camt056Out, root)
}

// Reject is what a Nexus admi.002 carries: a technical rejection after HTTP 202.
type Reject struct {
	Ref         string // Message ID of the rejected message
	Reason      string // FF02, AG09 or DS28 (Nexus never sends FF01)
	Now         time.Time
	Description string // no personal data
}

// BuildAdmi002 builds an outbound admi.002, validated against the Nexus XSD.
func BuildAdmi002(r Reject) ([]byte, error) {
	root := &xsd.Node{Name: "Document"}
	m := root.Ensure("admi.002.001.01")
	m.Set("RltdRef/Ref", r.Ref)
	m.Set("Rsn/RjctgPtyRsn", r.Reason)
	m.Set("Rsn/RjctnDtTm", ids.Time(r.Now))
	if r.Description != "" {
		d := []rune(r.Description)
		if len(d) > 350 {
			d = d[:350]
		}
		m.Set("Rsn/RsnDesc", string(d))
	}
	xsd.Canonicalize(xsd.Admi002Out, root)
	return checked(xsd.Admi002Out, root)
}
