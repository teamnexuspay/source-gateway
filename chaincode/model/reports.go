// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// NexusDayZone: a Nexus Day runs 00:00–23:59:59.999 at UTC+08:00 (spec 11.9).
var NexusDayZone = time.FixedZone("SGT", 8*3600)

// NexusDay is the YYYYMMDD Nexus Day of t.
func NexusDay(t time.Time) string { return t.In(NexusDayZone).Format("20060102") }

// DayBounds returns the first and last instant of a Nexus Day.
func DayBounds(day string) (time.Time, time.Time, error) {
	d, err := time.ParseInLocation("20060102", day, NexusDayZone)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: date must be YYYYMMDD", ErrInvalid)
	}
	return d, d.Add(24*time.Hour - time.Millisecond), nil
}

// dayKey indexes a payment by the Nexus Day Nexus accepted it on (it never moves).
func dayKey(c *Ctx, t time.Time, uetr string) string { return c.key("pday", NexusDay(t), uetr) }

// visible: the hub sees every payment, an IPS the ones it sent or received, an FXP the ones
// priced with its rates.
func (c *Ctx) visible(p Payment) bool {
	return c.isHub() || c.Caller == p.SourceIPS || c.Caller == p.DestinationIPS || (p.FXP != "" && c.Caller == p.FXP)
}

// ListTransactions returns the caller's payments accepted by Nexus from fromDate to toDate
// (Nexus Days, inclusive, at most 31): the source of the operational data feed, track and trace
// and the FXP summary. Public data only: no names, accounts or remittance information.
func ListTransactions(c *Ctx, fromDate, toDate string) ([]Payment, error) {
	from, _, err := DayBounds(fromDate)
	if err != nil {
		return nil, err
	}
	to, _, err := DayBounds(toDate)
	if err != nil {
		return nil, err
	}
	if to.Before(from) || to.Sub(from) > 30*24*time.Hour {
		return nil, fmt.Errorf("%w: BE905 RANGE_TOO_WIDE: at most 31 Nexus Days", ErrInvalid)
	}
	out := []Payment{}
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		prefix := []string{d.Format("20060102")}
		if c.Demo {
			prefix = []string{"demo", d.Format("20060102")}
		}
		kvs, err := c.S.ByPartialKey("pday", prefix, 0)
		if err != nil {
			return nil, err
		}
		for _, kv := range kvs {
			parts := strings.Split(strings.Trim(kv.Key, "\x00"), "\x00")
			var p Payment
			ok, err := c.get(c.key("payment", parts[len(parts)-1]), &p)
			if err != nil {
				return nil, err
			}
			if ok && c.visible(p) {
				out = append(out, p)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ReceivedAt.Before(out[j].ReceivedAt) })
	return out, nil
}

// ListTransactionsForParty applies the participant visibility rules while the hub queries.
func ListTransactionsForParty(c *Ctx, fromDate, toDate, party string) ([]Payment, error) {
	if party != c.Caller && !c.isHub() {
		return nil, fmt.Errorf("%w: cannot list transactions for %s", ErrForbidden, party)
	}
	partyCtx := *c
	partyCtx.Caller = party
	return ListTransactions(&partyCtx, fromDate, toDate)
}

// NexusStatus maps a ledger status to the status participants see: ACCC, RJCT, PDNG or BLCK.
func NexusStatus(p Payment) string {
	switch p.Status {
	case Accepted:
		return "ACCC"
	case Rejected, TimedOut:
		return "RJCT"
	case Blocked:
		return "BLCK"
	}
	return "PDNG"
}

// FinalAt is when the payment reached its final status (zero if open).
func FinalAt(p Payment) time.Time {
	if !p.Status.Final() || len(p.History) == 0 {
		return time.Time{}
	}
	for i := len(p.History) - 1; i >= 0; i-- {
		if p.History[i].Status == p.Status {
			return p.History[i].At
		}
	}
	return p.History[len(p.History)-1].At
}

// ---- reconciliation reports (camt.054, spec 11.9 and 11.12) ----

// Manifest describes a published report (no personal data); the file itself is in the
// participant's private collection.
type Manifest struct {
	Demo            bool           `json:"demo,omitempty"`
	ManifestVersion string         `json:"manifestVersion"`
	ReportType      string         `json:"reportType"` // CAMT054 (IPS) or FXPTXN (FXP)
	Participant     string         `json:"participant"`
	ParticipantMSP  string         `json:"participantMsp"`
	NexusDay        string         `json:"nexusDay"`
	CloseVersion    int            `json:"closeVersion"`
	GeneratedAt     time.Time      `json:"generatedAt"`
	PeriodStart     time.Time      `json:"periodStart"`
	PeriodEnd       time.Time      `json:"periodEnd"`
	DataAsOf        time.Time      `json:"dataAsOf"`
	FileCount       int            `json:"fileCount"`
	TotalRecords    int            `json:"totalRecords"`
	Totals          map[string]int `json:"totals"`
	Files           []ReportFile   `json:"files"`
	ContentHash     string         `json:"contentHash"` // SHA-256 without header and times: detects real changes
}

// ReportFile is one file of a report.
type ReportFile struct {
	Sequence  int        `json:"sequence"`
	Name      string     `json:"name"`
	Records   int        `json:"records"`
	SizeBytes int        `json:"sizeBytes"`
	Checksums []Checksum `json:"checksums"`
}

// Checksum of a file.
type Checksum struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

// CloseDayInput is CloseDay's argument: one participant per transaction, so each transaction
// reads only that participant's private collection (its peers and the hub's can endorse it).
type CloseDayInput struct {
	Day         string `json:"nexusDay"`
	Participant string `json:"participantMsp"` // an IPS or an FXP
	Demo        bool   `json:"demo,omitempty"`
}

// CloseDay builds the participant's report for a closed Nexus Day (hub only). Calling it again
// publishes a new close version only if the content changed: corrections are new versions,
// never edits (spec 11.9).
func CloseDay(c *Ctx, in CloseDayInput) (Manifest, error) {
	c.Demo = in.Demo
	if err := c.requireHub(); err != nil {
		return Manifest{}, err
	}
	start, end, err := DayBounds(in.Day)
	if err != nil {
		return Manifest{}, err
	}
	if !c.Now.After(end) {
		return Manifest{}, fmt.Errorf("%w: BE902 REPORT_NOT_READY: Nexus Day %s has not ended", ErrInvalid, in.Day)
	}
	ips, isIPS, err := c.countryOfIPS(in.Participant)
	if err != nil {
		return Manifest{}, err
	}
	f, isFXP, err := c.fxp(in.Participant)
	if err != nil {
		return Manifest{}, err
	}
	if !isIPS && !isFXP {
		return Manifest{}, fmt.Errorf("%w: %s is neither an IPS nor an FXP", ErrInvalid, in.Participant)
	}
	hub := &Ctx{S: c.S, Now: c.Now, TxID: c.TxID, Caller: c.Caller, Demo: in.Demo}
	pays, err := ListTransactions(hub, in.Day, in.Day)
	if err != nil {
		return Manifest{}, err
	}
	typ, account, gateway := "CAMT054", ips.IPSAgent.ID(), ips.GatewayID
	if !isIPS {
		typ, account = "FXPTXN", f.Agent.ID()
	}
	var entries []iso.Entry
	totals := map[string]int{}
	for _, p := range pays {
		var e iso.Entry
		var ok bool
		switch {
		case isIPS && (p.SourceIPS == in.Participant || p.DestinationIPS == in.Participant):
			e, ok, err = c.ipsEntry(p, in.Participant)
		case !isIPS && p.FXP == in.Participant && p.Status == Accepted:
			e, ok, err = c.fxpEntry(p)
		}
		if err != nil {
			return Manifest{}, err
		}
		if ok {
			entries = append(entries, e)
			totals[e.Status]++
			if gateway == "" {
				if k, err := GetCountry(c, p.SourceCountry); err == nil {
					gateway = k.GatewayID
				}
			}
		}
	}
	if gateway == "" { // an FXP with no payments that day
		if ks, err := ListCountries(c); err == nil && len(ks) > 0 {
			gateway = ks[0].GatewayID
		}
	}
	if typ == "FXPTXN" {
		totals = map[string]int{"ACCC": totals["ACCC"]}
	} else {
		for _, s := range []string{"ACCC", "RJCT", "PDNG", "BLCK"} {
			totals[s] += 0
		}
	}
	mkey := c.key("manifest", typ, in.Participant, in.Day)
	var prev Manifest
	hasPrev, err := c.get(mkey, &prev)
	if err != nil {
		return Manifest{}, err
	}
	version := prev.CloseVersion + 1
	msgID, err := ids.NewMessageID(c.Now, ids.TypeCamt054, '1', gateway, c.TxID, typ, in.Participant, in.Day)
	if err != nil {
		return Manifest{}, err
	}
	short := account
	if len(short) > 8 {
		short = short[:8]
	}
	x, err := iso.BuildCamt054(iso.Report{MsgID: msgID, NotificationID: fmt.Sprintf("NXRECON-%s-%s", short, in.Day),
		Now: c.Now, From: start, To: end, Account: account, Entries: entries})
	if err != nil {
		return Manifest{}, err
	}
	content := sha256.Sum256(contentOnly(x))
	sum256, sum512 := sha256.Sum256(x), sha512.Sum512(x)
	if hasPrev && prev.ContentHash == hex.EncodeToString(content[:]) {
		return prev, nil // nothing changed: no new version
	}
	modePrefix := ""
	if in.Demo {
		modePrefix = "DEMO_"
	}
	name := fmt.Sprintf("NEXUS_%s%s_%s_%s_v%d_1.xml", modePrefix, typ, account, in.Day, version)
	m := Manifest{Demo: in.Demo, ManifestVersion: "1.0", ReportType: typ, Participant: account, ParticipantMSP: in.Participant, NexusDay: in.Day,
		CloseVersion: version, GeneratedAt: c.Now, PeriodStart: start.UTC(), PeriodEnd: end.UTC(), DataAsOf: c.Now, FileCount: 1,
		TotalRecords: len(entries), Totals: totals, Files: []ReportFile{{Sequence: 1, Name: name, Records: len(entries), SizeBytes: len(x),
			Checksums: []Checksum{{"SHA512", hex.EncodeToString(sum512[:])}, {"SHA256", hex.EncodeToString(sum256[:])}}}},
		ContentHash: hex.EncodeToString(content[:])}
	if err := c.S.PutPrivateData(Collection(in.Participant), c.key("report", name), x); err != nil {
		return Manifest{}, err
	}
	return m, c.put(mkey, m)
}

// contentOnly drops the message header and creation times, so an unchanged day keeps its
// version however often it is closed again.
var volatile = regexp.MustCompile(`<MsgId>[0-9]{8}NXCA54[^<]*</MsgId>|<CreDtTm>[^<]*</CreDtTm>`)

func contentOnly(x []byte) []byte { return volatile.ReplaceAll(x, nil) }

func (c *Ctx) ipsEntry(p Payment, ips string) (iso.Entry, bool, error) {
	outgoing := p.SourceIPS == ips
	msgID := p.SourceMsgID
	if !outgoing {
		msgID = p.DestMsgID
	}
	b, err := c.S.GetPrivateData(Collection(ips), c.key("msg", msgID))
	if err != nil || b == nil {
		return iso.Entry{}, false, err
	}
	m := xsd.Pacs008In
	if !outgoing {
		m = xsd.Pacs008Out
	}
	root, err := xsd.Validate(m, b)
	if err != nil {
		return iso.Entry{}, false, err
	}
	x := iso.ReadPacs008(root)
	e := iso.Entry{Amount: x.Amount, Currency: x.Currency, Credit: !outgoing, Status: NexusStatus(p), Return: x.LocalInstrument == "RTR",
		MsgID: msgID, InstrID: x.InstrID, EndToEndID: x.EndToEndID, UETR: p.UETR, TxID: x.TxID,
		InstdAmount: x.InstdAmount, InstdCurrency: x.InstdCurrency, SourceCurrency: p.SourceCurrency, TargetCurrency: x.QtdCcy,
		Rate: x.Rate, DebtorAccount: x.DbtrAcct, CreditorAccount: x.CdtrAcct}
	if e.InstdAmount == "" {
		e.InstdAmount, e.InstdCurrency = x.Amount, x.Currency
	}
	if e.TargetCurrency == "" {
		e.TargetCurrency = p.DestCurrency
	}
	if e.TargetCurrency == "" {
		e.TargetCurrency = x.Currency
	}
	if e.Rate == "" {
		e.Rate = "1"
	}
	if s := NexusStatus(p); s == "ACCC" || s == "BLCK" {
		e.BookedAt = FinalAt(p)
	}
	e.SourcePSPFee = iso.Charge{Amount: "0", Currency: p.SourceCurrency, Agent: p.SourcePSP}
	e.DestPSPFee = iso.Charge{Amount: "0", Currency: e.TargetCurrency, Agent: p.DestinationPSP}
	for _, ch := range x.Charges {
		switch ch.Agent {
		case p.SourcePSP:
			e.SourcePSPFee = ch
		case p.DestinationPSP:
			e.DestPSPFee = ch
		}
	}
	if e.DebtorAccount.Empty() {
		e.DebtorAccount = iso.Account{Other: "NOTPROVIDED"}
	}
	if e.CreditorAccount.Empty() {
		e.CreditorAccount = iso.Account{Other: "NOTPROVIDED"}
	}
	return e, true, nil
}

// fxpEntry is a completed payment from the FXP's side: the source amount it received into its
// account at the Source SAP, paid out from its account at the Destination SAP.
func (c *Ctx) fxpEntry(p Payment) (iso.Entry, bool, error) {
	var q Quote
	if _, err := c.get(c.key("quote", p.QuoteID), &q); err != nil {
		return iso.Entry{}, false, err
	}
	e := iso.Entry{Amount: p.SourceAmount, Currency: p.SourceCurrency, Credit: true, Status: "ACCC", BookedAt: FinalAt(p),
		MsgID: p.SourceMsgID, InstrID: p.InstrID, EndToEndID: p.EndToEndID, UETR: p.UETR, TxID: p.TxID,
		InstdAmount: p.DestAmount, InstdCurrency: p.DestCurrency, SourceCurrency: p.SourceCurrency, TargetCurrency: p.DestCurrency,
		Rate: p.Rate, Return: p.ReturnOf != "",
		SourcePSPFee:  iso.Charge{Amount: "0", Currency: p.SourceCurrency, Agent: p.SourcePSP},
		DestPSPFee:    iso.Charge{Amount: p.DestFee, Currency: p.DestCurrency, Agent: p.DestinationPSP},
		DebtorAccount: q.IntrmyAgt2Acct, CreditorAccount: q.IntrmyAgt1Acct}
	if e.DestPSPFee.Amount == "" {
		e.DestPSPFee.Amount = "0"
	}
	if e.DebtorAccount.Empty() || e.CreditorAccount.Empty() {
		e.DebtorAccount, e.CreditorAccount = iso.Account{Other: "NOTPROVIDED"}, iso.Account{Other: "NOTPROVIDED"}
	}
	return e, true, nil
}

// GetManifest returns the latest manifest of a report (the hub or the report's participant).
func GetManifest(c *Ctx, typ, participant, day string) (Manifest, error) {
	if !c.isHub() && c.Caller != participant {
		return Manifest{}, fmt.Errorf("%w: report of %s", ErrForbidden, participant)
	}
	if _, _, err := DayBounds(day); err != nil {
		return Manifest{}, err
	}
	var m Manifest
	ok, err := c.get(c.key("manifest", typ, participant, day), &m)
	if err != nil {
		return m, err
	}
	if !ok {
		return m, fmt.Errorf("%w: BE901 REPORT_NOT_FOUND", ErrNotFound)
	}
	return m, nil
}

// GetManifestForParty lets the hub read a report only for the authenticated participant.
func GetManifestForParty(c *Ctx, typ, participant, day string) (Manifest, error) {
	m, err := GetManifest(c, typ, participant, day)
	if err != nil {
		return Manifest{}, err
	}
	if m.ParticipantMSP != participant {
		return Manifest{}, fmt.Errorf("%w: report participant mismatch", ErrForbidden)
	}
	return m, nil
}

// GetReportFile returns a report file from the caller's own private collection.
func GetReportFile(c *Ctx, name string) ([]byte, error) {
	return GetReportFileFor(c, c.Caller, name)
}

// GetReportFileFor allows the hub identity to retrieve a participant's report from its PDC.
func GetReportFileFor(c *Ctx, participant, name string) ([]byte, error) {
	if participant != c.Caller && !c.isHub() {
		return nil, fmt.Errorf("%w: report file belongs to %s", ErrForbidden, participant)
	}
	b, err := c.S.GetPrivateData(Collection(participant), c.key("report", name))
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, fmt.Errorf("%w: report file %s", ErrNotFound, name)
	}
	return b, nil
}

// ReportParticipants lists the organisations that get a daily report: every IPS and FXP (hub).
func ReportParticipants(c *Ctx) ([]string, error) {
	if err := c.requireHub(); err != nil {
		return nil, err
	}
	ks, err := ListCountries(c)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, k := range ks {
		out = append(out, k.IPSMSP)
	}
	kvs, err := c.S.ByPartialKey("fxp", nil, 0)
	if err != nil {
		return nil, err
	}
	for _, kv := range kvs {
		var f FXP
		if err := jsonUnmarshal(kv.Value, &f); err != nil {
			return nil, err
		}
		out = append(out, f.MSP)
	}
	return out, nil
}
