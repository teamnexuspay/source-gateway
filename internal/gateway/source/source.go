// SPDX-License-Identifier: Apache-2.0

// Package source is the Source Gateway module: the side of a NexusPay gateway that a Source IPS
// operator (and the FXPs) talk to.
//
//	M2  POST /v1/iso20022/pacs008                     Source IPS → gateway → SubmitPayment
//	    POST /v1/iso20022/acmt023                     Source IPS → SubmitLookup (proxy / account)
//	    POST /v1/iso20022/pacs028                     Source IPS → RequestStatus (answered with pacs.002)
//	    GET  /v1/quotes                               Source IPS (for its PSP) → CreateQuotes
//	    GET  /v1/fee-formulas/destination-agent-fee/{country}/{currency}
//	    GET  /v1/fees-and-amounts/…                   Source IPS, for a PSP doing its own FX
//	M8  /v1/rates, /v1/tiers, /v1/relationships/…      FXP APIs (fxp.go)
//	M2  pacs.002, acmt.024, admi.002 to the Source IPS from chaincode events (role "source")
//	    PAYMENT_COMPLETED to the FXP                  from chaincode events (spec 11.11)
//
// It shares nothing with the destination module except package core: the two meet only on the
// ledger, so either can be deployed alone.
package source

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/gateway/core"
	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/money"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// Module is the Source Gateway.
type Module struct {
	L       core.Ledger
	Dir     *core.Directory
	Deliver *core.Deliverer
	Log     *slog.Logger
	Now     func() time.Time
}

// Routes registers the module's endpoints.
func (m *Module) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/iso20022/pacs008", m.Dir.Require(m.pacs008, core.RoleSource))
	mux.HandleFunc("POST /v1/iso20022/acmt023", m.Dir.Require(m.acmt023, core.RoleSource))
	mux.HandleFunc("POST /v1/iso20022/pacs028", m.Dir.Require(m.pacs028, core.RoleSource))
	mux.HandleFunc("GET /v1/quotes", m.Dir.Require(m.quotes, core.RoleSource))
	mux.HandleFunc("GET /v1/fee-formulas/destination-agent-fee/{country}/{currency}", m.Dir.Require(m.feeFormula, core.RoleSource))
	mux.HandleFunc("GET /v1/fees-and-amounts/{src}/{srcCcy}/{dst}/{dstCcy}/{amtCcy}/{amount}/{rate}", m.Dir.Require(m.feesAndAmounts, core.RoleSource))
	m.fxpRoutes(mux)
}

// pacs008 takes the Source IPS's payment and acmt023 its proxy or account lookup. The XML is
// schema-checked here (400 if invalid, so a malformed message never reaches the ledger); the
// rules run in the chaincode, and 202 is returned once the transaction is committed. The outcome
// comes back on the IPS's own endpoint: pacs.002 or acmt.024 (admi.002 for a technical failure).
func (m *Module) pacs008(w http.ResponseWriter, r *http.Request) {
	core.SubmitISO(w, r, m.L, m.Log, xsd.Pacs008In, "SubmitPayment", "pacs.008")
}

// pacs028 is the Source IPS's status request: answered with a pacs.002 from the ledger.
func (m *Module) pacs028(w http.ResponseWriter, r *http.Request) {
	core.SubmitISO(w, r, m.L, m.Log, xsd.Pacs028In, "RequestStatus", "pacs.028")
}

func (m *Module) acmt023(w http.ResponseWriter, r *http.Request) {
	core.SubmitISO(w, r, m.L, m.Log, xsd.Acmt023In, "SubmitLookup", "acmt.023")
}

// QuoteView is one quote in the Quotes API shape (spec 11.8.3).
type QuoteView struct {
	QuoteID        string         `json:"quoteId"`
	Issued         string         `json:"issuedDateTime"`
	Expiry         string         `json:"expiryDateTime"`
	FXPIDType      string         `json:"fxpFinInstIdType"`
	FXPID          string         `json:"fxpFinInstId"`
	Rate           string         `json:"exchangeRate"`
	DebtorAgent    map[string]any `json:"debtorAgent"`
	IntrmyAgt1     iso.Agent      `json:"intermediaryAgent1"`
	IntrmyAgt1Acct iso.Account    `json:"intermediaryAgent1Account"`
	IntrmyAgt2     iso.Agent      `json:"intermediaryAgent2"`
	IntrmyAgt2Acct iso.Account    `json:"intermediaryAgent2Account"`
	CreditorAgent  map[string]any `json:"creditorAgent"`
}

func idType(a iso.Agent) string {
	switch {
	case a.BIC != "":
		return "BICFI"
	case a.LEI != "":
		return "LEI"
	}
	return "OTHER"
}

// ToView converts a ledger quote to the API shape.
func ToView(q model.Quote) QuoteView {
	a := q.Amounts
	return QuoteView{QuoteID: q.QuoteID, Issued: q.Issued.UTC().Format("2006-01-02T15:04:05.000Z"), Expiry: q.Expiry.UTC().Format("2006-01-02T15:04:05.000Z"),
		FXPIDType: idType(q.FXPAgent), FXPID: q.FXPAgent.ID(), Rate: a.Rate,
		DebtorAgent: map[string]any{"interbankSettlementAmount": map[string]any{"currency": a.SourceCurrency, "amount": a.SourceInterbank, "cappedToMaxAmount": q.Capped}},
		IntrmyAgt1:  q.IntrmyAgt1, IntrmyAgt1Acct: q.IntrmyAgt1Acct, IntrmyAgt2: q.IntrmyAgt2, IntrmyAgt2Acct: q.IntrmyAgt2Acct,
		CreditorAgent: map[string]any{
			"interbankSettlementAmount": map[string]string{"currency": a.DestinationCurrency, "amount": a.DestInterbank},
			"chargesAmount":             map[string]string{"currency": a.DestinationCurrency, "amount": a.DestinationFee},
			"creditorAccountAmount":     a.Credited,
		}}
}

// quotes answers GET /v1/quotes. Quotes are written to the ledger (so the payment can be checked
// against them), hence a submitted transaction rather than a query.
func (m *Module) quotes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := model.QuoteRequest{Corridor: model.Corridor{SourceCountry: q.Get("sourceCountry"), SourceCurrency: q.Get("sourceCurrency"),
		DestinationCountry: q.Get("destinationCountry"), DestinationCurrency: q.Get("destinationCurrency")},
		AmountCurrency: q.Get("amountCurrency"), Amount: q.Get("amount")}
	psp, ok := agentFrom(q)
	if !ok {
		core.APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "finInstIdType (BICFI, LEI or OTHER) and finInstId are required")
		return
	}
	req.SourcePSP = psp
	arg, _ := json.Marshal(req)
	b, err := m.L.Submit(r.Context(), core.Caller(r).MSP, "CreateQuotes", []string{string(arg)}, nil)
	if err != nil {
		core.LedgerError(w, err)
		return
	}
	var resp model.QuoteResponse
	if err := json.Unmarshal(b, &resp); err != nil {
		core.LedgerError(w, err)
		return
	}
	out := map[string]any{"quoteRequestId": resp.RequestID, "sourceCountry": req.SourceCountry, "sourceCurrency": req.SourceCurrency,
		"destinationCountry": req.DestinationCountry, "destinationCurrency": req.DestinationCurrency,
		"amountCurrency": req.AmountCurrency, "amount": req.Amount}
	views := []QuoteView{}
	for _, x := range resp.Quotes {
		views = append(views, ToView(x))
	}
	out["quotes"] = views
	core.JSON(w, http.StatusOK, out)
}

func agentFrom(q url.Values) (iso.Agent, bool) {
	id := q.Get("finInstId")
	if id == "" {
		return iso.Agent{}, false
	}
	switch q.Get("finInstIdType") {
	case "BICFI":
		return iso.Agent{BIC: id}, true
	case "LEI":
		return iso.Agent{LEI: id}, true
	case "OTHER":
		return iso.Agent{MmbID: id}, true
	}
	return iso.Agent{}, false
}

// feeFormula is GET /v1/fee-formulas/destination-agent-fee/{country}/{currency}: the formula,
// valid until the next 23:59:59+08:00 boundary (spec 11.8.3).
func (m *Module) feeFormula(w http.ResponseWriter, r *http.Request) {
	b, err := m.L.Evaluate(r.Context(), core.Caller(r).MSP, "GetFeeFormula", r.PathValue("country"), r.PathValue("currency"))
	if err != nil {
		core.LedgerError(w, err)
		return
	}
	var f money.FeeFormula
	if err := json.Unmarshal(b, &f); err != nil {
		core.LedgerError(w, err)
		return
	}
	out := map[string]any{"countryCode": f.Country, "validTo": validTo(m.Now())}
	if f.Nominal != "" {
		out["nominalFee"] = map[string]string{"amount": f.Nominal, "currency": f.Currency}
	}
	if f.Percentage != "" {
		out["percentageFee"] = f.Percentage
	}
	core.Cached(w, r, out)
}

var sgt = time.FixedZone("+08:00", 8*3600)

func validTo(now time.Time) string {
	t := now.In(sgt)
	return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, sgt).Format("2006-01-02T15:04:05-07:00")
}

// feesAndAmounts is GET /v1/fees-and-amounts/{src}/{srcCcy}/{dst}/{dstCcy}/{amtCcy}/{amount}/{rate}
// for a Source PSP that is its own FXP: stateless, no quote ID (spec 11.8.3).
func (m *Module) feesAndAmounts(w http.ResponseWriter, r *http.Request) {
	psp, ok := agentFrom(r.URL.Query())
	if !ok {
		core.APIError(w, http.StatusBadRequest, "BE019", "INVALID_REQUEST", "finInstIdType (BICFI, LEI or OTHER) and finInstId are required")
		return
	}
	req := model.FeesAndAmountsRequest{Corridor: model.Corridor{SourceCountry: r.PathValue("src"), SourceCurrency: r.PathValue("srcCcy"),
		DestinationCountry: r.PathValue("dst"), DestinationCurrency: r.PathValue("dstCcy")},
		AmountCurrency: r.PathValue("amtCcy"), Amount: r.PathValue("amount"), Rate: r.PathValue("rate"), SourcePSP: psp}
	arg, _ := json.Marshal(req)
	b, err := m.L.Evaluate(r.Context(), core.Caller(r).MSP, "FeesAndAmounts", string(arg))
	if err != nil {
		core.LedgerError(w, err)
		return
	}
	var a money.Amounts
	if err := json.Unmarshal(b, &a); err != nil {
		core.LedgerError(w, err)
		return
	}
	core.JSON(w, http.StatusOK, map[string]any{
		"exchangeRate": a.Rate,
		"debtorAgent":  map[string]any{"interbankSettlementAmount": map[string]string{"amount": a.SourceInterbank, "currency": a.SourceCurrency}},
		"creditorAgent": map[string]any{
			"interbankSettlementAmount": map[string]string{"amount": a.DestInterbank, "currency": a.DestinationCurrency},
			"chargesAmount":             map[string]string{"amount": a.DestinationFee, "currency": a.DestinationCurrency},
			"creditorAccountAmount":     a.Credited,
		}})
}

// Run follows the chaincode events and delivers what is addressed to the source side.
func (m *Module) Run(ctx context.Context, checkpoint string) {
	core.RunEvents(ctx, m.L, checkpoint, m.Log, func(ev model.Event) error { return m.Handle(ctx, ev) })
}

// Handle delivers one event's source-side messages and FXP notifications. A refusal by the
// receiver (4xx) is logged and not retried; anything else is retried by RunEvents.
func (m *Module) Handle(ctx context.Context, ev model.Event) error {
	for _, d := range ev.Deliveries {
		if d.Role != "source" {
			continue
		}
		o, ok := m.Dir.Org(d.To)
		if !ok || !o.Has(core.RoleSource) {
			continue // another gateway serves this IPS
		}
		xml, err := m.L.Evaluate(ctx, o.MSP, "GetOutboundForMode", d.Key, eventMode(ev.Demo))
		if err != nil {
			return err
		}
		if err := m.Deliver.ISO(ctx, o, d.Kind, xml, ev.Demo); err != nil {
			if !permanent(err) {
				return err
			}
			m.Log.Error("source IPS refused a message", "to", o.MSP, "kind", d.Kind, "msgId", core.SafeLogValue(d.Key), "uetr", core.SafeLogValue(d.UETR), "err", core.SafeLogValue(err.Error()))
			continue
		}
		m.Log.Info("delivered", "to", o.MSP, "kind", d.Kind, "msgId", core.SafeLogValue(d.Key), "uetr", core.SafeLogValue(d.UETR))
	}
	for _, n := range ev.Notifications {
		o, ok := m.Dir.Org(n.FXP)
		if !ok || !o.Has(core.RoleFXP) {
			continue
		}
		body := core.PaymentCompleted{EventType: "PAYMENT_COMPLETED", EventTime: m.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
			UETR: n.UETR, CompletedAt: n.CompletedAt, Rate: n.Rate, RateID: n.RateID,
			Source:      core.CallbackParty{Currency: n.SourceCurrency, Amount: n.SourceAmount, PSPID: n.SourcePSP},
			Destination: core.CallbackParty{Currency: n.DestinationCurrency, Amount: n.DestinationAmount, PSPID: n.DestinationPSP}}
		if err := m.Deliver.NotifyFXPDemo(ctx, o, body, m.Now(), ev.Demo); err != nil {
			if !permanent(err) {
				return err
			}
			m.Log.Error("FXP refused a payment notification", "fxp", o.MSP, "uetr", core.SafeLogValue(n.UETR), "err", core.SafeLogValue(err.Error()))
		}
	}
	return nil
}

func eventMode(demo bool) string {
	if demo {
		return "demo"
	}
	return "live"
}

func permanent(err error) bool {
	var p core.Permanent
	return errors.As(err, &p)
}
