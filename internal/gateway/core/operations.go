// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
)

// The Operation APIs (spec 11.9) and the FXP Operations API (spec 11.12). Everything is read from
// the ledger as the calling organisation, so a participant only ever sees its own payments.
// Responses are never cached (Cache-Control: no-store).

func (s *Shared) opsRoutes(mux *http.ServeMux) {
	ips := func(h http.HandlerFunc) http.HandlerFunc {
		return s.Dir.Require(noStore(h), RoleSource, RoleDestination)
	}
	fxp := func(h http.HandlerFunc) http.HandlerFunc { return s.Dir.Require(noStore(h), RoleFXP) }
	mux.HandleFunc("GET /v1/operational-transactions", ips(s.operationalTransactions))
	mux.HandleFunc("GET /v1/track-and-trace/{uetr}", ips(s.trackAndTrace))
	mux.HandleFunc("GET /v1/camt054", ips(s.reportManifest("CAMT054")))
	mux.HandleFunc("GET /v1/fxp-transaction-report", fxp(s.reportManifest("FXPTXN")))
	mux.HandleFunc("GET /v1/fxp-transaction-summary", fxp(s.fxpSummary))
	mux.HandleFunc("GET /v1/fxp-track-and-trace/{uetr}", fxp(s.fxpTrackAndTrace))
	mux.HandleFunc("GET /v1/reports/download/{name}", s.Dir.Require(noStore(s.download), RoleSource, RoleDestination, RoleFXP))
	mux.HandleFunc("POST /v1/service-requests", s.Dir.Require(noStore(s.serviceRequest), RoleSource, RoleDestination, RoleFXP))
}

func noStore(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h(w, r)
	}
}

func validMode(mode string) bool { return mode == "demo" || mode == "live" }

func requestMode(w http.ResponseWriter, r *http.Request) (string, bool) {
	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "live"
	}
	if !validMode(mode) {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "mode must be demo or live")
		return "", false
	}
	return mode, true
}

func (s *Shared) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func stamp(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// ---- status views ----

// statusSource: who set the status Nexus reports, NEXUS or DESTINATION.
func statusSource(p model.Payment) string {
	switch p.Status {
	case model.Accepted, model.Blocked, model.Pending:
		return "DESTINATION"
	case model.Rejected:
		if p.DestMsgID != "" && p.Reason != "DS28" {
			return "DESTINATION"
		}
	}
	return "NEXUS"
}

// pendingReason gives the spec's pending codes for an open payment.
func pendingReason(p model.Payment) map[string]any {
	switch {
	case p.Status == model.Pending:
		return map[string]any{"code": "DESTINATION_PROCESSING", "description": "the Destination IPS answered PDNG", "destinationReasonCode": nullable(p.Reason)}
	case p.Status == model.Forwarded && p.StatusRequests > 0:
		return map[string]any{"code": "UNDER_INVESTIGATION", "description": "Nexus is chasing the Destination IPS with pacs.028"}
	case p.Status == model.Forwarded:
		return map[string]any{"code": "AWAITING_DESTINATION_RESPONSE", "description": "delivered to the Destination IPS, no status yet"}
	}
	return nil
}

func ageBucket(age time.Duration) string {
	switch {
	case age < 5*time.Minute:
		return "under_5m"
	case age < time.Hour:
		return "5m_to_1h"
	case age < 8*time.Hour:
		return "1h_to_8h"
	case age < 30*time.Hour:
		return "8h_to_30h"
	}
	return "overdue"
}

func lastUpdate(p model.Payment) time.Time {
	if len(p.History) == 0 {
		return p.ReceivedAt
	}
	return p.History[len(p.History)-1].At
}

// TrackView is the TrackAndTraceResult.
func (s *Shared) trackView(p model.Payment) map[string]any {
	st := model.NexusStatus(p)
	v := map[string]any{"uetr": p.UETR, "demo": p.Demo, "status": st, "statusSource": statusSource(p), "acceptedAt": stamp(p.ReceivedAt),
		"updatedAt": stamp(lastUpdate(p)), "finalStatusAt": stamp(model.FinalAt(p)), "authoritative": false,
		"dataAsOf": stamp(s.now()), "dataQuality": "complete"}
	if st == "RJCT" {
		v["rejectionReason"] = map[string]any{"code": p.Reason}
	}
	if st == "PDNG" {
		v["pendingReason"] = pendingReason(p)
	}
	return v
}

func (s *Shared) payments(w http.ResponseWriter, r *http.Request, from, to, mode string) ([]model.Payment, bool) {
	msp, fn := Caller(r).MSP, "ListTransactionsForMode"
	args := []string{from, to, mode}
	if s.OperatorMSP != "" {
		msp, fn = s.OperatorMSP, "ListTransactionsForParty"
		args = append(args, Caller(r).MSP)
	}
	b, err := s.L.Evaluate(r.Context(), msp, fn, args...)
	if err != nil {
		LedgerError(w, err)
		return nil, false
	}
	var ps []model.Payment
	if err := json.Unmarshal(b, &ps); err != nil {
		LedgerError(w, err)
		return nil, false
	}
	return ps, true
}

func (s *Shared) trackAndTrace(w http.ResponseWriter, r *http.Request) {
	u := r.PathValue("uetr")
	if !ids.ValidUUID(u) {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "uetr must be a lowercase UUID v4")
		return
	}
	mode, ok := requestMode(w, r)
	if !ok {
		return
	}
	msp, fn := Caller(r).MSP, "GetPaymentForMode"
	args := []string{u, mode}
	if s.OperatorMSP != "" {
		msp, fn = s.OperatorMSP, "GetPaymentForParty"
		args = []string{u, Caller(r).MSP, mode}
	}
	b, err := s.L.Evaluate(r.Context(), msp, fn, args...)
	if err != nil {
		if IsNotFound(err) || IsForbidden(err) { // same answer for absent and not entitled
			APIError(w, http.StatusNotFound, "BE904", "TRANSACTION_NOT_FOUND", "no such payment")
			return
		}
		LedgerError(w, err)
		return
	}
	var p model.Payment
	if err := json.Unmarshal(b, &p); err != nil {
		LedgerError(w, err)
		return
	}
	JSON(w, http.StatusOK, s.trackView(p))
}

// ---- operational data feed ----

type feedQuery struct {
	From, To, SendingIPSO, ReceivingIPSO, Direction, PSP, Status, StatusSource, Bucket string
	Mode                                                                               string
	PageSize                                                                           int
}

// cursor carries the whole query and the offset, so a continuation sends only the cursor.
func (s *Shared) encodeCursor(q feedQuery, offset int, msp string) string {
	b, _ := json.Marshal(struct {
		Q   feedQuery
		Off int
		MSP string
		Exp int64
	}{q, offset, msp, s.now().Add(15 * time.Minute).Unix()})
	mac := hmac.New(sha256.New, s.LinkSecret)
	mac.Write(b)
	return base64.RawURLEncoding.EncodeToString(append(b, mac.Sum(nil)...))
}

func (s *Shared) decodeCursor(c, msp string) (feedQuery, int, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || len(raw) < 33 {
		return feedQuery{}, 0, false
	}
	body, sum := raw[:len(raw)-32], raw[len(raw)-32:]
	mac := hmac.New(sha256.New, s.LinkSecret)
	mac.Write(body)
	if !hmac.Equal(sum, mac.Sum(nil)) {
		return feedQuery{}, 0, false
	}
	var v struct {
		Q   feedQuery
		Off int
		MSP string
		Exp int64
	}
	if json.Unmarshal(body, &v) != nil || v.MSP != msp || s.now().Unix() > v.Exp {
		return feedQuery{}, 0, false
	}
	return v.Q, v.Off, true
}

func validDay(d string) bool {
	_, err := time.Parse("20060102", d)
	return len(d) == 8 && err == nil
}

func (s *Shared) operationalTransactions(w http.ResponseWriter, r *http.Request) {
	caller := Caller(r)
	q := feedQuery{PageSize: 100}
	offset := 0
	if c := r.URL.Query().Get("cursor"); c != "" {
		if len(r.URL.Query()) > 1 {
			APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "a continuation sends only cursor")
			return
		}
		var ok bool
		if q, offset, ok = s.decodeCursor(c, caller.MSP); !ok {
			APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "invalid or expired cursor")
			return
		}
	} else {
		v := r.URL.Query()
		q = feedQuery{From: v.Get("fromDate"), To: v.Get("toDate"), SendingIPSO: v.Get("sendingIpso"), ReceivingIPSO: v.Get("receivingIpso"),
			Direction: v.Get("direction"), PSP: v.Get("pspId"), Status: v.Get("status"), StatusSource: v.Get("statusSource"),
			Bucket: v.Get("pendingAgeBucket"), Mode: v.Get("mode"), PageSize: 100}
		if q.Mode == "" {
			q.Mode = "live"
		}
		if !validMode(q.Mode) {
			APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "mode must be demo or live")
			return
		}
		if !validDay(q.From) || !validDay(q.To) {
			APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "fromDate and toDate (YYYYMMDD) are required")
			return
		}
		if ps := v.Get("pageSize"); ps != "" {
			n, err := strconv.Atoi(ps)
			if err != nil || n < 1 || n > 2500 {
				APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "pageSize must be 1–2500")
				return
			}
			q.PageSize = n
		}
		if q.To > model.NexusDay(s.now()) {
			APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "toDate is in the future")
			return
		}
	}
	all, ok := s.payments(w, r, q.From, q.To, q.Mode)
	if !ok {
		return
	}
	now := s.now()
	var items []map[string]any
	for _, p := range all {
		dir := "outbound"
		if p.DestinationIPS == caller.MSP && p.SourceIPS != caller.MSP {
			dir = "inbound"
		}
		st := model.NexusStatus(p)
		switch {
		case q.Direction != "" && q.Direction != dir,
			q.Status != "" && q.Status != st,
			q.StatusSource != "" && q.StatusSource != statusSource(p),
			q.PSP != "" && q.PSP != p.SourcePSP.ID() && q.PSP != p.DestinationPSP.ID(),
			q.SendingIPSO != "" && !strings.HasPrefix(q.SendingIPSO, s.ipsoBIC(r, p.SourceCountry)),
			q.ReceivingIPSO != "" && !strings.HasPrefix(q.ReceivingIPSO, s.ipsoBIC(r, p.DestinationCountry)),
			q.Bucket != "" && (st != "PDNG" || ageBucket(now.Sub(p.ReceivedAt)) != q.Bucket):
			continue
		}
		items = append(items, s.feedItem(p, dir, now))
	}
	end := min(offset+q.PageSize, len(items))
	if offset > len(items) {
		offset = end
	}
	page := items[offset:end]
	if page == nil {
		page = []map[string]any{}
	}
	out := map[string]any{"authoritative": false, "items": page, "returnedCount": len(page), "dataAsOf": stamp(now),
		"evaluatedAt": stamp(now), "dataQuality": "complete", "nextCursor": nil, "cursorExpiresAt": nil}
	if end < len(items) {
		out["nextCursor"] = s.encodeCursor(q, end, caller.MSP)
		out["cursorExpiresAt"] = stamp(now.Add(15 * time.Minute))
	}
	JSON(w, http.StatusOK, out)
}

func (s *Shared) ipsoBIC(r *http.Request, country string) string {
	b, err := s.L.Evaluate(r.Context(), Caller(r).MSP, "GetCountry", country)
	if err != nil {
		return "\x00"
	}
	var k model.Country
	if json.Unmarshal(b, &k) != nil {
		return "\x00"
	}
	return k.IPSAgent.ID()
}

func (s *Shared) feedItem(p model.Payment, dir string, now time.Time) map[string]any {
	st := model.NexusStatus(p)
	entry, ccy := p.SourceAmount, p.SourceCurrency
	cd := "DBIT"
	if dir == "inbound" {
		entry, ccy, cd = p.DestAmount, p.DestCurrency, "CRDT"
	}
	fam := "IRCT"
	if p.ReturnOf != "" {
		fam = "RRCT"
	}
	v := map[string]any{"uetr": p.UETR, "status": st, "statusSource": statusSource(p), "acceptedAt": stamp(p.ReceivedAt),
		"updatedAt": stamp(lastUpdate(p)), "finalStatusAt": stamp(model.FinalAt(p)),
		"entryAmount": map[string]string{"amount": entry, "currency": ccy},
		"amountDetails": map[string]any{"transactionAmount": map[string]string{"amount": p.SourceAmount, "currency": p.SourceCurrency},
			"exchangeRate": nullable(p.Rate)},
		"destinationAmount":    map[string]string{"amount": p.DestAmount, "currency": p.DestCurrency},
		"creditDebitIndicator": cd, "direction": dir,
		"bankTransactionCode": map[string]string{"domain": "PMNT", "family": fam, "subFamily": "XBCT"},
		"sourceCountry":       p.SourceCountry, "destinationCountry": p.DestinationCountry,
		"messageId": p.SourceMsgID, "instructionId": nullable(p.InstrID), "endToEndId": p.EndToEndID, "transactionId": nullable(p.TxID),
		"charges": []map[string]any{
			{"type": "SPSP", "bearer": "DEBT", "agent": p.SourcePSP.ID()},
			{"type": "DPSP", "bearer": "DEBT", "agent": p.DestinationPSP.ID(), "amount": map[string]string{"amount": p.DestFee, "currency": p.DestCurrency}},
		},
		"agents": map[string]string{"debtorAgent": p.SourcePSP.ID(), "creditorAgent": p.DestinationPSP.ID(),
			"sourceSap": p.SourceSAPMSP, "destinationSap": p.DestSAPMSP},
	}
	switch st {
	case "RJCT":
		v["rejectionReason"] = map[string]any{"code": p.Reason}
	case "PDNG":
		v["pendingReason"] = pendingReason(p)
		v["pendingAgeSeconds"] = int(now.Sub(p.ReceivedAt).Seconds())
	case "ACCC", "BLCK":
		v["bookingDateTime"] = stamp(model.FinalAt(p))
	}
	return v
}

// ---- reports: manifests with short-lived download links ----

var reportName = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*\.xml$`)

func (s *Shared) reportManifest(typ string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		day := r.URL.Query().Get("date")
		mode, ok := requestMode(w, r)
		if !ok {
			return
		}
		expectedParams := 1
		if r.URL.Query().Has("mode") {
			expectedParams++
		}
		if len(r.URL.Query()) != expectedParams || !validDay(day) {
			APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "date=YYYYMMDD and optional mode=demo|live are accepted")
			return
		}
		if day > model.NexusDay(s.now()) {
			APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "date is in the future")
			return
		}
		if day == model.NexusDay(s.now()) {
			w.Header().Set("Retry-After", "3600")
			APIError(w, http.StatusConflict, "BE902", "REPORT_NOT_READY", "the Nexus Day has not closed")
			return
		}
		msp := Caller(r).MSP
		signer, fn := msp, "GetManifestForMode"
		args := []string{typ, msp, day, mode}
		if s.OperatorMSP != "" {
			signer, fn = s.OperatorMSP, "GetManifestForParty"
		}
		b, err := s.L.Evaluate(r.Context(), signer, fn, args...)
		if err != nil {
			LedgerError(w, err)
			return
		}
		var m model.Manifest
		if err := json.Unmarshal(b, &m); err != nil {
			LedgerError(w, err)
			return
		}
		exp := s.now().Add(300 * time.Second)
		files := []map[string]any{}
		for _, f := range m.Files {
			link, err := s.link(r.Context(), f.Name, msp, exp, mode)
			if err != nil {
				APIError(w, http.StatusInternalServerError, "TE099", "INTERNAL_ERROR", "could not record the report download link")
				return
			}
			files = append(files, map[string]any{"sequence": f.Sequence, "name": f.Name, "records": f.Records, "sizeBytes": f.SizeBytes,
				"checksums": f.Checksums, "url": link, "expiresAt": stamp(exp)})
		}
		JSON(w, http.StatusOK, map[string]any{"manifest": map[string]any{
			"manifestVersion": m.ManifestVersion, "reportType": m.ReportType, "participant": m.Participant, "nexusDay": m.NexusDay,
			"closeVersion": m.CloseVersion, "generatedAt": stamp(m.GeneratedAt), "periodStart": stamp(m.PeriodStart),
			"periodEnd": stamp(m.PeriodEnd), "dataAsOf": stamp(m.DataAsOf), "fileCount": m.FileCount, "totalRecords": m.TotalRecords,
			"totals": m.Totals, "signature": map[string]string{"algorithm": "SHA-256/SHA-512 checksums; files are served over mTLS"},
			"encryption": map[string]string{"algorithm": "none (TLS in transit; OpenPGP packaging not implemented)"}, "files": files}})
	}
}

func (s *Shared) link(ctx context.Context, name, msp string, exp time.Time, mode string) (string, error) {
	e := strconv.FormatInt(exp.Unix(), 10)
	mac := hmac.New(sha256.New, s.LinkSecret)
	io.WriteString(mac, name+"\x00"+msp+"\x00"+e+"\x00"+mode)
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if s.OpsStore == nil {
		return "", errors.New("operational store is not configured")
	}
	keyHash := sha256.Sum256([]byte(name + "\x00" + msp + "\x00" + e + "\x00" + mode + "\x00" + sig))
	key := base64.RawURLEncoding.EncodeToString(keyHash[:])
	if err := s.OpsStore.Put(ctx, "report-link", key, mode == "demo", []byte(e)); err != nil {
		return "", err
	}
	return strings.TrimRight(s.BaseURL, "/") + "/v1/reports/download/" + url.PathEscape(name) + "?expires=" + e + "&mode=" + mode + "&sig=" + sig, nil
}

// download serves a report file to its own participant while the link is valid.
func (s *Shared) download(w http.ResponseWriter, r *http.Request) {
	name, msp := r.PathValue("name"), Caller(r).MSP
	if !reportName.MatchString(name) || strings.Contains(name, "..") {
		APIError(w, http.StatusForbidden, "AE004", "LINK_INVALID", "the download link is invalid or has expired: ask for the manifest again")
		return
	}
	mode, ok := requestMode(w, r)
	if !ok {
		return
	}

	if len(r.URL.Query()) != 3 {
		APIError(w, http.StatusForbidden, "AE004", "LINK_INVALID", "the download link is invalid or has expired: ask for the manifest again")
		return
	}
	e := r.URL.Query().Get("expires")
	exp, err := strconv.ParseInt(e, 10, 64)
	mac := hmac.New(sha256.New, s.LinkSecret)
	io.WriteString(mac, name+"\x00"+msp+"\x00"+e+"\x00"+mode)
	sig, _ := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("sig"))
	if err != nil || s.now().Unix() > exp || !hmac.Equal(sig, mac.Sum(nil)) {
		APIError(w, http.StatusForbidden, "AE004", "LINK_INVALID", "the download link is invalid or has expired: ask for the manifest again")
		return
	}
	if s.OpsStore == nil {
		APIError(w, http.StatusInternalServerError, "TE099", "INTERNAL_ERROR", "the operational store is unavailable")
		return
	}
	linkHash := sha256.Sum256([]byte(name + "\x00" + msp + "\x00" + e + "\x00" + mode + "\x00" + r.URL.Query().Get("sig")))
	linkKey := base64.RawURLEncoding.EncodeToString(linkHash[:])
	storedExpiry, found, err := s.OpsStore.Get(r.Context(), "report-link", linkKey, mode == "demo")
	if err != nil {
		APIError(w, http.StatusInternalServerError, "TE099", "INTERNAL_ERROR", "the operational store is unavailable")
		return
	}
	if !found || string(storedExpiry) != e {
		APIError(w, http.StatusForbidden, "AE004", "LINK_INVALID", "the download link is invalid or has expired: ask for the manifest again")
		return
	}
	signer, fn := msp, "GetReportFileForMode"
	args := []string{name, mode}
	if s.OperatorMSP != "" {
		signer, fn = s.OperatorMSP, "GetReportFileForParty"
		args = []string{name, msp, mode}
	}
	b, err := s.L.Evaluate(r.Context(), signer, fn, args...)
	if err != nil {
		LedgerError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Write(b)
}

// ---- FXP operations ----

func (s *Shared) fxpSummary(w http.ResponseWriter, r *http.Request) {
	mode, ok := requestMode(w, r)
	if !ok {
		return
	}
	from, to := r.URL.Query().Get("fromDate"), r.URL.Query().Get("toDate")
	if !validDay(from) || !validDay(to) || to < from || to > model.NexusDay(s.now()) {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "fromDate and toDate (YYYYMMDD, inclusive, not in the future) are required")
		return
	}
	ps, ok := s.payments(w, r, from, to, mode)
	if !ok {
		return
	}
	type corridor struct{ sc, dc, sccy, dccy string }
	type agg struct {
		n   int
		src *big.Rat
		dst *big.Rat
	}
	cor := map[corridor]*agg{}
	var order []corridor
	recv, paid := map[string]*big.Rat{}, map[string]*big.Rat{}
	add := func(m map[string]*big.Rat, ccy, amt string) {
		if m[ccy] == nil {
			m[ccy] = new(big.Rat)
		}
		if a, ok := new(big.Rat).SetString(amt); ok {
			m[ccy].Add(m[ccy], a)
		}
	}
	for _, p := range ps {
		if p.Status != model.Accepted || p.FXP != Caller(r).MSP {
			continue
		}
		k := corridor{p.SourceCountry, p.DestinationCountry, p.SourceCurrency, p.DestCurrency}
		if cor[k] == nil {
			cor[k] = &agg{src: new(big.Rat), dst: new(big.Rat)}
			order = append(order, k)
		}
		a := cor[k]
		a.n++
		if x, ok := new(big.Rat).SetString(p.SourceAmount); ok {
			a.src.Add(a.src, x)
		}
		if x, ok := new(big.Rat).SetString(p.DestAmount); ok {
			a.dst.Add(a.dst, x)
		}
		add(recv, p.SourceCurrency, p.SourceAmount)
		add(paid, p.DestCurrency, p.DestAmount)
	}
	cs := []map[string]any{}
	for _, k := range order {
		a := cor[k]
		cs = append(cs, map[string]any{"sourceCountry": k.sc, "destinationCountry": k.dc, "sourceCurrency": k.sccy, "destinationCurrency": k.dccy,
			"paymentCount": a.n, "totalSourceAmount": dec(a.src), "totalDestinationAmount": dec(a.dst)})
	}
	ccys := map[string]bool{}
	for c := range recv {
		ccys[c] = true
	}
	for c := range paid {
		ccys[c] = true
	}
	cur := []map[string]any{}
	for _, c := range sortedKeys(ccys) {
		rv, pd := orZero(recv[c]), orZero(paid[c])
		cur = append(cur, map[string]any{"currency": c, "amountReceived": dec(rv), "amountPaidOut": dec(pd), "netAmount": dec(new(big.Rat).Sub(rv, pd))})
	}
	start, _, _ := model.DayBounds(from)
	_, end, _ := model.DayBounds(to)
	JSON(w, http.StatusOK, map[string]any{"authoritative": false, "fromDate": from, "toDate": to, "periodStart": stamp(start),
		"periodEnd": stamp(end), "dataAsOf": stamp(s.now()), "corridors": cs, "currencies": cur})
}

func (s *Shared) fxpTrackAndTrace(w http.ResponseWriter, r *http.Request) {
	u := r.PathValue("uetr")
	notFound := func() {
		APIError(w, http.StatusNotFound, "BE904", "TRANSACTION_NOT_FOUND", "no completed payment priced with your rates")
	}
	if !ids.ValidUUID(u) {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "uetr must be a lowercase UUID v4")
		return
	}
	mode, ok := requestMode(w, r)
	if !ok {
		return
	}
	msp, fn := Caller(r).MSP, "GetPaymentForMode"
	args := []string{u, mode}
	if s.OperatorMSP != "" {
		msp, fn = s.OperatorMSP, "GetPaymentForParty"
		args = []string{u, Caller(r).MSP, mode}
	}
	b, err := s.L.Evaluate(r.Context(), msp, fn, args...)
	if err != nil {
		if IsNotFound(err) || IsForbidden(err) {
			notFound()
			return
		}
		LedgerError(w, err)
		return
	}
	var p model.Payment
	if json.Unmarshal(b, &p) != nil || p.Status != model.Accepted || p.FXP != Caller(r).MSP {
		notFound()
		return
	}
	JSON(w, http.StatusOK, map[string]any{"authoritative": false, "uetr": p.UETR, "status": "ACCC", "completedAt": stamp(model.FinalAt(p)),
		"source":       map[string]string{"currency": p.SourceCurrency, "amount": p.SourceAmount, "pspId": p.SourcePSP.ID()},
		"destination":  map[string]string{"currency": p.DestCurrency, "amount": p.DestAmount, "pspId": p.DestinationPSP.ID()},
		"exchangeRate": p.Rate, "fxpRateId": nullable(p.RateID), "dataAsOf": stamp(s.now())})
}

// ---- service requests ----

func (s *Shared) serviceRequest(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Idempotency-Key")
	if !ids.ValidUUID(strings.ToLower(key)) {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "Idempotency-Key (UUID v4) is required")
		return
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		APIError(w, http.StatusUnsupportedMediaType, "TE001", "INVALID_REQUEST", "Content-Type must be application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		APIError(w, http.StatusRequestEntityTooLarge, "TE001", "INVALID_REQUEST", "body over 64 KiB")
		return
	}
	if d := r.Header.Get("Content-Digest"); d != "" && d != digest512(body) {
		APIError(w, http.StatusBadRequest, "AE005", "MESSAGE_SIGNATURE_INVALID", "Content-Digest does not match the body")
		return
	}
	var req model.ServiceRequest
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "body must be a ServiceRequestSubmission")
		return
	}
	req.IdempotencyKey = strings.ToLower(key)
	arg, _ := json.Marshal(req)
	msp, fn, args := Caller(r).MSP, "SubmitServiceRequest", []string{string(arg)}
	if s.OperatorMSP != "" {
		msp, fn = s.OperatorMSP, "SubmitServiceRequestFor"
		args = []string{Caller(r).MSP, string(arg)}
	}
	out, err := s.L.Submit(r.Context(), msp, fn, args, nil)
	if err != nil {
		LedgerError(w, err)
		return
	}
	var rc model.ServiceReceipt
	if err := json.Unmarshal(out, &rc); err != nil {
		LedgerError(w, err)
		return
	}
	JSON(w, http.StatusAccepted, map[string]any{"requestId": rc.RequestID, "status": rc.Status, "acceptedAt": stamp(rc.AcceptedAt)})
}

func digest512(b []byte) string {
	h := sha512Sum(b)
	return "sha-512=:" + base64.StdEncoding.EncodeToString(h) + ":"
}

func dec(r *big.Rat) string {
	s := strings.TrimRight(strings.TrimRight(r.FloatString(5), "0"), ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

func orZero(r *big.Rat) *big.Rat {
	if r == nil {
		return new(big.Rat)
	}
	return r
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
