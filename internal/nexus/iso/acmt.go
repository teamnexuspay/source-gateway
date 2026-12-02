// SPDX-License-Identifier: Apache-2.0

package iso

import (
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// Acmt023 is the part of an acmt.023 (identification verification request: proxy or account
// resolution) that routing needs. Personal data stays in Root.
type Acmt023 struct {
	Root            *xsd.Node
	MsgID           string
	CreDtTm         string
	Assigner        Agent  // the Source PSP
	AssignerCountry string // Assgnr/Agt/FinInstnId/PstlAdr/Ctry
	Assignee        string // BIC
	VerificationID  string
	ProxyType       string
	ProxyID         string
	Account         Account
	Agent           Agent  // Vrfctn/PtyAndAcctId/Agt: the account's institution, if given
	Country         string // destination country: Vrfctn/PtyAndAcctId/Agt/FinInstnId/PstlAdr/Ctry
	PartyName       string // name comparison is not supported: must be empty
}

// Proxy reports whether this is a proxy resolution (otherwise account resolution).
func (r Acmt023) Proxy() bool { return r.ProxyID != "" }

func vrfctn023(root *xsd.Node) *xsd.Node { return root.Find("IdVrfctnReq/Vrfctn/PtyAndAcctId") }

// ReadAcmt023 reads a validated acmt.023 (inbound or outbound).
func ReadAcmt023(root *xsd.Node) Acmt023 {
	a := root.Find("IdVrfctnReq/Assgnmt")
	v := vrfctn023(root)
	return Acmt023{Root: root, MsgID: a.Value("MsgId"), CreDtTm: a.Value("CreDtTm"),
		Assigner: ReadAgent(a.Find("Assgnr/Agt")), AssignerCountry: a.Value("Assgnr/Agt/FinInstnId/PstlAdr/Ctry"),
		Assignee: a.Value("Assgne/Agt/FinInstnId/BICFI"), VerificationID: root.Value("IdVrfctnReq/Vrfctn/Id"),
		ProxyType: v.Value("Acct/Prxy/Tp/Cd"), ProxyID: v.Value("Acct/Prxy/Id"), Account: ReadAccount(v.Child("Acct")),
		Agent: ReadAgent(v.Child("Agt")), Country: v.Value("Agt/FinInstnId/PstlAdr/Ctry"), PartyName: v.Value("Pty/Nm")}
}

// Forward describes the destination leg of an acmt.023.
type Forward struct {
	Now      time.Time
	MsgID    string
	Gateway  string // BIC-11 of the gateway sending it (the new Assigner)
	Assignee Agent  // the proxy directory, the Destination IPS or the Destination PSP
	// For account verification after a proxy was resolved: the resolved account and its PSP
	// replace the proxy.
	Account *Account
	Agent   *Agent
}

// Destination builds the acmt.023 for the destination side. Only the routing changes (spec
// 11.6.3): new Message ID, the Source PSP kept as First Agent, the gateway as Assigner and the
// new Assignee (with the requesting country); Verification is copied, except that a resolved
// account replaces the proxy when the Destination PSP is asked to verify it.
func (r Acmt023) Destination(f Forward) ([]byte, error) {
	root := r.Root.Clone()
	a := root.Find("IdVrfctnReq/Assgnmt")
	a.Set("MsgId", f.MsgID)
	a.Set("CreDtTm", ids.Time(f.Now))
	put(a, r.Assigner.Node("FrstAgt"))
	put(a, wrapAgt("Assgnr", Agent{BIC: f.Gateway}, ""))
	put(a, wrapAgt("Assgne", f.Assignee, r.AssignerCountry))
	v := vrfctn023(root)
	if f.Account != nil {
		v.Remove("Acct")
		put(v, f.Account.Node("Acct"))
	}
	agt := v.Ensure("Agt/FinInstnId")
	if f.Agent != nil {
		setInstitution(agt, *f.Agent)
	} else if ReadAgent(v.Child("Agt")).Empty() {
		setInstitution(agt, f.Assignee) // the proxy directory answering for the country
	}
	xsd.Prune(xsd.Acmt023Out, root)
	xsd.Canonicalize(xsd.Acmt023Out, root)
	return checked(xsd.Acmt023Out, root)
}

// wrapAgt builds <name><Agt><FinInstnId>…[<PstlAdr><Ctry/></PstlAdr>]</FinInstnId></Agt></name>.
func wrapAgt(name string, a Agent, country string) *xsd.Node {
	n := &xsd.Node{Name: name}
	agt := a.Node("Agt")
	if country != "" {
		agt.Child("FinInstnId").Set("PstlAdr/Ctry", country)
	}
	n.Children = []*xsd.Node{agt}
	return n
}

// setInstitution replaces the identifier of a FinInstnId, keeping its name and address.
func setInstitution(f *xsd.Node, a Agent) {
	f.Remove("BICFI")
	f.Remove("ClrSysMmbId")
	f.Remove("LEI")
	src := a.Node("x").Child("FinInstnId")
	f.Children = append(src.Children, f.Children...)
}

// Acmt024 is the part of an acmt.024 (identification verification report) that routing needs.
type Acmt024 struct {
	Root           *xsd.Node
	MsgID          string
	Assigner       Agent
	Assignee       string
	OriginalID     string // the acmt.023's Verification ID
	Verified       bool
	Reason         string
	Updated        bool    // UpdtdPtyAndAcctId present
	Account        Account // the Recipient's account (proxy resolution)
	Agent          Agent   // the Recipient's PSP
	HasPartyName   bool
	HasDisplayName bool
}

// ReadAcmt024 reads a validated acmt.024 (inbound or outbound).
func ReadAcmt024(root *xsd.Node) Acmt024 {
	a := root.Find("IdVrfctnRpt/Assgnmt")
	r := root.Find("IdVrfctnRpt/Rpt")
	u := r.Child("UpdtdPtyAndAcctId")
	return Acmt024{Root: root, MsgID: a.Value("MsgId"), Assigner: ReadAgent(a.Find("Assgnr/Agt")),
		Assignee: a.Value("Assgne/Agt/FinInstnId/BICFI"), OriginalID: r.Value("OrgnlId"), Verified: r.Value("Vrfctn") == "true",
		Reason: r.Value("Rsn/Cd"), Updated: u != nil, Account: ReadAccount(u.Child("Acct")), Agent: ReadAgent(u.Child("Agt")),
		HasPartyName: u.Value("Pty/Nm") != "", HasDisplayName: u.Value("Acct/Nm") != ""}
}

// Source builds the acmt.024 for the Source IPS: only the assignment changes (gateway as
// Assigner, the Source PSP as Assignee). Names are passed on unchanged: the real name is for the
// Source PSP's screening and the display name is masked, if at all, by whoever supplied it.
func (r Acmt024) Source(now time.Time, msgID, gateway string, sourcePSP Agent) ([]byte, error) {
	root := r.Root.Clone()
	a := root.Find("IdVrfctnRpt/Assgnmt")
	a.Set("MsgId", msgID)
	a.Set("CreDtTm", ids.Time(now))
	put(a, wrapAgt("Assgnr", Agent{BIC: gateway}, ""))
	put(a, wrapAgt("Assgne", sourcePSP, ""))
	xsd.Prune(xsd.Acmt024Out, root)
	xsd.Canonicalize(xsd.Acmt024Out, root)
	return checked(xsd.Acmt024Out, root)
}

// Negative is an acmt.024 the gateway itself answers with (Vrfctn false).
type Negative struct {
	Now        time.Time
	MsgID      string
	Gateway    string
	SourcePSP  Agent
	OriginalID string
	Reason     string // ExternalVerificationReason1Code, e.g. DUPL, RC04, BNOR, AB08, NORR, DS28
}

// BuildNegativeAcmt024 builds a negative acmt.024 for the Source IPS.
func BuildNegativeAcmt024(n Negative) ([]byte, error) {
	root := &xsd.Node{Name: "Document"}
	m := root.Ensure("IdVrfctnRpt")
	a := m.Ensure("Assgnmt")
	a.Set("MsgId", n.MsgID)
	a.Set("CreDtTm", ids.Time(n.Now))
	put(a, wrapAgt("Assgnr", Agent{BIC: n.Gateway}, ""))
	put(a, wrapAgt("Assgne", n.SourcePSP, ""))
	r := m.Ensure("Rpt")
	r.Set("OrgnlId", n.OriginalID)
	r.Set("Vrfctn", "false")
	r.Set("Rsn/Cd", n.Reason)
	xsd.Canonicalize(xsd.Acmt024Out, root)
	return checked(xsd.Acmt024Out, root)
}
