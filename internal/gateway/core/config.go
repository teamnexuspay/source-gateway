// SPDX-License-Identifier: Apache-2.0

// Package core is the plumbing the Source and Destination gateway modules share: configuration,
// the ledger connection, mTLS identification of participants, outbound delivery and the chaincode
// event stream. It holds no business rules (those are in the chaincode) and no database: every
// payment, quote and timer lives on the ledger.
package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// Role is what an organisation does through this gateway.
type Role string

const (
	RoleSource      Role = "source"      // IPS operator sending payments (Source Gateway, M2)
	RoleDestination Role = "destination" // IPS operator receiving payments (Destination Gateway, M4)
	RoleFXP         Role = "fxp"         // FX provider (M8)
)

// Org is a participant this gateway serves. The gateway holds its Fabric identity and signs its
// ledger transactions with it (decision: the gateway signs with the organisation's key).
type Org struct {
	MSP   string `json:"msp"`
	Roles []Role `json:"roles"`
	// SHA-256 fingerprints (hex) of the client certificates allowed to call as this org (mTLS).
	ClientCerts []string `json:"clientCertSha256"`
	// Fabric identity: X.509 certificate and private key (PEM). On AWS, mount from Secrets Manager.
	CertPath string `json:"certPath"`
	KeyPath  string `json:"keyPath"`
	// Endpoint is the base URL of the org's hosted endpoints: ISO 20022 receiving endpoints for an
	// IPS (e.g. https://ips.example/iso20022/pacs008), the callback base for an FXP.
	Endpoint string `json:"endpoint"`
	// FXP only: HMAC key for payment notifications (spec 11.11).
	CallbackKeyID     string `json:"callbackKeyId,omitempty"`
	CallbackSecretEnv string `json:"callbackSecretEnv,omitempty"` // name of the env var holding the secret
}

func (o Org) Has(r Role) bool {
	for _, x := range o.Roles {
		if x == r {
			return true
		}
	}
	return false
}

// Config is the gateway configuration (JSON).
type Config struct {
	Listen string `json:"listen"` // e.g. ":8443"
	TLS    struct {
		Cert     string `json:"cert"`
		Key      string `json:"key"`
		ClientCA string `json:"clientCa"` // CA for participants' client certificates
	} `json:"tls"`
	Fabric struct {
		Peer         string   `json:"peer"`                   // host:port of a peer's gateway service
		PeerTLSCA    string   `json:"peerTlsCa"`              // PEM
		HostOverride string   `json:"hostOverride"`           // TLS server name, if different from host
		Channel      string   `json:"channel"`                // nexuspay
		Chaincode    string   `json:"chaincode"`              // nexuspay
		EventsMSP    string   `json:"eventsMsp"`              // identity used to read chaincode events
		IdentityMSPs []string `json:"identityMsps,omitempty"` // limit loaded Fabric identities (platform runs with hub only)
	} `json:"fabric"`
	Orgs []Org `json:"orgs"`
	// Hub is the operator's own identity (NexusPayMSP): needed by the destination module's timer.
	Hub *Org `json:"hub,omitempty"`
	// Delivery: client certificate this gateway presents to participants' endpoints.
	Delivery struct {
		Cert     string   `json:"cert"`
		Key      string   `json:"key"`
		CA       string   `json:"ca"`
		Timeout  Duration `json:"timeout"`
		Attempts int      `json:"attempts"`
	} `json:"delivery"`
	CheckpointDir string `json:"checkpointDir"` // where the event position is kept
	TimerOwner    string `json:"timerOwner"`    // destination or platform; exactly one runs ExpireDue
	// Reports: public base URL for download links, and the env var holding the secret that signs
	// links and feed cursors (share it across replicas).
	Reports struct {
		BaseURL   string `json:"baseUrl"`
		SecretEnv string `json:"secretEnv"`
	} `json:"reports"`
	TimerInterval Duration `json:"timerInterval"` // how often ExpireDue runs (default "1s")
}

// Duration is a time.Duration written as a string in JSON, e.g. "10s".
type Duration time.Duration

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration must be a string such as \"10s\"")
	}
	v, err := time.ParseDuration(s)
	*d = Duration(v)
	return err
}

// LoadConfig reads a JSON config file.
func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Fabric.Channel == "" {
		c.Fabric.Channel = "nexuspay"
	}
	if c.Fabric.Chaincode == "" {
		c.Fabric.Chaincode = "nexuspay"
	}
	if c.TimerInterval == 0 {
		c.TimerInterval = Duration(time.Second)
	}
	if c.Delivery.Timeout == 0 {
		c.Delivery.Timeout = Duration(10 * time.Second)
	}
	if c.Delivery.Attempts == 0 {
		c.Delivery.Attempts = 4
	}
	return &c, nil
}
