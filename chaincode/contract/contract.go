// SPDX-License-Identifier: Apache-2.0

// Package contract is the Fabric adapter of the nexuspay chaincode: each method reads the
// transaction context (MSP ID, transaction timestamp and ID, transient data), runs the logic
// through package api and emits the one chaincode event a transaction may carry.
package contract

import (
	"encoding/json"

	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
	"github.com/teamnexuspay/source-gateway/chaincode/api"
	"github.com/teamnexuspay/source-gateway/chaincode/model"
)

// NexusPay is the chaincode.
type NexusPay struct {
	contractapi.Contract
}

func run(ctx contractapi.TransactionContextInterface, fn string, args ...string) (string, error) {
	stub := ctx.GetStub()
	msp, err := ctx.GetClientIdentity().GetMSPID()
	if err != nil {
		return "", err
	}
	ts, err := stub.GetTxTimestamp()
	if err != nil {
		return "", err
	}
	transient, err := stub.GetTransient()
	if err != nil {
		return "", err
	}
	demo, err := model.DemoFromTransient(transient)
	if err != nil {
		return "", err
	}
	c := &model.Ctx{S: store{stub}, Now: ts.AsTime().UTC(), TxID: stub.GetTxID(), Caller: msp, Transient: transient, Demo: demo}
	out, ev, err := api.Invoke(c, fn, args)
	if err != nil {
		return "", err
	}
	if ev != nil {
		b, err := json.Marshal(ev)
		if err != nil {
			return "", err
		}
		if err := stub.SetEvent(model.EventName, b); err != nil {
			return "", err
		}
	}
	return string(out), nil
}

// Configure records the caller's organisation as the hub; once, after deployment.
func (NexusPay) Configure(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "Configure")
}

// PutCountry adds or replaces a country's reference data (hub).
func (NexusPay) PutCountry(ctx contractapi.TransactionContextInterface, countryJSON string) (string, error) {
	return run(ctx, "PutCountry", countryJSON)
}

// PutFXP registers an FX provider (hub).
func (NexusPay) PutFXP(ctx contractapi.TransactionContextInterface, fxpJSON string) (string, error) {
	return run(ctx, "PutFXP", fxpJSON)
}

// PutFXPAccount records an FXP account at a SAP (hub).
func (NexusPay) PutFXPAccount(ctx contractapi.TransactionContextInterface, accountJSON string) (string, error) {
	return run(ctx, "PutFXPAccount", accountJSON)
}

// PutPSP onboards a PSP (its IPS or the hub).
func (NexusPay) PutPSP(ctx contractapi.TransactionContextInterface, pspJSON string) (string, error) {
	return run(ctx, "PutPSP", pspJSON)
}

// PublishRate stores the calling FXP's rate for a corridor.
func (NexusPay) PublishRate(ctx contractapi.TransactionContextInterface, rateJSON string) (string, error) {
	return run(ctx, "PublishRate", rateJSON)
}

// WithdrawRate expires the calling FXP's rate for a corridor.
func (NexusPay) WithdrawRate(ctx contractapi.TransactionContextInterface, corridorJSON string) (string, error) {
	return run(ctx, "WithdrawRate", corridorJSON)
}

// CreateQuotes computes and stores quotes (source IPS, for its PSP).
func (NexusPay) CreateQuotes(ctx contractapi.TransactionContextInterface, requestJSON string) (string, error) {
	return run(ctx, "CreateQuotes", requestJSON)
}

// SubmitPayment takes the source pacs.008 from the transient field "pacs008".
func (NexusPay) SubmitPayment(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "SubmitPayment")
}

// RecordStatus takes the destination pacs.002 from the transient field "pacs002".
func (NexusPay) RecordStatus(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "RecordStatus")
}

// SubmitLookup takes the source acmt.023 from the transient field "acmt023".
func (NexusPay) SubmitLookup(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "SubmitLookup")
}

// RecordLookupReport takes the destination acmt.024 from the transient field "acmt024".
func (NexusPay) RecordLookupReport(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "RecordLookupReport")
}

// GetLookup returns a lookup's public record.
func (NexusPay) GetLookup(ctx contractapi.TransactionContextInterface, verificationID string) (string, error) {
	return run(ctx, "GetLookup", verificationID)
}

// ExpireDue applies the 60-second window to payments past their deadline (hub).
func (NexusPay) ExpireDue(ctx contractapi.TransactionContextInterface, limit string) (string, error) {
	return run(ctx, "ExpireDue", limit)
}

// ExpireDueForMode runs one timer pass against a single ledger mode.
func (NexusPay) ExpireDueForMode(ctx contractapi.TransactionContextInterface, limit, mode string) (string, error) {
	return run(ctx, "ExpireDueForMode", limit, mode)
}

// GetCountry returns one country.
func (NexusPay) GetCountry(ctx contractapi.TransactionContextInterface, code string) (string, error) {
	return run(ctx, "GetCountry", code)
}

// ListCountries returns all countries.
func (NexusPay) ListCountries(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "ListCountries")
}

// GetQuote returns a stored quote.
func (NexusPay) GetQuote(ctx contractapi.TransactionContextInterface, quoteID string) (string, error) {
	return run(ctx, "GetQuote", quoteID)
}

// GetFeeFormula returns the destination PSP fee formula.
func (NexusPay) GetFeeFormula(ctx contractapi.TransactionContextInterface, country, currency string) (string, error) {
	return run(ctx, "GetFeeFormula", country, currency)
}

// GetOutbound returns a message waiting for the caller in its private data collection.
func (NexusPay) GetOutbound(ctx contractapi.TransactionContextInterface, msgID string) (string, error) {
	return run(ctx, "GetOutbound", msgID)
}

// GetOutboundForMode reads one outbound message without crossing the live/demo partition.
func (NexusPay) GetOutboundForMode(ctx contractapi.TransactionContextInterface, msgID, mode string) (string, error) {
	return run(ctx, "GetOutboundForMode", msgID, mode)
}

// GetOutboundForParty reads one participant's outbound message as the trusted hub.
func (NexusPay) GetOutboundForParty(ctx contractapi.TransactionContextInterface, msgID, participant, mode string) (string, error) {
	return run(ctx, "GetOutboundForParty", msgID, participant, mode)
}

// GetPayment returns a payment's public record.
func (NexusPay) GetPayment(ctx contractapi.TransactionContextInterface, uetr string) (string, error) {
	return run(ctx, "GetPayment", uetr)
}

// GetPaymentForMode reads one payment without crossing the live/demo partition.
func (NexusPay) GetPaymentForMode(ctx contractapi.TransactionContextInterface, uetr, mode string) (string, error) {
	return run(ctx, "GetPaymentForMode", uetr, mode)
}

// GetPaymentForParty reads a payment on behalf of a participant.
func (NexusPay) GetPaymentForParty(ctx contractapi.TransactionContextInterface, uetr, participant, mode string) (string, error) {
	return run(ctx, "GetPaymentForParty", uetr, participant, mode)
}

// GetQuoteForMode reads one quote without crossing the live/demo partition.
func (NexusPay) GetQuoteForMode(ctx contractapi.TransactionContextInterface, quoteID, mode string) (string, error) {
	return run(ctx, "GetQuoteForMode", quoteID, mode)
}

// GetLookupForMode reads one lookup without crossing the live/demo partition.
func (NexusPay) GetLookupForMode(ctx contractapi.TransactionContextInterface, verificationID, mode string) (string, error) {
	return run(ctx, "GetLookupForMode", verificationID, mode)
}

// ListTransactionsForMode lists payments in one mode only.
func (NexusPay) ListTransactionsForMode(ctx contractapi.TransactionContextInterface, fromDate, toDate, mode string) (string, error) {
	return run(ctx, "ListTransactionsForMode", fromDate, toDate, mode)
}

// ListTransactionsForParty applies participant visibility while called by the hub.
func (NexusPay) ListTransactionsForParty(ctx contractapi.TransactionContextInterface, fromDate, toDate, mode, participant string) (string, error) {
	return run(ctx, "ListTransactionsForParty", fromDate, toDate, mode, participant)
}

// GetManifestForMode reads a report manifest in one mode only.
func (NexusPay) GetManifestForMode(ctx contractapi.TransactionContextInterface, typ, participant, day, mode string) (string, error) {
	return run(ctx, "GetManifestForMode", typ, participant, day, mode)
}

// GetManifestForParty reads a report manifest for the authenticated participant.
func (NexusPay) GetManifestForParty(ctx contractapi.TransactionContextInterface, typ, participant, day, mode string) (string, error) {
	return run(ctx, "GetManifestForParty", typ, participant, day, mode)
}

// GetReportFileForParty returns a report file from the participant's private collection.
func (NexusPay) GetReportFileForParty(ctx contractapi.TransactionContextInterface, name, participant, mode string) (string, error) {
	return run(ctx, "GetReportFileForParty", name, participant, mode)
}

// SubmitServiceRequestFor records a service request on behalf of a participant.
func (NexusPay) SubmitServiceRequestFor(ctx contractapi.TransactionContextInterface, participant, requestJSON string) (string, error) {
	return run(ctx, "SubmitServiceRequestFor", participant, requestJSON)
}

// PutTier creates or replaces the calling FXP's tier improvement.
func (NexusPay) PutTier(ctx contractapi.TransactionContextInterface, tierJSON string) (string, error) {
	return run(ctx, "PutTier", tierJSON)
}

// WithdrawTier withdraws one of the calling FXP's tiers.
func (NexusPay) WithdrawTier(ctx contractapi.TransactionContextInterface, tierID string) (string, error) {
	return run(ctx, "WithdrawTier", tierID)
}

// GetTier returns one of the calling FXP's tiers.
func (NexusPay) GetTier(ctx contractapi.TransactionContextInterface, tierID string) (string, error) {
	return run(ctx, "GetTier", tierID)
}

// ListTiers lists the calling FXP's tiers ("true" for history).
func (NexusPay) ListTiers(ctx contractapi.TransactionContextInterface, includeExpired string) (string, error) {
	return run(ctx, "ListTiers", includeExpired)
}

// PutRelationship creates an FXP–PSP relationship (hub).
func (NexusPay) PutRelationship(ctx contractapi.TransactionContextInterface, relationshipJSON string) (string, error) {
	return run(ctx, "PutRelationship", relationshipJSON)
}

// EndRelationship ends an FXP–PSP relationship (hub).
func (NexusPay) EndRelationship(ctx contractapi.TransactionContextInterface, relationshipJSON string) (string, error) {
	return run(ctx, "EndRelationship", relationshipJSON)
}

// SetPSPImprovement sets the calling FXP's improvement for a PSP.
func (NexusPay) SetPSPImprovement(ctx contractapi.TransactionContextInterface, relationshipJSON string) (string, error) {
	return run(ctx, "SetPSPImprovement", relationshipJSON)
}

// GetRelationship returns the calling FXP's relationship with a PSP.
func (NexusPay) GetRelationship(ctx contractapi.TransactionContextInterface, pspJSON string) (string, error) {
	return run(ctx, "GetRelationship", pspJSON)
}

// ListRelationships lists an FXP's relationships (empty: the caller's).
func (NexusPay) ListRelationships(ctx contractapi.TransactionContextInterface, fxpMSP string) (string, error) {
	return run(ctx, "ListRelationships", fxpMSP)
}

// ListRates lists the calling FXP's rates ("true" for history).
func (NexusPay) ListRates(ctx contractapi.TransactionContextInterface, includeExpired string) (string, error) {
	return run(ctx, "ListRates", includeExpired)
}

// WithdrawRateByID withdraws one of the calling FXP's live rates.
func (NexusPay) WithdrawRateByID(ctx contractapi.TransactionContextInterface, rateID string) (string, error) {
	return run(ctx, "WithdrawRateByID", rateID)
}

// PutAddressTypes replaces a country's address types (its IPS or the hub).
func (NexusPay) PutAddressTypes(ctx contractapi.TransactionContextInterface, addressTypesJSON string) (string, error) {
	return run(ctx, "PutAddressTypes", addressTypesJSON)
}

// GetAddressTypes returns a country's address types and inputs.
func (NexusPay) GetAddressTypes(ctx contractapi.TransactionContextInterface, countryCode string) (string, error) {
	return run(ctx, "GetAddressTypes", countryCode)
}

// PutSAP registers a Settlement Access Provider (hub).
func (NexusPay) PutSAP(ctx contractapi.TransactionContextInterface, sapJSON string) (string, error) {
	return run(ctx, "PutSAP", sapJSON)
}

// ListInstitutions returns the PSP, FXP and SAP directory.
func (NexusPay) ListInstitutions(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "ListInstitutions")
}

// PutOwnFXAccount registers a Source PSP's own-FX account at a Destination SAP.
func (NexusPay) PutOwnFXAccount(ctx contractapi.TransactionContextInterface, accountJSON string) (string, error) {
	return run(ctx, "PutOwnFXAccount", accountJSON)
}

// FeesAndAmounts computes amounts for a PSP's own rate (stateless).
func (NexusPay) FeesAndAmounts(ctx contractapi.TransactionContextInterface, requestJSON string) (string, error) {
	return run(ctx, "FeesAndAmounts", requestJSON)
}

// RequestStatus answers the source pacs.028 from the transient field "pacs028".
func (NexusPay) RequestStatus(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "RequestStatus")
}

// RecordResolution takes the destination camt.029 from the transient field "camt029".
func (NexusPay) RecordResolution(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "RecordResolution")
}

// GetReturnTrace returns a payment with its original or returns.
func (NexusPay) GetReturnTrace(ctx contractapi.TransactionContextInterface, uetr string) (string, error) {
	return run(ctx, "GetReturnTrace", uetr)
}

// GetReturnTraceForMode reads a payment and its linked return legs in one mode only.
func (NexusPay) GetReturnTraceForMode(ctx contractapi.TransactionContextInterface, uetr, mode string) (string, error) {
	return run(ctx, "GetReturnTraceForMode", uetr, mode)
}

// ListTickets lists Service Desk tickets (all to the hub, its own to an IPS).
func (NexusPay) ListTickets(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "ListTickets")
}

// ListTicketsForMode returns tickets in one mode only.
func (NexusPay) ListTicketsForMode(ctx contractapi.TransactionContextInterface, mode string) (string, error) {
	return run(ctx, "ListTicketsForMode", mode)
}

// ListTransactions lists the caller's payments for a range of Nexus Days.
func (NexusPay) ListTransactions(ctx contractapi.TransactionContextInterface, fromDate string, toDate string) (string, error) {
	return run(ctx, "ListTransactions", fromDate, toDate)
}

// CloseDay builds a participant's report for a closed Nexus Day (hub).
func (NexusPay) CloseDay(ctx contractapi.TransactionContextInterface, inputJSON string) (string, error) {
	return run(ctx, "CloseDay", inputJSON)
}

// GetManifest returns a report manifest.
func (NexusPay) GetManifest(ctx contractapi.TransactionContextInterface, reportType string, participantMSP string, nexusDay string) (string, error) {
	return run(ctx, "GetManifest", reportType, participantMSP, nexusDay)
}

// GetReportFile returns a report file from the caller's collection.
func (NexusPay) GetReportFile(ctx contractapi.TransactionContextInterface, name string) (string, error) {
	return run(ctx, "GetReportFile", name)
}

// GetReportFileForMode reads a participant's report file within one mode.
func (NexusPay) GetReportFileForMode(ctx contractapi.TransactionContextInterface, name, mode string) (string, error) {
	return run(ctx, "GetReportFileForMode", name, mode)
}

// SubmitServiceRequest records a Service Desk request (idempotent).
func (NexusPay) SubmitServiceRequest(ctx contractapi.TransactionContextInterface, requestJSON string) (string, error) {
	return run(ctx, "SubmitServiceRequest", requestJSON)
}

// ReportParticipants lists the organisations that get a daily report (hub).
func (NexusPay) ReportParticipants(ctx contractapi.TransactionContextInterface) (string, error) {
	return run(ctx, "ReportParticipants")
}

// store adapts the Fabric stub to model.Store.
type store struct{ stub shim.ChaincodeStubInterface }

func (s store) GetState(k string) ([]byte, error)          { return s.stub.GetState(k) }
func (s store) PutState(k string, v []byte) error          { return s.stub.PutState(k, v) }
func (s store) DelState(k string) error                    { return s.stub.DelState(k) }
func (s store) GetPrivateData(c, k string) ([]byte, error) { return s.stub.GetPrivateData(c, k) }
func (s store) PutPrivateData(c, k string, v []byte) error { return s.stub.PutPrivateData(c, k, v) }
func (s store) CreateCompositeKey(t string, a []string) (string, error) {
	return s.stub.CreateCompositeKey(t, a)
}

func (s store) ByPartialKey(t string, a []string, limit int) ([]model.KV, error) {
	it, err := s.stub.GetStateByPartialCompositeKey(t, a)
	if err != nil {
		return nil, err
	}
	defer it.Close()
	var out []model.KV
	for it.HasNext() {
		if limit > 0 && len(out) == limit {
			break
		}
		kv, err := it.Next()
		if err != nil {
			return nil, err
		}
		out = append(out, model.KV{Key: kv.Key, Value: kv.Value})
	}
	return out, nil
}
