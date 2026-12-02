// SPDX-License-Identifier: Apache-2.0

// Package model is the nexuspay chaincode's business logic, written against a small Store
// interface instead of the Fabric shim so it runs, and is tested, without a peer. Package
// contract adapts it to Fabric. Everything here is deterministic: the clock is the transaction
// timestamp and identifiers are derived from the transaction ID, so every endorsing peer
// computes the same result.
//
// Data placement (spec 11.x "On NexusPay"): reference data and payment status records are
// public channel state with no personal data; full ISO 20022 messages are kept only in the
// private data collection of the IPS they belong to ("pdc_<MSP ID>").
package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// KV is one result of a partial-key query.
type KV struct {
	Key   string
	Value []byte
}

// Store is what the logic needs from the ledger.
type Store interface {
	GetState(key string) ([]byte, error)
	PutState(key string, value []byte) error
	DelState(key string) error
	GetPrivateData(collection, key string) ([]byte, error)
	PutPrivateData(collection, key string, value []byte) error
	CreateCompositeKey(objectType string, attributes []string) (string, error)
	// ByPartialKey lists keys of objectType whose attributes start with attrs, in key order,
	// stopping after limit results (0 = no limit).
	ByPartialKey(objectType string, attrs []string, limit int) ([]KV, error)
}

// Ctx is one transaction.
type Ctx struct {
	S         Store
	Now       time.Time // transaction timestamp, UTC
	TxID      string
	Caller    string // MSP ID of the submitting identity
	Transient map[string][]byte
	Demo      bool
}

// Errors. ErrForbidden and ErrNotFound abort the transaction; business rejections of a payment
// do not use errors (the rejection is recorded and a pacs.002 RJCT is produced instead).
var (
	ErrForbidden = errors.New("forbidden")
	ErrNotFound  = errors.New("not found")
	ErrInvalid   = errors.New("invalid")
	ErrConflict  = errors.New("conflict")
)

func (c *Ctx) key(objectType string, attrs ...string) string {
	if c.Demo && demoScopedKey(objectType) {
		attrs = append([]string{"demo"}, attrs...)
	}
	k, err := c.S.CreateCompositeKey(objectType, attrs)
	if err != nil {
		panic(err) // only fails for invalid UTF-8 or U+0000, which inputs are checked against
	}
	return k
}

func demoScopedKey(objectType string) bool {
	switch objectType {
	case "payment", "quote", "lookup", "msgid", "msg", "pday", "deadline", "invest", "ldeadline", "manifest", "ticket", "svcreq":
		return true
	default:
		return false
	}
}

func DemoFromTransient(transient map[string][]byte) (bool, error) {
	value := string(transient["demo"])
	switch value {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("%w: transient demo must be true or false", ErrInvalid)
	}
}

func (c *Ctx) get(key string, v any) (bool, error) {
	b, err := c.S.GetState(key)
	if err != nil || b == nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func (c *Ctx) put(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.S.PutState(key, b)
}

// Collection is the private data collection of an organisation (see collections_config.json).
func Collection(msp string) string { return "pdc_" + msp }

// ---- configuration ----

type config struct {
	HubMSP string `json:"hubMsp"`
}

// Configure records the caller's organisation as the hub (the NexusPay Technical Operator). It
// works once, right after the chaincode is deployed.
func Configure(c *Ctx) (string, error) {
	var cfg config
	if ok, err := c.get(c.key("config"), &cfg); err != nil {
		return "", err
	} else if ok {
		return "", fmt.Errorf("%w: already configured (hub %s)", ErrForbidden, cfg.HubMSP)
	}
	if c.Caller == "" {
		return "", fmt.Errorf("%w: no caller identity", ErrForbidden)
	}
	return c.Caller, c.put(c.key("config"), config{HubMSP: c.Caller})
}

func (c *Ctx) hub() (string, error) {
	var cfg config
	ok, err := c.get(c.key("config"), &cfg)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("chaincode not configured: call Configure from the hub organisation")
	}
	return cfg.HubMSP, nil
}

func (c *Ctx) requireHub() error {
	h, err := c.hub()
	if err != nil {
		return err
	}
	if c.Caller != h {
		return fmt.Errorf("%w: only the hub (%s) may do this", ErrForbidden, h)
	}
	return nil
}

func (c *Ctx) isHub() bool {
	h, err := c.hub()
	return err == nil && h == c.Caller
}

// ---- events ----

// Delivery tells a gateway that a message waits in an IPS's private data collection.
type Delivery struct {
	To   string `json:"to"`   // MSP ID of the receiving IPS
	Role string `json:"role"` // "source" or "destination": which gateway module delivers it
	Kind string `json:"kind"` // pacs.008, pacs.002, camt.056, admi.002
	Key  string `json:"key"`  // Message ID; read it with GetOutbound
	UETR string `json:"uetr,omitempty"`
}

// FXPNotification tells an FXP that a payment using its quote completed (spec 11.11
// PAYMENT_COMPLETED). No personal data: PSPs are identified by their institution IDs.
type FXPNotification struct {
	FXP                 string `json:"fxp"`
	UETR                string `json:"uetr"`
	QuoteID             string `json:"quoteId"`
	RateID              string `json:"fxpRateId"`
	Rate                string `json:"exchangeRate"`
	SourceCurrency      string `json:"sourceCurrency"`
	SourceAmount        string `json:"sourceAmount"`
	SourcePSP           string `json:"sourcePspId"`
	DestinationCurrency string `json:"destinationCurrency"`
	DestinationAmount   string `json:"destinationAmount"`
	DestinationPSP      string `json:"destinationPspId"`
	CompletedAt         string `json:"completedAt"`
}

// Event is the single chaincode event a transaction may emit (Fabric allows one per
// transaction), so it carries every delivery and notification the transaction produced.
type Event struct {
	Type          string            `json:"type"`
	TxID          string            `json:"txId"`
	Demo          bool              `json:"demo,omitempty"`
	Deliveries    []Delivery        `json:"deliveries,omitempty"`
	Notifications []FXPNotification `json:"notifications,omitempty"`
	Overdue       []string          `json:"overdue,omitempty"` // UETRs of NORM payments past their window
	Tickets       []Ticket          `json:"tickets,omitempty"` // Service Desk tickets raised (spec 11.4.4)
}

// Ticket is a Service Desk case the hub raises for an IPS operator (no personal data).
type Ticket struct {
	UETR   string    `json:"uetr"`
	For    string    `json:"for"`    // MSP ID of the IPS that must act
	Reason string    `json:"reason"` // NO_RESPONSE, STILL_PENDING, CANCELLATION_REFUSED, DELIVERY_FAILED
	At     time.Time `json:"at"`
}

// EventName is the chaincode event name the gateways subscribe to.
const EventName = "nexuspay"
