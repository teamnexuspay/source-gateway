// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/teamnexuspay/source-gateway/internal/nexus/ids"
)

// ServiceRequest is a Service Desk submission (spec 11.9 / 11.12, POST /v1/service-requests).
// It must carry no customer PII; it is kept on the ledger so the recipient and the operator see
// the same record.
type ServiceRequest struct {
	IdempotencyKey string          `json:"idempotencyKey"`
	Category       string          `json:"category"`
	RequestCode    string          `json:"requestCode"`
	PayloadVersion string          `json:"payloadVersion"`
	Recipient      Recipient       `json:"recipient"`
	Subject        string          `json:"subject"`
	Description    string          `json:"description"`
	Payload        json.RawMessage `json:"payload"`
}

// Recipient of a service request: NGO, NGP, IPSO (ipsoId BIC.CCY) or FXP (fxpId).
type Recipient struct {
	Type   string `json:"type"`
	IPSOID string `json:"ipsoId,omitempty"`
	FXPID  string `json:"fxpId,omitempty"`
}

// ServiceReceipt is the 202 answer; replays return the same receipt.
type ServiceReceipt struct {
	RequestID  string         `json:"requestId"`
	Status     string         `json:"status"`
	AcceptedAt time.Time      `json:"acceptedAt"`
	From       string         `json:"from"`
	Hash       string         `json:"hash"`
	Request    ServiceRequest `json:"request"`
}

// serviceCatalogue lists request codes by category with the recipients allowed (spec 11.9).
var serviceCatalogue = map[string]map[string][]string{
	"PARTICIPANT_SUPPORT_AND_REQUESTS": {
		"TECHNICAL_SUPPORT": {"NGO"}, "PARTICIPANT_SUPPORT": {"NGO"}, "NEXUS_PORTAL_SUPPORT": {"NGO"},
		"MTLS_CERTIFICATE_EXPIRY": {"NGO"}, "CONFIDENTIAL_DISCLOSURE_REQUEST": {"NGP"}, "REFERENCE_DATA_CHANGE": {"NGO"},
		"PAYMENT_RECALL": {"IPSO"}, "PAYMENT_INFORMATION_REQUEST": {"IPSO"},
	},
	"PARTICIPANT_MANAGEMENT": {
		"IPSO_ONBOARDING_APPLICATION": {"NGO"}, "PSP_ONBOARDING_APPLICATION": {"NGO"}, "SAP_ONBOARDING_APPLICATION": {"NGO"},
		"PDO_ONBOARDING_APPLICATION": {"NGO"}, "FXP_KYB_REQUEST": {"FXP"}, "DIRECT_PARTICIPANT_WITHDRAWAL": {"NGO"},
		"SAP_SETTLEMENT_ACCOUNT_VALIDATION": {"NGO"}, "PSP_SERVICE_NOTIFICATION": {"NGO"},
	},
	"INCIDENT_AND_AVAILABILITY": {
		"TECHNICAL_INCIDENT": {"NGO"}, "SECURITY_INCIDENT": {"NGO"}, "PARTICIPANT_OUTAGE": {"NGO"}, "PLANNED_DOWNTIME": {"NGO"},
	},
	"DISPUTE_AND_RESOLUTION": {
		"DISPUTE_TRANSACTION_PROCESSING": {"IPSO"}, "DISPUTE_FRAUD_OR_SCAM": {"IPSO"}, "DISPUTE_SCHEME_NON_COMPLIANCE": {"IPSO"},
		"RECONCILIATION_DISCREPANCY": {"IPSO"}, "SCHEME_FEE_QUERY": {"NGP"},
	},
	"FEEDBACK_AND_COMPLAINT": {"FEEDBACK_AND_COMPLAINT": {"NGO"}},
}

// SubmitServiceRequest records a service request once per idempotency key: the same key with
// the same content returns the original receipt; with different content it is a conflict
// (BE912). FXPs may address only NGO or NGP.
func SubmitServiceRequest(c *Ctx, r ServiceRequest) (ServiceReceipt, error) {
	return SubmitServiceRequestFor(c, r, c.Caller)
}

// SubmitServiceRequestFor records a participant request submitted by the trusted hub API.
func SubmitServiceRequestFor(c *Ctx, r ServiceRequest, from string) (ServiceReceipt, error) {
	if from != c.Caller && !c.isHub() {
		return ServiceReceipt{}, fmt.Errorf("%w: cannot submit on behalf of %s", ErrForbidden, from)
	}
	if !ids.ValidUUID(r.IdempotencyKey) {
		return ServiceReceipt{}, fmt.Errorf("%w: Idempotency-Key must be a lowercase UUID v4", ErrInvalid)
	}
	codes, ok := serviceCatalogue[r.Category]
	allowed, ok2 := codes[r.RequestCode]
	if !ok || !ok2 {
		return ServiceReceipt{}, fmt.Errorf("%w: category and requestCode do not match the catalogue", ErrInvalid)
	}
	if r.PayloadVersion != "1.0" {
		return ServiceReceipt{}, fmt.Errorf("%w: payloadVersion must be 1.0", ErrInvalid)
	}
	if !has(allowed, r.Recipient.Type) {
		return ServiceReceipt{}, fmt.Errorf("%w: %s requests go to %v", ErrForbidden, r.RequestCode, allowed)
	}
	if _, isFXP, _ := c.fxp(from); isFXP && r.Recipient.Type != "NGO" && r.Recipient.Type != "NGP" {
		return ServiceReceipt{}, fmt.Errorf("%w: FXPs may address only NGO or NGP", ErrForbidden)
	}
	if r.Recipient.Type == "IPSO" && len(r.Recipient.IPSOID) != 15 {
		return ServiceReceipt{}, fmt.Errorf("%w: recipient.ipsoId must be BIC.CCY (15 characters)", ErrInvalid)
	}
	if n := len([]rune(r.Subject)); n < 1 || n > 200 {
		return ServiceReceipt{}, fmt.Errorf("%w: subject must be 1–200 characters", ErrInvalid)
	}
	if n := len([]rune(r.Description)); n < 1 || n > 10000 {
		return ServiceReceipt{}, fmt.Errorf("%w: description must be 1–10,000 characters", ErrInvalid)
	}
	var payload map[string]any
	if err := json.Unmarshal(r.Payload, &payload); err != nil {
		return ServiceReceipt{}, fmt.Errorf("%w: payload must be a JSON object", ErrInvalid)
	}
	if r.RequestCode == "PAYMENT_RECALL" || r.RequestCode == "PAYMENT_INFORMATION_REQUEST" {
		u, _ := payload["uetr"].(string)
		if !ids.ValidUUID(u) {
			return ServiceReceipt{}, fmt.Errorf("%w: payload.uetr is required", ErrInvalid)
		}
	}
	if (r.RequestCode == "PARTICIPANT_OUTAGE" || r.RequestCode == "PLANNED_DOWNTIME") && payload["start"] == nil {
		return ServiceReceipt{}, fmt.Errorf("%w: payload.start is required", ErrInvalid)
	}
	if r.RequestCode == "SCHEME_FEE_QUERY" && payload["billingPeriod"] == nil {
		return ServiceReceipt{}, fmt.Errorf("%w: payload.billingPeriod is required", ErrInvalid)
	}
	body, _ := json.Marshal(r)
	h := hash(body)
	key := c.key("svcreq", from, r.IdempotencyKey)
	var prev ServiceReceipt
	if ok, err := c.get(key, &prev); err != nil {
		return prev, err
	} else if ok {
		if prev.Hash != h {
			return ServiceReceipt{}, fmt.Errorf("%w: BE912 same Idempotency-Key, different content", ErrConflict)
		}
		return prev, nil
	}
	rc := ServiceReceipt{RequestID: ids.UUIDFromSeed(c.TxID, "service-request"), Status: "ACCEPTED", AcceptedAt: c.Now,
		From: from, Hash: h, Request: r}
	return rc, c.put(key, rc)
}
