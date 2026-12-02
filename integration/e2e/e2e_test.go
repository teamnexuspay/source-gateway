// SPDX-License-Identifier: Apache-2.0

// Package e2e runs both gateway modules over HTTPS with mTLS against the real chaincode logic
// (in-memory ledger) and fake IPS and FXP endpoints: the worked example end to end.
package e2e

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/gateway/core"
	"github.com/teamnexuspay/source-gateway/internal/gateway/destination"
	"github.com/teamnexuspay/source-gateway/internal/gateway/source"
	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
	"github.com/teamnexuspay/source-gateway/internal/nexus/money"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
	"github.com/teamnexuspay/source-gateway/internal/operationalstore"
)

const (
	hub = "NexusPayMSP"
	de  = "SourceIPSMSP"
	sg  = "DestinationIPSMSP"
	fxp = "FXPMSP"
)

var t0 = time.Date(2026, 11, 28, 9, 30, 1, 0, time.UTC)

// participant is a fake IPS or FXP: an HTTPS server recording what it receives, and a client
// certificate for calling the gateway.
type participant struct {
	srv  *httptest.Server
	cert tls.Certificate
	mu   sync.Mutex
	got  []received
}

type received struct {
	Path    string
	Body    []byte
	Headers http.Header
}

func newParticipant(t *testing.T, name string) *participant {
	p := &participant{cert: selfSigned(t, name)}
	p.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.got = append(p.got, received{r.URL.Path, b, r.Header.Clone()})
		p.mu.Unlock()
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *participant) fingerprint() string {
	s := sha256.Sum256(p.cert.Certificate[0])
	return hex.EncodeToString(s[:])
}

// wait returns the first received message on path, waiting up to 3 s.
func (p *participant) wait(t *testing.T, path string, n int) received {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		var hits []received
		for _, g := range p.got {
			if g.Path == path {
				hits = append(hits, g)
			}
		}
		p.mu.Unlock()
		if len(hits) >= n {
			return hits[n-1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no message #%d on %s", n, path)
	return received{}
}

func selfSigned(t *testing.T, cn string) tls.Certificate {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}
}

type env struct {
	t       *testing.T
	ledger  *core.MemLedger
	now     time.Time
	mu      sync.Mutex
	gw      *httptest.Server
	de, sg  *participant
	fx      *participant
	clients map[string]*http.Client
	cancel  context.CancelFunc
	quoteID string
}

func (e *env) clock() time.Time        { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
func (e *env) advance(d time.Duration) { e.mu.Lock(); e.now = e.now.Add(d); e.mu.Unlock() }

func (e *env) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) submit(msp, fn string, v any) []byte {
	e.t.Helper()
	b, _ := json.Marshal(v)
	out, err := e.ledger.Submit(context.Background(), msp, fn, []string{string(b)}, nil)
	e.must(err)
	return out
}

func setup(t *testing.T) *env {
	e := &env{t: t, ledger: core.NewMemLedger(), now: t0, clients: map[string]*http.Client{}}
	e.ledger.Clock = e.clock
	e.de, e.sg, e.fx = newParticipant(t, "de-ips"), newParticipant(t, "sg-ips"), newParticipant(t, "fxp")
	os.Setenv("TEST_FXP_SECRET", "s3cret")

	_, err := e.ledger.Submit(context.Background(), hub, "Configure", nil, nil)
	e.must(err)
	e.submit(hub, "PutCountry", model.Country{Code: "DE", Name: "Germany", Currencies: []string{"EUR"}, IPSMSP: de,
		IPSAgent: iso.Agent{BIC: "SIPSDEFFXXX"}, ClearingSystem: "TIP", GatewayID: "NXGWDEFFXXX", HighPriority: true,
		MaxAmount: map[string]string{"EUR": "100000"}, Fees: map[string]money.FeeFormula{"EUR": {Country: "DE", Currency: "EUR", Nominal: "0.50"}}})
	e.submit(hub, "PutCountry", model.Country{Code: "SG", Name: "Singapore", Currencies: []string{"SGD"}, IPSMSP: sg,
		IPSAgent: iso.Agent{BIC: "DIPSSGSGXXX"}, ClearingSystem: "FST", GatewayID: "NXGWSGSGXXX", HighPriority: true,
		MaxAmount: map[string]string{"SGD": "200000"}, Fees: map[string]money.FeeFormula{"SGD": {Country: "SG", Currency: "SGD", Nominal: "0.67"}}})
	e.submit(hub, "PutFXP", model.FXP{MSP: fxp, Agent: iso.Agent{BIC: "FXPRGB2LXXX"}, Name: "Demo FX"})
	e.submit(hub, "PutFXPAccount", model.FXPAccount{FXP: fxp, Country: "DE", Currency: "EUR", SAP: iso.Agent{BIC: "SRCSDEFFXXX"},
		SAPMSP: "SourceSAPMSP", Account: iso.Account{Other: "FXPEUR0001"}})
	e.submit(hub, "PutFXPAccount", model.FXPAccount{FXP: fxp, Country: "SG", Currency: "SGD", SAP: iso.Agent{BIC: "DSTSSGSGXXX"},
		SAPMSP: "DestinationSAPMSP", Account: iso.Account{Other: "FXPSGD0001"}})
	e.submit(de, "PutPSP", model.PSP{Country: "DE", Agent: iso.Agent{BIC: "SRCPDEFFXXX"}, Active: true})
	e.submit(sg, "PutPSP", model.PSP{Country: "SG", Agent: iso.Agent{BIC: "DSTPSGSGXXX"}, Active: true})
	e.submit(hub, "PutRelationship", model.RelationshipInput{FXP: fxp, PSPCountry: "DE", PSP: iso.Agent{BIC: "SRCPDEFFXXX"}})

	orgs := []core.Org{
		{MSP: de, Roles: []core.Role{core.RoleSource}, ClientCerts: []string{e.de.fingerprint()}, Endpoint: e.de.srv.URL},
		{MSP: sg, Roles: []core.Role{core.RoleDestination}, ClientCerts: []string{e.sg.fingerprint()}, Endpoint: e.sg.srv.URL},
		{MSP: fxp, Roles: []core.Role{core.RoleFXP}, ClientCerts: []string{e.fx.fingerprint()}, Endpoint: e.fx.srv.URL,
			CallbackKeyID: "fxp-key-1", CallbackSecretEnv: "TEST_FXP_SECRET"},
	}
	dir := core.NewDirectory(orgs)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := x509.NewCertPool()
	pool.AddCert(e.de.srv.Certificate())
	del := &core.Deliverer{Client: &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}},
		Attempts: 2, Backoff: 10 * time.Millisecond, Log: log}

	mux := http.NewServeMux()
	opsStore := operationalstore.NewMemory()
	t.Cleanup(opsStore.Close)
	(&core.Shared{L: e.ledger, Dir: dir, Log: log, OpsStore: opsStore, EventsMSP: hub, LinkSecret: []byte("test-secret"), Now: e.clock}).Routes(mux)
	src := &source.Module{L: e.ledger, Dir: dir, Deliver: del, Log: log, Now: e.clock}
	dst := &destination.Module{L: e.ledger, Dir: dir, Deliver: del, Log: log, HubMSP: hub, Interval: 20 * time.Millisecond, Now: e.clock}
	src.Routes(mux)
	dst.Routes(mux)
	e.gw = httptest.NewUnstartedServer(mux)
	e.gw.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	e.gw.StartTLS()
	t.Cleanup(e.gw.Close)
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	t.Cleanup(cancel)
	go src.Run(ctx, "source")
	go dst.Run(ctx, "destination")

	gwPool := x509.NewCertPool()
	gwPool.AddCert(e.gw.Certificate())
	for name, p := range map[string]*participant{de: e.de, sg: e.sg, fxp: e.fx} {
		e.clients[name] = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: gwPool, Certificates: []tls.Certificate{p.cert}}}}
	}
	return e
}

func (e *env) call(as, method, path, ct string, body []byte) (int, []byte) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.gw.URL+path, bytes.NewReader(body))
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	resp, err := e.clients[as].Do(req)
	e.must(err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func sample(t *testing.T, name string) string {
	b, err := os.ReadFile(filepath.Join("..", "..", "contracts", "samples", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// quote publishes the FXP's rate and gets a quote through the APIs.
func (e *env) quote() {
	code, b := e.call(fxp, "POST", "/v1/rates", "application/json",
		[]byte(`{"sourceCountry":"DE","sourceCurrency":"EUR","destinationCountry":"SG","destinationCurrency":"SGD","rate":"1.37740000"}`))
	if code != 200 {
		e.t.Fatalf("rate: %d %s", code, b)
	}
	code, b = e.call(de, "GET", "/v1/quotes?sourceCountry=DE&sourceCurrency=EUR&destinationCountry=SG&destinationCurrency=SGD&amountCurrency=EUR&amount=98.50&finInstIdType=BICFI&finInstId=SRCPDEFFXXX", "", nil)
	if code != 200 {
		e.t.Fatalf("quotes: %d %s", code, b)
	}
	var resp struct {
		Quotes []source.QuoteView `json:"quotes"`
	}
	e.must(json.Unmarshal(b, &resp))
	if len(resp.Quotes) != 1 {
		e.t.Fatalf("%s", b)
	}
	q := resp.Quotes[0]
	if q.Rate != "1.37740000" || q.CreditorAgent["creditorAccountAmount"] != "135.00" || q.FXPID != "FXPRGB2LXXX" {
		e.t.Fatalf("%s", b)
	}
	e.quoteID = q.QuoteID
}

func (e *env) pacs008(edits ...string) []byte {
	s := sample(e.t, "pacs.008.001.13_inbound.xml")
	for i := 0; i+1 < len(edits); i += 2 {
		s = strings.Replace(s, edits[i], edits[i+1], 1)
	}
	return []byte(strings.Replace(s, "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", e.quoteID, 1))
}

func TestWorkedExampleEndToEnd(t *testing.T) {
	e := setup(t)
	e.quote()

	code, b := e.call(de, "POST", "/v1/iso20022/pacs008", "application/xml", e.pacs008())
	if code != http.StatusAccepted {
		t.Fatalf("pacs008: %d %s", code, b)
	}
	// M4: the Destination IPS receives the transformed pacs.008.
	got := e.sg.wait(t, "/iso20022/pacs008", 1)
	root, err := xsd.Validate(xsd.Pacs008Out, got.Body)
	e.must(err)
	out := iso.ReadPacs008(root)
	if out.Amount != "135.67" || out.Currency != "SGD" || out.ClrSys != "FST" {
		t.Fatalf("%+v", out)
	}
	// The Destination IPS accepts.
	st := strings.Replace(sample(t, "pacs.002.001.15_inbound.xml"), "20261128NXPS08100000001NXGWSGSGXXXX", out.MsgID, 1)
	e.advance(4 * time.Second)
	code, b = e.call(sg, "POST", "/v1/iso20022/pacs002", "application/xml", []byte(st))
	if code != http.StatusAccepted {
		t.Fatalf("pacs002: %d %s", code, b)
	}
	// M2: the Source IPS receives pacs.002 ACCC.
	back := e.de.wait(t, "/iso20022/pacs002", 1)
	pr, err := xsd.Validate(xsd.Pacs002Out, back.Body)
	e.must(err)
	if s := iso.ReadPacs002(pr); s.Status != "ACCC" || s.OrgnlMsgID != "20261128NXPS08100000001SIPSDEFFXXXX" {
		t.Fatalf("%+v", s)
	}
	// The FXP receives a signed PAYMENT_COMPLETED.
	n := e.fx.wait(t, "/v1/nexus/payment-notifications", 1)
	var body core.PaymentCompleted
	e.must(json.Unmarshal(n.Body, &body))
	if body.EventType != "PAYMENT_COMPLETED" || body.Destination.Amount != "135.67" || body.Source.PSPID != "SRCPDEFFXXX" || body.UETR == "" {
		t.Fatalf("%s", n.Body)
	}
	verifySignature(t, n, e.fx.srv.URL)
	// The same pacs.008 again: the ledger answers DUPL to the Source IPS (pacs.002 RJCT).
	code, _ = e.call(de, "POST", "/v1/iso20022/pacs008", "application/xml", e.pacs008())
	if code != http.StatusAccepted {
		t.Fatal(code)
	}
	dup := e.de.wait(t, "/iso20022/pacs002", 2)
	pr, err = xsd.Validate(xsd.Pacs002Out, dup.Body)
	e.must(err)
	if s := iso.ReadPacs002(pr); s.Status != "RJCT" || s.Reason != "DUPL" {
		t.Fatalf("%+v", s)
	}
}

// verifySignature checks the FXP callback the way spec 11.11 tells the FXP to.
func verifySignature(t *testing.T, r received, base string) {
	t.Helper()
	sum := sha512.Sum512(r.Body)
	digest := "sha-512=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":"
	if r.Headers.Get("Content-Digest") != digest {
		t.Fatal("content digest")
	}
	in := r.Headers.Get("Signature-Input")
	if !strings.HasPrefix(in, "sig1=") || !strings.Contains(in, `alg="hmac-sha256"`) || !strings.Contains(in, `tag="nexus-v1"`) || !strings.Contains(in, `keyid="fxp-key-1"`) {
		t.Fatalf("signature input %q", in)
	}
	params := strings.TrimPrefix(in, "sig1=")
	req, _ := http.NewRequest("POST", base+r.Path, nil)
	req.Header.Set("Content-Type", r.Headers.Get("Content-Type"))
	m := hmac.New(sha256.New, []byte("s3cret"))
	m.Write([]byte(core.SignatureBase(req, digest, params)))
	want := "sig1=:" + base64.StdEncoding.EncodeToString(m.Sum(nil)) + ":"
	if r.Headers.Get("Signature") != want {
		t.Fatal("signature does not verify")
	}
	if !regexp.MustCompile(`created=\d+;expires=\d+`).MatchString(in) {
		t.Fatal("created/expires")
	}
}

func TestHighPriorityTimesOutThroughTheGateways(t *testing.T) {
	e := setup(t)
	e.quote()
	code, b := e.call(de, "POST", "/v1/iso20022/pacs008", "application/xml", e.pacs008("<InstrPrty>NORM</InstrPrty>", "<InstrPrty>HIGH</InstrPrty>"))
	if code != http.StatusAccepted {
		t.Fatalf("%d %s", code, b)
	}
	e.sg.wait(t, "/iso20022/pacs008", 1)
	// Nobody answers; 60 s pass (deadline = AccptncDtTm + 60 s). The destination module's timer
	// fires ExpireDue: camt.056 DS24 to the Destination IPS, pacs.002 RJCT AB05 to the Source IPS.
	e.advance(60 * time.Second)
	cx := e.sg.wait(t, "/iso20022/camt056", 1)
	root, err := xsd.Validate(xsd.Camt056Out, cx.Body)
	e.must(err)
	if root.Value("FIToFIPmtCxlReq/Undrlyg/TxInf/CxlRsnInf/Rsn/Cd") != "DS24" {
		t.Fatal("camt.056 reason")
	}
	rj := e.de.wait(t, "/iso20022/pacs002", 1)
	pr, err := xsd.Validate(xsd.Pacs002Out, rj.Body)
	e.must(err)
	if s := iso.ReadPacs002(pr); s.Status != "RJCT" || s.Reason != "AB05" {
		t.Fatalf("%+v", s)
	}
	// No FXP notification for a payment that did not complete.
	time.Sleep(100 * time.Millisecond)
	e.fx.mu.Lock()
	defer e.fx.mu.Unlock()
	if len(e.fx.got) != 0 {
		t.Fatal("FXP notified of a timed-out payment")
	}
}

func TestGatewayRefusals(t *testing.T) {
	e := setup(t)
	e.quote()
	// Schema failure: 400 at the gateway, nothing reaches the ledger.
	code, b := e.call(de, "POST", "/v1/iso20022/pacs008", "application/xml", e.pacs008("<InstrPrty>NORM</InstrPrty>", "<InstrPrty>FAST</InstrPrty>"))
	if code != 400 || !strings.Contains(string(b), `"statusCode":"RJCT"`) {
		t.Fatalf("%d %s", code, b)
	}
	// Wrong content type.
	if code, _ = e.call(de, "POST", "/v1/iso20022/pacs008", "application/json", e.pacs008()); code != 415 {
		t.Fatal(code)
	}
	// Role checks: the Destination IPS may not send payments, the FXP may not ask for quotes.
	if code, _ = e.call(sg, "POST", "/v1/iso20022/pacs008", "application/xml", e.pacs008()); code != 403 {
		t.Fatal(code)
	}
	if code, _ = e.call(fxp, "GET", "/v1/quotes?sourceCountry=DE", "", nil); code != 403 {
		t.Fatal(code)
	}
	// Unknown client certificate.
	stranger := newParticipant(t, "stranger")
	pool := x509.NewCertPool()
	pool.AddCert(e.gw.Certificate())
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, Certificates: []tls.Certificate{stranger.cert}}}}
	resp, err := c.Get(e.gw.URL + "/v1/countries")
	e.must(err)
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal(resp.StatusCode)
	}
	// Countries and heartbeat.
	code, b = e.call(de, "GET", "/v1/countries/SG", "", nil)
	if code != 200 || !strings.Contains(string(b), `"supportedInstructionPriorities":["NORM","HIGH"]`) || !strings.Contains(string(b), `"highPaymentMaxExecutionTimeout":60`) {
		t.Fatalf("%d %s", code, b)
	}
	if code, _ = e.call(de, "GET", "/v1/connectivity/heartbeat", "", nil); code != 200 {
		t.Fatal(code)
	}
	// A business rule failure is not an HTTP error: 202, then pacs.002 RJCT (here AM09, wrong amount).
	code, _ = e.call(de, "POST", "/v1/iso20022/pacs008", "application/xml", e.pacs008(`<IntrBkSttlmAmt Ccy="EUR">98.50</IntrBkSttlmAmt>`, `<IntrBkSttlmAmt Ccy="EUR">98.40</IntrBkSttlmAmt>`))
	if code != 202 {
		t.Fatal(code)
	}
	rj := e.de.wait(t, "/iso20022/pacs002", 1)
	pr, err := xsd.Validate(xsd.Pacs002Out, rj.Body)
	e.must(err)
	if s := iso.ReadPacs002(pr); s.Status != "RJCT" || s.Reason != "AM09" {
		t.Fatalf("%+v", s)
	}
}

// TestSeedFiles loads seed/ the way nexusctl does (strict JSON, real chaincode rules).
func TestSeedFiles(t *testing.T) {
	l := core.NewMemLedger()
	l.Clock = func() time.Time { return t0 }
	run := func(msp, fn, file string) {
		t.Helper()
		var args []string
		if file != "" {
			b, err := os.ReadFile(filepath.Join("..", "..", "seed", file))
			if err != nil {
				t.Fatal(err)
			}
			args = []string{string(b)}
		}
		if _, err := l.Submit(context.Background(), msp, fn, args, nil); err != nil {
			t.Fatalf("%s %s: %v", fn, file, err)
		}
	}
	run(hub, "Configure", "")
	run(hub, "PutCountry", "country-de.json")
	run(hub, "PutCountry", "country-sg.json")
	run(hub, "PutFXP", "fxp.json")
	run(hub, "PutFXPAccount", "fxp-account-de.json")
	run(hub, "PutFXPAccount", "fxp-account-sg.json")
	run(de, "PutPSP", "psp-de.json")
	run(sg, "PutPSP", "psp-sg.json")
	run(hub, "PutRelationship", "relationship-fxp-de.json")
	run(fxp, "PublishRate", "rate-de-sg.json")
	run(fxp, "PutTier", "tier-eur.json")
	run(sg, "PutAddressTypes", "address-types-sg.json")
	run(hub, "PutSAP", "sap-de.json")
	run(hub, "PutSAP", "sap-sg.json")
}

// TestProxyLookupEndToEnd: acmt.023 from the Source IPS reaches the Destination IPS (the proxy
// directory), whose acmt.024 comes back to the Source IPS.
func TestProxyLookupEndToEnd(t *testing.T) {
	e := setup(t)
	code, b := e.call(de, "POST", "/v1/iso20022/acmt023", "application/xml", []byte(sample(t, "acmt.023.001.04_inbound.xml")))
	if code != http.StatusAccepted || !strings.Contains(string(b), "20261128NXAC23100000001SIPSDEFFXXXX") {
		t.Fatalf("%d %s", code, b)
	}
	req := e.sg.wait(t, "/iso20022/acmt023", 1)
	root, err := xsd.Validate(xsd.Acmt023Out, req.Body)
	e.must(err)
	if a := iso.ReadAcmt023(root); a.Assignee != "DIPSSGSGXXX" || a.ProxyType != "MBNO" {
		t.Fatalf("%+v", a)
	}
	code, b = e.call(sg, "POST", "/v1/iso20022/acmt024", "application/xml", []byte(sample(t, "acmt.024.001.04_inbound.xml")))
	if code != http.StatusAccepted {
		t.Fatalf("%d %s", code, b)
	}
	rep := e.de.wait(t, "/iso20022/acmt024", 1)
	root, err = xsd.Validate(xsd.Acmt024Out, rep.Body)
	e.must(err)
	if r := iso.ReadAcmt024(root); !r.Verified || r.Assignee != "SRCPDEFFXXX" || r.Agent.BIC != "DSTPSGSGXXX" {
		t.Fatalf("%+v", r)
	}
	// Role check: the Destination IPS may not start lookups through the source module.
	if code, _ = e.call(sg, "POST", "/v1/iso20022/acmt023", "application/xml", []byte(sample(t, "acmt.023.001.04_inbound.xml"))); code != 403 {
		t.Fatal(code)
	}
}

// TestFXPAndReferenceAPIs drives the phase 3 APIs over HTTPS.
func TestFXPAndReferenceAPIs(t *testing.T) {
	e := setup(t)
	// Rate by intermediary-agent accounts, listed and withdrawn by ID.
	code, b := e.call(fxp, "POST", "/v1/rates", "application/json", []byte(`{"sourceIAAccount":{"addressTypeCode":"ACCT","fields":{"accountNumber":"FXPEUR0001"}},
		"destinationIAAccount":{"addressTypeCode":"ACCT","fields":{"accountNumber":"FXPSGD0001"}},"rate":"1.37740000"}`))
	var rate map[string]any
	e.must(json.Unmarshal(b, &rate))
	if code != 200 || rate["sourceCurrency"] != "EUR" || rate["fxpId"] != "FXPRGB2LXXX" || rate["isExpired"] != false {
		t.Fatalf("%d %s", code, b)
	}
	if code, b = e.call(fxp, "GET", "/v1/rates/count", "", nil); code != 200 || !strings.Contains(string(b), `"count":1`) {
		t.Fatalf("%d %s", code, b)
	}
	// Tier and PSP improvement: 5 + 3 bps on 1.3774.
	if code, b = e.call(fxp, "POST", "/v1/tiers", "application/json", []byte(`{"sourceCurrency":"EUR","threshold":"50","improvementBps":5}`)); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	if code, b = e.call(fxp, "PUT", "/v1/relationships/fxps/FXPRGB2LXXX/psps/SRCPDEFFXXX", "application/json", []byte(`{"pspImprovementBps":3}`)); code != 200 || !strings.Contains(string(b), `"pspImprovementBps":3`) {
		t.Fatalf("%d %s", code, b)
	}
	if code, _ = e.call(fxp, "GET", "/v1/relationships/fxps/OTHRGB2LXXX/psps/SRCPDEFFXXX", "", nil); code != 404 {
		t.Fatal("another FXP's relationship visible", code)
	}
	code, b = e.call(de, "GET", "/v1/quotes?sourceCountry=DE&sourceCurrency=EUR&destinationCountry=SG&destinationCurrency=SGD&amountCurrency=EUR&amount=98.50&finInstIdType=BICFI&finInstId=SRCPDEFFXXX", "", nil)
	if code != 200 || !strings.Contains(string(b), `"exchangeRate":"1.37850192"`) {
		t.Fatalf("%d %s", code, b)
	}
	// Withdraw the rate: no more quotes.
	if code, _ = e.call(fxp, "DELETE", "/v1/rates/"+rate["id"].(string), "", nil); code != 200 {
		t.Fatal(code)
	}
	code, b = e.call(de, "GET", "/v1/quotes?sourceCountry=DE&sourceCurrency=EUR&destinationCountry=SG&destinationCurrency=SGD&amountCurrency=EUR&amount=98.50&finInstIdType=BICFI&finInstId=SRCPDEFFXXX", "", nil)
	if !strings.Contains(string(b), `"quotes":[]`) {
		t.Fatalf("%s", b)
	}
	// Fees and amounts for a PSP's own rate, and the fee formula.
	code, b = e.call(de, "GET", "/v1/fees-and-amounts/DE/EUR/SG/SGD/EUR/98.50/1.3774?finInstIdType=BICFI&finInstId=SRCPDEFFXXX", "", nil)
	if code != 200 || !strings.Contains(string(b), `"creditorAccountAmount":"135.00"`) {
		t.Fatalf("%d %s", code, b)
	}
	code, b = e.call(de, "GET", "/v1/fee-formulas/destination-agent-fee/SG/SGD", "", nil)
	if code != 200 || !strings.Contains(string(b), `"nominalFee":{"amount":"0.67","currency":"SGD"}`) || !strings.Contains(string(b), `T23:59:59+08:00`) {
		t.Fatalf("%d %s", code, b)
	}
	// Institutions directory and ETag caching.
	code, b = e.call(de, "GET", "/v1/countries/SG/fin-insts/psp", "", nil)
	if code != 200 || !strings.Contains(string(b), `"bicfi":["DSTPSGSGXXX"]`) {
		t.Fatalf("%d %s", code, b)
	}
	req, _ := http.NewRequest("GET", e.gw.URL+"/v1/countries/SG", nil)
	resp, err := e.clients[de].Do(req)
	e.must(err)
	resp.Body.Close()
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	resp, err = e.clients[de].Do(req)
	e.must(err)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Fatal(resp.StatusCode)
	}
	if code, _ = e.call(de, "GET", "/v1/fin-insts/any/IBAN/X", "", nil); code != 400 {
		t.Fatal(code)
	}
	if code, b = e.call(de, "GET", "/v1/fin-insts/any/BICFI/FXPRGB2LXXX", "", nil); code != 200 || !strings.Contains(string(b), `"roles":["fxp"]`) {
		t.Fatalf("%d %s", code, b)
	}
}

// TestInvestigationEndToEnd: pacs.028 from the Source IPS is answered from the ledger; a timed
// out HIGH payment's camt.056 is answered with camt.029 by the Destination IPS.
func TestInvestigationEndToEnd(t *testing.T) {
	e := setup(t)
	e.quote()
	if code, b := e.call(de, "POST", "/v1/iso20022/pacs008", "application/xml", e.pacs008("<InstrPrty>NORM</InstrPrty>", "<InstrPrty>HIGH</InstrPrty>")); code != 202 {
		t.Fatalf("%d %s", code, b)
	}
	e.sg.wait(t, "/iso20022/pacs008", 1)
	if code, b := e.call(de, "POST", "/v1/iso20022/pacs028", "application/xml", []byte(sample(t, "pacs.028.001.06_inbound.xml"))); code != 202 {
		t.Fatalf("%d %s", code, b)
	}
	st := e.de.wait(t, "/iso20022/pacs002", 1)
	root, err := xsd.Validate(xsd.Pacs002Out, st.Body)
	e.must(err)
	if s := iso.ReadPacs002(root); s.Status != "PDNG" {
		t.Fatalf("%+v", s)
	}
	e.advance(60 * time.Second)
	e.sg.wait(t, "/iso20022/camt056", 1)
	if code, b := e.call(sg, "POST", "/v1/iso20022/camt029", "application/xml", []byte(sample(t, "camt.029.001.13_inbound.xml"))); code != 202 {
		t.Fatalf("%d %s", code, b)
	}
	out, err := e.ledger.Evaluate(context.Background(), hub, "GetPayment", "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c")
	e.must(err)
	if !strings.Contains(string(out), `"cancellation":"CNCL"`) {
		t.Fatalf("%s", out)
	}
}

// TestOperationsEndToEnd: the operational feed, track and trace, the daily camt.054 closed by
// the timer with a download link, the FXP summary and track and trace, and service requests.
func TestOperationsEndToEnd(t *testing.T) {
	e := setup(t)
	e.quote()
	if code, b := e.call(de, "POST", "/v1/iso20022/pacs008", "application/xml", e.pacs008()); code != 202 {
		t.Fatalf("%d %s", code, b)
	}
	got := e.sg.wait(t, "/iso20022/pacs008", 1)
	root, _ := xsd.Validate(xsd.Pacs008Out, got.Body)
	st := strings.Replace(sample(t, "pacs.002.001.15_inbound.xml"), "20261128NXPS08100000001NXGWSGSGXXXX", iso.ReadPacs008(root).MsgID, 1)
	e.advance(4 * time.Second)
	e.call(sg, "POST", "/v1/iso20022/pacs002", "application/xml", []byte(st))
	e.de.wait(t, "/iso20022/pacs002", 1)
	const u = "3f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c"

	code, b := e.call(de, "GET", "/v1/track-and-trace/"+u, "", nil)
	if code != 200 || !strings.Contains(string(b), `"status":"ACCC"`) || !strings.Contains(string(b), `"statusSource":"DESTINATION"`) {
		t.Fatalf("%d %s", code, b)
	}
	if code, _ = e.call(de, "GET", "/v1/track-and-trace/9f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c", "", nil); code != 404 {
		t.Fatal(code)
	}
	code, b = e.call(sg, "GET", "/v1/operational-transactions?fromDate=20261128&toDate=20261128&direction=inbound", "", nil)
	if code != 200 || !strings.Contains(string(b), `"returnedCount":1`) || !strings.Contains(string(b), `"creditDebitIndicator":"CRDT"`) {
		t.Fatalf("%d %s", code, b)
	}
	if code, b = e.call(de, "GET", "/v1/operational-transactions?fromDate=20261128&toDate=20261128&direction=inbound", "", nil); !strings.Contains(string(b), `"returnedCount":0`) {
		t.Fatalf("%d %s", code, b)
	}
	code, b = e.call(fxp, "GET", "/v1/fxp-transaction-summary?fromDate=20261128&toDate=20261128", "", nil)
	if code != 200 || !strings.Contains(string(b), `"paymentCount":1`) || !strings.Contains(string(b), `"netAmount":"-135.67"`) {
		t.Fatalf("%d %s", code, b)
	}
	if code, b = e.call(fxp, "GET", "/v1/fxp-track-and-trace/"+u, "", nil); code != 200 || !strings.Contains(string(b), `"exchangeRate":"1.37740000"`) {
		t.Fatalf("%d %s", code, b)
	}
	// Today's report is not ready; after the Nexus Day ends the timer closes it.
	if code, _ = e.call(de, "GET", "/v1/camt054?date=20261128", "", nil); code != 409 {
		t.Fatal(code)
	}
	e.advance(7 * time.Hour) // 00:30 SGT on the 29th
	var manifest struct {
		Manifest struct {
			CloseVersion int            `json:"closeVersion"`
			Totals       map[string]int `json:"totals"`
			Files        []struct {
				URL       string `json:"url"`
				Checksums []struct{ Algorithm, Value string }
			} `json:"files"`
		} `json:"manifest"`
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		code, b = e.call(de, "GET", "/v1/camt054?date=20261128", "", nil)
		if code == 200 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	e.must(json.Unmarshal(b, &manifest))
	if manifest.Manifest.Totals["ACCC"] != 1 || len(manifest.Manifest.Files) != 1 {
		t.Fatalf("%s", b)
	}
	code, file := e.call(de, "GET", manifest.Manifest.Files[0].URL, "", nil)
	if code != 200 {
		t.Fatalf("%d %s", code, file)
	}
	if _, err := xsd.Validate(xsd.Camt054Out, file); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(file)
	if manifest.Manifest.Files[0].Checksums[1].Value != hex.EncodeToString(sum[:]) {
		t.Fatal("checksum")
	}
	// The link is the Source IPS's own: another participant cannot use it.
	if code, _ = e.call(sg, "GET", manifest.Manifest.Files[0].URL, "", nil); code != 403 {
		t.Fatal(code)
	}
	if code, b = e.call(fxp, "GET", "/v1/fxp-transaction-report?date=20261128", "", nil); code != 200 || !strings.Contains(string(b), `"reportType":"FXPTXN"`) {
		t.Fatalf("%d %s", code, b)
	}
	// Service request: 202 with a stable receipt, 409 on a reused key with other content.
	body := `{"category":"PARTICIPANT_SUPPORT_AND_REQUESTS","requestCode":"PAYMENT_INFORMATION_REQUEST","payloadVersion":"1.0",
		"recipient":{"type":"IPSO","ipsoId":"DIPSSGSGXXX.SGD"},"subject":"Status","description":"Customer asks.","payload":{"uetr":"` + u + `"}}`
	sr := func(b string) (int, []byte) {
		req, _ := http.NewRequest("POST", e.gw.URL+"/v1/service-requests", strings.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "7f2b1c9e-7a4d-4e8b-9c1a-5d6e7f8a9b0c")
		resp, err := e.clients[de].Do(req)
		e.must(err)
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}
	c1, r1 := sr(body)
	c2, r2 := sr(body)
	if c1 != 202 || c2 != 202 || string(r1) != string(r2) {
		t.Fatalf("%d %s / %d %s", c1, r1, c2, r2)
	}
	if c3, r3 := sr(strings.Replace(body, "Status", "Other", 1)); c3 != 409 || !strings.Contains(string(r3), "BE912") {
		t.Fatalf("%d %s", c3, r3)
	}
}
