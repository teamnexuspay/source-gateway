// SPDX-License-Identifier: Apache-2.0

package iso

import (
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// Entry is one payment in a camt.054 reconciliation report.
type Entry struct {
	Amount, Currency string
	Credit           bool
	Status           string    // ACCC, RJCT, PDNG, BLCK
	BookedAt         time.Time // ACCC and BLCK
	Return           bool      // LclInstrm RTR: bank transaction family RRCT
	MsgID, InstrID   string
	EndToEndID, UETR string
	TxID             string
	InstdAmount      string
	InstdCurrency    string
	SourceCurrency   string
	TargetCurrency   string
	Rate             string
	SourcePSPFee     Charge
	DestPSPFee       Charge
	DebtorAccount    Account
	CreditorAccount  Account
}

// Report is a camt.054 for one participant and one Nexus Day.
type Report struct {
	MsgID, NotificationID string
	Now, From, To         time.Time
	Account               string // the participant's identifier (BIC)
	Entries               []Entry
}

// BuildCamt054 builds an outbound camt.054, validated against the Nexus XSD.
func BuildCamt054(r Report) ([]byte, error) {
	root := &xsd.Node{Name: "Document"}
	m := root.Ensure("BkToCstmrDbtCdtNtfctn")
	m.Set("GrpHdr/MsgId", r.MsgID)
	m.Set("GrpHdr/CreDtTm", ids.Time(r.Now))
	n := m.Ensure("Ntfctn")
	n.Set("Id", r.NotificationID)
	n.Set("CreDtTm", ids.Time(r.Now))
	n.Set("FrToDt/FrDtTm", ids.Time(r.From))
	n.Set("FrToDt/ToDtTm", ids.Time(r.To))
	n.Set("Acct/Id/Othr/Id", r.Account)
	tot, cr, db := new(big.Rat), new(big.Rat), new(big.Rat)
	ncr, ndb := 0, 0
	for _, e := range r.Entries {
		a, _ := new(big.Rat).SetString(e.Amount)
		if a == nil {
			a = new(big.Rat)
		}
		tot.Add(tot, a)
		if e.Credit {
			cr.Add(cr, a)
			ncr++
		} else {
			db.Add(db, a)
			ndb++
		}
	}
	s := n.Ensure("TxsSummry")
	s.Set("TtlNtries/NbOfNtries", strconv.Itoa(len(r.Entries)))
	s.Set("TtlNtries/Sum", decimal(tot))
	s.Set("TtlCdtNtries/NbOfNtries", strconv.Itoa(ncr))
	s.Set("TtlCdtNtries/Sum", decimal(cr))
	s.Set("TtlDbtNtries/NbOfNtries", strconv.Itoa(ndb))
	s.Set("TtlDbtNtries/Sum", decimal(db))
	for _, e := range r.Entries {
		x := &xsd.Node{Name: "Ntry"}
		amt := x.Set("Amt", e.Amount)
		amt.Attrs = []xsd.Attr{{Name: "Ccy", Value: e.Currency}}
		x.Set("CdtDbtInd", map[bool]string{true: "CRDT", false: "DBIT"}[e.Credit])
		x.Set("Sts/Prtry", e.Status)
		if !e.BookedAt.IsZero() {
			x.Set("BookgDt/DtTm", ids.Time(e.BookedAt))
		}
		x.Set("BkTxCd/Domn/Cd", "PMNT")
		x.Set("BkTxCd/Domn/Fmly/Cd", map[bool]string{true: "RRCT", false: "IRCT"}[e.Return])
		x.Set("BkTxCd/Domn/Fmly/SubFmlyCd", "XBCT")
		t := x.Ensure("NtryDtls/TxDtls")
		t.Set("Refs/MsgId", e.MsgID)
		if e.InstrID != "" {
			t.Set("Refs/InstrId", e.InstrID)
		}
		t.Set("Refs/EndToEndId", e.EndToEndID)
		t.Set("Refs/UETR", e.UETR)
		if e.TxID != "" {
			t.Set("Refs/TxId", e.TxID)
		}
		ia := t.Set("AmtDtls/InstdAmt/Amt", e.InstdAmount)
		ia.Attrs = []xsd.Attr{{Name: "Ccy", Value: e.InstdCurrency}}
		ta := t.Set("AmtDtls/TxAmt/Amt", e.Amount)
		ta.Attrs = []xsd.Attr{{Name: "Ccy", Value: e.Currency}}
		t.Set("AmtDtls/TxAmt/CcyXchg/SrcCcy", e.SourceCurrency)
		t.Set("AmtDtls/TxAmt/CcyXchg/TrgtCcy", e.TargetCurrency)
		t.Set("AmtDtls/TxAmt/CcyXchg/XchgRate", strings.TrimRight(strings.TrimRight(e.Rate, "0"), "."))
		for _, ch := range []Charge{e.SourcePSPFee, e.DestPSPFee} {
			rc := &xsd.Node{Name: "Rcrd"}
			a := rc.Set("Amt", ch.Amount)
			a.Attrs = []xsd.Attr{{Name: "Ccy", Value: ch.Currency}}
			rc.Children = append(rc.Children, ch.Agent.Node("Agt"))
			t.Ensure("Chrgs").Children = append(t.Ensure("Chrgs").Children, rc)
		}
		p := t.Ensure("RltdPties")
		p.Children = append(p.Children, e.DebtorAccount.Node("DbtrAcct"), e.CreditorAccount.Node("CdtrAcct"))
		if e.Return {
			t.Set("LclInstrm/Cd", "RTR")
		}
		n.Children = append(n.Children, x)
	}
	xsd.Canonicalize(xsd.Camt054Out, root)
	return checked(xsd.Camt054Out, root)
}

func decimal(r *big.Rat) string {
	s := r.FloatString(5)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" {
		return "0"
	}
	return s
}
