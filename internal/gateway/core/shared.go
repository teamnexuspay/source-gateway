// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
	"github.com/teamnexuspay/source-gateway/internal/operationalstore"
)

// Shared holds the endpoints both modules expose (registered once even when one process runs
// both roles): admi.002 from IPSs and the connectivity heartbeat.
type Shared struct {
	L        Ledger
	Dir      *Directory
	Log      *slog.Logger
	DBPing   func(context.Context) error
	OpsStore operationalstore.Store
	// EventsMSP identifies the ledger identity used for the heartbeat's ledger check.
	EventsMSP string
	// OperatorMSP lets the platform use its hub identity while preserving participant-scoped reads.
	OperatorMSP string
	// LinkSecret signs report download links and feed cursors; BaseURL is this gateway's
	// public base URL for those links (empty: relative links).
	LinkSecret []byte
	BaseURL    string
	Now        func() time.Time
}

// Routes registers the shared endpoints.
func (s *Shared) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/iso20022/admi002", s.Dir.Require(s.admi002, RoleSource, RoleDestination))
	mux.HandleFunc("GET /v1/connectivity/heartbeat", s.heartbeat)
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	s.opsRoutes(mux)
	mux.HandleFunc("GET /v1/countries", s.Dir.Require(s.countries, RoleSource, RoleDestination, RoleFXP))
	mux.HandleFunc("GET /v1/countries/{code}", s.Dir.Require(s.country, RoleSource, RoleDestination, RoleFXP))
	mux.HandleFunc("GET /v1/countries/{code}/address-types-and-inputs", s.Dir.Require(s.addressTypes, RoleSource, RoleDestination))
	mux.HandleFunc("GET /v1/countries/{code}/fin-insts/{role}", s.Dir.Require(s.countryFinInsts, RoleSource, RoleDestination, RoleFXP))
	mux.HandleFunc("GET /v1/fin-insts", s.Dir.Require(s.finInsts, RoleSource, RoleDestination, RoleFXP))
	mux.HandleFunc("GET /v1/fin-insts/{role}", s.Dir.Require(s.finInsts, RoleSource, RoleDestination, RoleFXP))
	mux.HandleFunc("GET /v1/fin-insts/any/{type}/{id}", s.Dir.Require(s.finInst, RoleSource, RoleDestination, RoleFXP))
}

func (s *Shared) healthz(w http.ResponseWriter, _ *http.Request) {
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Shared) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if _, err := s.L.Evaluate(ctx, s.EventsMSP, "ListCountries"); err != nil {
		JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready", "ledger": "unavailable"})
		return
	}
	if s.DBPing != nil {
		if err := s.DBPing(ctx); err != nil {
			JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready", "database": "unavailable"})
			return
		}
	}
	if s.DBPing != nil {
		JSON(w, http.StatusOK, map[string]string{"status": "ready", "ledger": "available", "database": "available"})
		return
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ready", "ledger": "available", "database": "in-memory"})
}

// admi002 records an IPS's technical rejection of a message this gateway delivered. The
// rejection is final (spec 11.6); operations follow it up from the log.
func (s *Shared) admi002(w http.ResponseWriter, r *http.Request) {
	b, ok := ReadXML(w, r)
	if !ok {
		return
	}
	root, err := xsd.Validate(xsd.Admi002In, b)
	if err != nil {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", err.Error())
		return
	}
	m := root.Child("admi.002.001.01")
	s.Log.Warn("participant rejected a delivered message", "org", Caller(r).MSP, "ref", SafeLogValue(m.Value("RltdRef/Ref")),
		"reason", SafeLogValue(m.Value("Rsn/RjctgPtyRsn")))
	Accepted(w, m.Value("RltdRef/Ref"))
}

// heartbeat is the liveness check; it also checks the ledger answers, so a green check means a
// payment can actually be endorsed (spec 11.7 connectivity).
func (s *Shared) heartbeat(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	ledger := "UP"
	if _, err := s.L.Evaluate(ctx, s.EventsMSP, "ListCountries"); err != nil {
		ledger = "DOWN"
	}
	status := http.StatusOK
	if ledger != "UP" {
		status = http.StatusServiceUnavailable
	}
	JSON(w, status, map[string]string{"status": map[bool]string{true: "UP", false: "DEGRADED"}[ledger == "UP"], "ledger": ledger,
		"time": time.Now().UTC().Format("2006-01-02T15:04:05.000Z")})
}

// RunEvents follows the chaincode events and passes each to handle, retrying on errors so no
// event is skipped (the checkpoint only advances after handle succeeds).
func RunEvents(ctx context.Context, l Ledger, checkpoint string, log *slog.Logger, handle func(model.Event) error) {
	for ctx.Err() == nil {
		err := l.Events(ctx, checkpoint, func(ev model.Event) error {
			for attempt := 0; ; attempt++ {
				err := handle(ev)
				if err == nil || ctx.Err() != nil {
					return err
				}
				log.Error("handling chaincode event failed, retrying", "tx", ev.TxID, "type", ev.Type, "err", err)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Duration(min(attempt+1, 10)) * time.Second):
				}
			}
		})
		if err != nil && ctx.Err() == nil {
			log.Error("chaincode event stream ended, reconnecting", "err", err)
			time.Sleep(2 * time.Second)
		}
	}
}
