// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

// Deliverer posts messages to participants' hosted endpoints with retries.
type Deliverer struct {
	Client   *http.Client
	Attempts int
	Backoff  time.Duration
	Log      *slog.Logger
}

// NewDeliverer builds an HTTPS client presenting the gateway's client certificate.
func NewDeliverer(c *Config, log *slog.Logger) (*Deliverer, error) {
	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.Delivery.Cert != "" {
		cert, err := tls.LoadX509KeyPair(c.Delivery.Cert, c.Delivery.Key)
		if err != nil {
			return nil, fmt.Errorf("delivery certificate: %w", err)
		}
		tc.Certificates = []tls.Certificate{cert}
	}
	if c.Delivery.CA != "" {
		pem, err := os.ReadFile(c.Delivery.CA)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(pem)
		tc.RootCAs = pool
	}
	return &Deliverer{Client: &http.Client{Timeout: time.Duration(c.Delivery.Timeout), Transport: &http.Transport{TLSClientConfig: tc}},
		Attempts: c.Delivery.Attempts, Backoff: 250 * time.Millisecond, Log: log}, nil
}

// ISOPath is where an IPS hosts the receiving endpoint for a message kind, e.g. pacs.008 →
// /iso20022/pacs008 (spec 11.7).
func ISOPath(kind string) string { return "/iso20022/" + strings.ReplaceAll(kind, ".", "") }

// ISO delivers one ISO 20022 message to an IPS. Retries on network errors and 5xx (receivers
// deduplicate by Message ID); a 4xx is final.
func (d *Deliverer) ISO(ctx context.Context, o Org, kind string, xml []byte, demo bool) error {
	return d.post(ctx, strings.TrimRight(o.Endpoint, "/")+ISOPath(kind), "application/xml", xml, demo, nil)
}

func (d *Deliverer) post(ctx context.Context, target, ct string, body []byte, demo bool, sign func(*http.Request)) error {
	var last error
	wait := d.Backoff
	for i := 0; i < max(1, d.Attempts); i++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", ct)
		if demo {
			req.Header.Set("X-Demo-Mode", "true")
		}
		if sign != nil {
			sign(req)
		}
		resp, err := d.Client.Do(req)
		if err == nil {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
			resp.Body.Close()
			if resp.StatusCode < 300 {
				return nil
			}
			last = fmt.Errorf("%s answered %d", target, resp.StatusCode)
			if resp.StatusCode < 500 {
				return Permanent{last}
			}
		} else {
			last = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait *= 2
	}
	return last
}

// Permanent marks a delivery the receiver refused (4xx): retrying will not help.
type Permanent struct{ Err error }

func (p Permanent) Error() string { return p.Err.Error() }
func (p Permanent) Unwrap() error { return p.Err }

// PaymentCompleted is the FXP callback body (spec 11.11; no extra fields allowed).
type PaymentCompleted struct {
	EventType   string        `json:"eventType"`
	EventTime   string        `json:"eventTime"`
	UETR        string        `json:"uetr"`
	CompletedAt string        `json:"completedAt"`
	Source      CallbackParty `json:"source"`
	Destination CallbackParty `json:"destination"`
	Rate        string        `json:"exchangeRate"`
	RateID      string        `json:"fxpRateId,omitempty"`
}

// CallbackParty is one side of a completed payment.
type CallbackParty struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
	PSPID    string `json:"pspId"`
}

// NotifyFXP posts PAYMENT_COMPLETED to the FXP, signed with HMAC-SHA256 per RFC 9421 and with
// an RFC 9530 Content-Digest, as spec 11.11 requires.
func (d *Deliverer) NotifyFXP(ctx context.Context, o Org, n PaymentCompleted, now time.Time) error {
	return d.NotifyFXPDemo(ctx, o, n, now, false)
}

// NotifyFXPDemo posts PAYMENT_COMPLETED with the demo-mode header when the originating payment
// is isolated from live traffic.
func (d *Deliverer) NotifyFXPDemo(ctx context.Context, o Org, n PaymentCompleted, now time.Time, demo bool) error {
	secret := os.Getenv(o.CallbackSecretEnv)
	if secret == "" {
		return fmt.Errorf("no callback secret for %s (env %s)", o.MSP, o.CallbackSecretEnv)
	}
	body, err := json.Marshal(n)
	if err != nil {
		return err
	}
	target := strings.TrimRight(o.Endpoint, "/") + "/v1/nexus/payment-notifications"
	return d.post(ctx, target, "application/json", body, demo, func(r *http.Request) {
		SignHMAC(r, body, o.CallbackKeyID, []byte(secret), now)
	})
}

// SignHMAC adds Content-Digest, Signature-Input and Signature (RFC 9421, alg hmac-sha256,
// tag nexus-v1, expires = created + 300 s) covering method, authority, path, query,
// content-type and content-digest.
func SignHMAC(r *http.Request, body []byte, keyID string, secret []byte, now time.Time) {
	sum := sha512.Sum512(body)
	digest := "sha-512=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":"
	r.Header.Set("Content-Digest", digest)
	created := now.Unix()
	params := fmt.Sprintf(`("@method" "@authority" "@path" "@query" "content-type" "content-digest");created=%d;expires=%d;keyid=%q;alg="hmac-sha256";tag="nexus-v1"`,
		created, created+300, keyID)
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(SignatureBase(r, digest, params)))
	r.Header.Set("Signature-Input", "sig1="+params)
	r.Header.Set("Signature", "sig1=:"+base64.StdEncoding.EncodeToString(m.Sum(nil))+":")
}

func sha512Sum(b []byte) []byte { h := sha512.Sum512(b); return h[:] }

// SignatureBase builds the RFC 9421 signature base for the covered components above.
func SignatureBase(r *http.Request, digest, params string) string {
	q := "?" + r.URL.RawQuery
	host := r.URL.Host
	if r.Host != "" {
		host = r.Host
	}
	path := r.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	return strings.Join([]string{
		`"@method": ` + r.Method,
		`"@authority": ` + strings.ToLower(host),
		`"@path": ` + path,
		`"@query": ` + q,
		`"content-type": ` + r.Header.Get("Content-Type"),
		`"content-digest": ` + digest,
		`"@signature-params": ` + params,
	}, "\n")
}
