// SPDX-License-Identifier: Apache-2.0

// Package iso reads and builds the Nexus ISO 20022 messages the gateways and the chaincode
// handle: it reads pacs.008 and pacs.002, transforms the source pacs.008 into the destination
// one, and builds pacs.002, camt.056 and admi.002. Every message it builds is validated against
// its outbound Nexus XSD before it is returned.
package iso

import "github.com/teamnexuspay/source-gateway/internal/nexus/xsd"

// Agent identifies a financial institution: exactly one of BIC, clearing-system member ID or LEI.
type Agent struct {
	BIC    string `json:"bic,omitempty"`
	ClrSys string `json:"clrSys,omitempty"`
	MmbID  string `json:"mmbId,omitempty"`
	LEI    string `json:"lei,omitempty"`
}

// ReadAgent reads the FinInstnId under an agent element (nil-safe).
func ReadAgent(n *xsd.Node) Agent {
	f := n.Child("FinInstnId")
	return Agent{BIC: f.Value("BICFI"), ClrSys: f.Value("ClrSysMmbId/ClrSysId/Cd"), MmbID: f.Value("ClrSysMmbId/MmbId"), LEI: f.Value("LEI")}
}

// Empty reports whether no identifier is set.
func (a Agent) Empty() bool { return a.BIC == "" && a.MmbID == "" && a.LEI == "" }

// Key is a stable identifier for directory lookups, e.g. "BIC:SRCPDEFFXXX".
func (a Agent) Key() string {
	switch {
	case a.BIC != "":
		return "BIC:" + a.BIC
	case a.MmbID != "":
		return "MMB:" + a.ClrSys + ":" + a.MmbID
	case a.LEI != "":
		return "LEI:" + a.LEI
	}
	return ""
}

// ID is the plain identifier (BIC, member ID or LEI), e.g. for pspId fields.
func (a Agent) ID() string {
	switch {
	case a.BIC != "":
		return a.BIC
	case a.MmbID != "":
		return a.MmbID
	}
	return a.LEI
}

// Node builds <name><FinInstnId>…</FinInstnId></name>.
func (a Agent) Node(name string) *xsd.Node {
	n := &xsd.Node{Name: name}
	f := n.Ensure("FinInstnId")
	switch {
	case a.BIC != "":
		f.Set("BICFI", a.BIC)
	case a.MmbID != "":
		if a.ClrSys != "" {
			f.Set("ClrSysMmbId/ClrSysId/Cd", a.ClrSys)
		}
		f.Set("ClrSysMmbId/MmbId", a.MmbID)
	case a.LEI != "":
		f.Set("LEI", a.LEI)
	}
	return n
}

// Account identifies an account by IBAN or another identifier.
type Account struct {
	IBAN  string `json:"iban,omitempty"`
	Other string `json:"other,omitempty"`
}

// ReadAccount reads <Id><IBAN>…</IBAN></Id> or <Id><Othr><Id>…</Id></Othr></Id> (nil-safe).
func ReadAccount(n *xsd.Node) Account {
	return Account{IBAN: n.Value("Id/IBAN"), Other: n.Value("Id/Othr/Id")}
}

func (a Account) Empty() bool { return a.IBAN == "" && a.Other == "" }

// Key is a stable identifier, e.g. "IBAN:DE89…" or "ID:FXPEUR0001".
func (a Account) Key() string {
	if a.IBAN != "" {
		return "IBAN:" + a.IBAN
	}
	if a.Other != "" {
		return "ID:" + a.Other
	}
	return ""
}

// Node builds <name><Id>…</Id></name>.
func (a Account) Node(name string) *xsd.Node {
	n := &xsd.Node{Name: name}
	if a.IBAN != "" {
		n.Set("Id/IBAN", a.IBAN)
	} else {
		n.Set("Id/Othr/Id", a.Other)
	}
	return n
}

func put(parent *xsd.Node, child *xsd.Node) {
	parent.Remove(child.Name)
	parent.Children = append(parent.Children, child)
}

func rename(n *xsd.Node, name string) *xsd.Node {
	c := n.Clone()
	c.Name = name
	return c
}
