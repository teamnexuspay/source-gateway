// SPDX-License-Identifier: Apache-2.0

// Package destination is the Destination Gateway module: the side of a NexusPay gateway that a
// Destination IPS operator talks to, and the keeper of the 60-second window.
//
//	M4  transformed pacs.008 to the Destination IPS          from chaincode events (role "destination")
//	M4  POST /v1/iso20022/pacs002                            Destination IPS → RecordStatus
//	M4  acmt.023 to the Destination IPS; POST /v1/iso20022/acmt024 → RecordLookupReport
//	M4  camt.056 (DS24) on timeout, leg-5 pacs.002 ACCC       from chaincode events
//	M4  pacs.028 status requests (4 min, then every 6 h up to 30 h) from chaincode events
//	M4  POST /v1/iso20022/camt029                            Destination IPS → RecordResolution
//	    the timers: ExpireDue every second (hub identity); Service Desk tickets are logged
//
// It shares nothing with the source module except package core.
package destination

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/gateway/core"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// Module is the Destination Gateway.
type Module struct {
	L       core.Ledger
	Dir     *core.Directory
	Deliver *core.Deliverer
	Log     *slog.Logger
	// HubMSP is the operator identity that runs the timers; empty disables them (run them in at
	// least one destination gateway deployment).
	HubMSP string
	// ReadAsMSP uses the operator identity to retrieve outbound messages on behalf of participants.
	ReadAsMSP string
	Interval  time.Duration
	// CloseAfter is how long after a Nexus Day ends the daily reports are closed (default 5 min).
	CloseAfter time.Duration
	Now        func() time.Time
	// Tickets, if set, forwards Service Desk tickets (e.g. to a ticketing system); they are also
	// logged and kept on the ledger (ListTickets).
	Tickets func(context.Context, model.Ticket) error
}

// Routes registers the module's endpoints.
func (m *Module) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/iso20022/pacs002", m.Dir.Require(m.pacs002, core.RoleDestination))
	mux.HandleFunc("POST /v1/iso20022/acmt024", m.Dir.Require(m.acmt024, core.RoleDestination))
	mux.HandleFunc("POST /v1/iso20022/camt029", m.Dir.Require(m.camt029, core.RoleDestination))
}

// pacs002 takes the Destination IPS's answer to a pacs.008 this gateway delivered, and acmt024
// its answer to an acmt.023. The chaincode matches each to its request (first response wins,
// the 60-second rule) and releases the result to the source side.
func (m *Module) pacs002(w http.ResponseWriter, r *http.Request) {
	core.SubmitISO(w, r, m.L, m.Log, xsd.Pacs002In, "RecordStatus", "pacs.002")
}

// camt029 is the Destination IPS's answer to a camt.056 (CNCL, RJCR or PDCR).
func (m *Module) camt029(w http.ResponseWriter, r *http.Request) {
	core.SubmitISO(w, r, m.L, m.Log, xsd.Camt029In, "RecordResolution", "camt.029")
}

func (m *Module) acmt024(w http.ResponseWriter, r *http.Request) {
	core.SubmitISO(w, r, m.L, m.Log, xsd.Acmt024In, "RecordLookupReport", "acmt.024")
}

// Run follows the chaincode events and, if HubMSP is set, runs the window timer.
func (m *Module) Run(ctx context.Context, checkpoint string) {
	if m.HubMSP != "" {
		go m.timer(ctx)
	}
	core.RunEvents(ctx, m.L, checkpoint, m.Log, func(ev model.Event) error { return m.Handle(ctx, ev) })
}

// timer calls ExpireDue every Interval. The chaincode compares deadlines with the transaction's
// own timestamp, so the outcome does not depend on this clock. Several gateways may run it:
// concurrent calls touching the same payment conflict at commit and only one takes effect.
func (m *Module) timer(ctx context.Context) {
	iv := m.Interval
	if iv <= 0 {
		iv = time.Second
	}
	t := time.NewTicker(iv)
	defer t.Stop()
	closedLive, closedDemo, lastDigest := "", "", time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := m.now()
		closedLive = m.closeDays(ctx, now, closedLive, false)
		closedDemo = m.closeDays(ctx, now, closedDemo, true)
		if now.Sub(lastDigest) >= 6*time.Hour {
			m.digest(ctx, now, false)
			m.digest(ctx, now, true)
			lastDigest = now
		}
		for _, mode := range []string{"live", "demo"} {
			for i := 0; i < 20; i++ { // drain a backlog in batches of 50
				b, err := m.L.Submit(ctx, m.HubMSP, "ExpireDueForMode", []string{"50", mode}, nil)
				if err != nil {
					if ctx.Err() == nil {
						m.Log.Warn("ExpireDue failed", "mode", mode, "err", core.SafeLogValue(err.Error()))
					}
					break
				}
				var res model.Result
				if json.Unmarshal(b, &res) != nil || res.Status != "50" {
					break
				}
			}
		}
	}
}

func (m *Module) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// closeDays publishes yesterday's reports once the Nexus Day has ended (plus CloseAfter): one
// CloseDay per IPS and FXP. Closing again is harmless: an unchanged day keeps its version.
func (m *Module) closeDays(ctx context.Context, now time.Time, closed string, demo bool) string {
	after := m.CloseAfter
	if after == 0 {
		after = 5 * time.Minute
	}
	day := model.NexusDay(now.Add(-after).Add(-24 * time.Hour))
	if day == closed {
		return closed
	}
	b, err := m.L.Evaluate(ctx, m.HubMSP, "ReportParticipants")
	if err != nil {
		m.Log.Warn("listing report participants failed", "err", core.SafeLogValue(err.Error()))
		return closed
	}
	var msps []string
	if json.Unmarshal(b, &msps) != nil {
		return closed
	}
	for _, p := range msps {
		in, _ := json.Marshal(model.CloseDayInput{Day: day, Participant: p, Demo: demo})
		if _, err := m.L.Submit(ctx, m.HubMSP, "CloseDay", []string{string(in)}, nil); err != nil {
			m.Log.Warn("closing the Nexus Day failed; retrying next tick", "day", day, "participant", core.SafeLogValue(p), "err", core.SafeLogValue(err.Error()))
			return closed
		}
	}
	m.Log.Info("Nexus Day closed", "day", day, "participants", len(msps))
	return day
}

// digest logs the unresolved payments of the last two Nexus Days (the six-hourly digest,
// information only).
func (m *Module) digest(ctx context.Context, now time.Time, demo bool) {
	mode := "live"
	if demo {
		mode = "demo"
	}
	b, err := m.L.Evaluate(ctx, m.HubMSP, "ListTransactionsForMode", model.NexusDay(now.Add(-24*time.Hour)), model.NexusDay(now), mode)
	if err != nil {
		return
	}
	var ps []model.Payment
	if json.Unmarshal(b, &ps) != nil {
		return
	}
	open := 0
	for _, p := range ps {
		if !p.Status.Final() {
			open++
		}
	}
	m.Log.Info("unresolved payments digest", "mode", mode, "open", open, "total", len(ps))
}

// Handle delivers one event's destination-side messages.
func (m *Module) Handle(ctx context.Context, ev model.Event) error {
	for _, u := range ev.Overdue {
		m.Log.Warn("NORM payment past its window: investigation follows", "uetr", core.SafeLogValue(u))
	}
	for _, t := range ev.Tickets {
		if _, served := m.Dir.Org(t.For); !served && m.HubMSP == "" {
			continue // another gateway's IPS, and this one is not the operator's
		}
		if m.Tickets != nil {
			if err := m.Tickets(ctx, t); err != nil {
				return err
			}
		}
		m.Log.Warn("Service Desk ticket", "uetr", core.SafeLogValue(t.UETR), "for", core.SafeLogValue(t.For), "reason", core.SafeLogValue(t.Reason))
	}
	for _, d := range ev.Deliveries {
		if d.Role != "destination" {
			continue
		}
		o, ok := m.Dir.Org(d.To)
		if !ok || !o.Has(core.RoleDestination) {
			continue
		}
		signer, fn, args := o.MSP, "GetOutboundForMode", []string{d.Key, eventMode(ev.Demo)}
		if m.ReadAsMSP != "" {
			signer, fn = m.ReadAsMSP, "GetOutboundForParty"
			args = []string{d.Key, o.MSP, eventMode(ev.Demo)}
		}
		xml, err := m.L.Evaluate(ctx, signer, fn, args...)
		if err != nil {
			return err
		}
		if err := m.Deliver.ISO(ctx, o, d.Kind, xml, ev.Demo); err != nil {
			var p core.Permanent
			if !errors.As(err, &p) {
				return err
			}
			m.Log.Error("destination IPS refused a message", "to", o.MSP, "kind", d.Kind, "msgId", core.SafeLogValue(d.Key), "uetr", core.SafeLogValue(d.UETR), "err", core.SafeLogValue(err.Error()))
			continue
		}
		m.Log.Info("delivered", "to", o.MSP, "kind", d.Kind, "msgId", core.SafeLogValue(d.Key), "uetr", core.SafeLogValue(d.UETR))
	}
	return nil
}

func eventMode(demo bool) string {
	if demo {
		return "demo"
	}
	return "live"
}
