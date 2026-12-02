// SPDX-License-Identifier: Apache-2.0

package iso

import (
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// Pacs028 is a payment status request.
type Pacs028 struct {
	Root                                 *xsd.Node
	MsgID, CreDtTm                       string
	OrgnlUETR, OrgnlEndToEndID, StsReqID string
}

// ReadPacs028 reads a validated pacs.028.
func ReadPacs028(root *xsd.Node) Pacs028 {
	r := root.Child("FIToFIPmtStsReq")
	t := r.Child("TxInf")
	return Pacs028{Root: root, MsgID: r.Value("GrpHdr/MsgId"), CreDtTm: r.Value("GrpHdr/CreDtTm"),
		OrgnlUETR: t.Value("OrgnlUETR"), OrgnlEndToEndID: t.Value("OrgnlEndToEndId"), StsReqID: t.Value("StsReqId")}
}

// StatusRequest is a pacs.028 Nexus sends to a Destination IPS to chase a payment.
type StatusRequest struct {
	MsgID, UETR, EndToEndID, InstrID, TxID string
	Now                                    time.Time
}

// BuildPacs028 builds an outbound pacs.028, validated against the Nexus XSD.
func BuildPacs028(s StatusRequest) ([]byte, error) {
	root := &xsd.Node{Name: "Document"}
	r := root.Ensure("FIToFIPmtStsReq")
	r.Set("GrpHdr/MsgId", s.MsgID)
	r.Set("GrpHdr/CreDtTm", ids.Time(s.Now))
	t := r.Ensure("TxInf")
	if s.InstrID != "" {
		t.Set("OrgnlInstrId", s.InstrID)
	}
	t.Set("OrgnlEndToEndId", s.EndToEndID)
	if s.TxID != "" {
		t.Set("OrgnlTxId", s.TxID)
	}
	t.Set("OrgnlUETR", s.UETR)
	xsd.Canonicalize(xsd.Pacs028Out, root)
	return checked(xsd.Pacs028Out, root)
}

// Camt029 is a resolution of investigation: the Destination IPS's answer to a camt.056.
type Camt029 struct {
	Root         *xsd.Node
	ID, CreDtTm  string
	Assigner     Agent
	Confirmation string // Sts/Conf: CNCL (cancelled), RJCR (cancellation refused), PDCR (pending)
	OrgnlUETR    string
	OrgnlMsgID   string
}

// ReadCamt029 reads a validated camt.029.
func ReadCamt029(root *xsd.Node) Camt029 {
	r := root.Child("RsltnOfInvstgtn")
	t := r.Find("CxlDtls/TxInfAndSts")
	return Camt029{Root: root, ID: r.Value("Assgnmt/Id"), CreDtTm: r.Value("Assgnmt/CreDtTm"),
		Assigner: ReadAgent(r.Find("Assgnmt/Assgnr/Agt")), Confirmation: r.Value("Sts/Conf"),
		OrgnlUETR: t.Value("OrgnlUETR"), OrgnlMsgID: t.Value("OrgnlGrpInf/OrgnlMsgId")}
}
