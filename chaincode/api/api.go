// SPDX-License-Identifier: Apache-2.0

// Package api maps chaincode function names and string arguments to the logic in package model.
// The Fabric contract (package contract) and the gateways' in-memory test ledger both call
// Invoke, so the gateways are tested against exactly the functions the peers run.
package api

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/nexus/iso"
)

// Functions lists every chaincode function and whether it changes the ledger.
var Functions = map[string]bool{
	"Configure": true, "PutCountry": true, "PutFXP": true, "PutFXPAccount": true, "PutPSP": true,
	"PublishRate": true, "WithdrawRate": true, "CreateQuotes": true,
	"SubmitPayment": true, "RecordStatus": true, "ExpireDue": true,
	"SubmitLookup": true, "RecordLookupReport": true, "GetLookup": false,
	"PutTier": true, "WithdrawTier": true, "GetTier": false, "ListTiers": false,
	"PutRelationship": true, "EndRelationship": true, "SetPSPImprovement": true, "GetRelationship": false, "ListRelationships": false,
	"ListRates": false, "WithdrawRateByID": true,
	"PutAddressTypes": true, "GetAddressTypes": false, "PutSAP": true, "ListInstitutions": false,
	"PutOwnFXAccount": true, "FeesAndAmounts": false,
	"RequestStatus": true, "RecordResolution": true, "GetReturnTrace": false, "ListTickets": false,
	"ListTransactions": false, "CloseDay": true, "GetManifest": false, "GetReportFile": false, "SubmitServiceRequest": true, "ReportParticipants": false,
	"GetCountry": false, "ListCountries": false, "GetQuote": false, "GetFeeFormula": false,
	"GetOutbound": false, "GetPayment": false,
	"GetPaymentForMode": false, "GetQuoteForMode": false, "GetLookupForMode": false,
	"ListTransactionsForMode": false, "GetManifestForMode": false, "ExpireDueForMode": true,
	"GetOutboundForMode": false, "GetReturnTraceForMode": false, "ListTicketsForMode": false, "GetReportFileForMode": false,
}

func selectMode(c *model.Ctx, mode string) error {
	switch mode {
	case "live":
		c.Demo = false
	case "demo":
		c.Demo = true
	default:
		return fmt.Errorf("%w: mode must be demo or live", model.ErrInvalid)
	}
	return nil
}

// Invoke runs one function. It returns the response payload and the event to emit (nil if none).
func Invoke(c *model.Ctx, fn string, args []string) ([]byte, *model.Event, error) {
	arg := func(i int) (string, error) {
		if i >= len(args) {
			return "", fmt.Errorf("%w: %s needs %d argument(s)", model.ErrInvalid, fn, i+1)
		}
		return args[i], nil
	}
	decode := func(v any) error {
		s, err := arg(0)
		if err != nil {
			return err
		}
		return model.Decode(s, v)
	}
	var out any
	var err error
	switch fn {
	case "Configure":
		out, err = model.Configure(c)
	case "PutCountry":
		var k model.Country
		if err = decode(&k); err == nil {
			err = model.PutCountry(c, k)
		}
	case "PutFXP":
		var f model.FXP
		if err = decode(&f); err == nil {
			err = model.PutFXP(c, f)
		}
	case "PutFXPAccount":
		var a model.FXPAccount
		if err = decode(&a); err == nil {
			err = model.PutFXPAccount(c, a)
		}
	case "PutPSP":
		var p model.PSP
		if err = decode(&p); err == nil {
			err = model.PutPSP(c, p)
		}
	case "PublishRate":
		var r model.RateInput
		if err = decode(&r); err == nil {
			out, err = model.PublishRate(c, r)
		}
	case "WithdrawRate":
		var k model.Corridor
		if err = decode(&k); err == nil {
			out, err = model.WithdrawRate(c, k)
		}
	case "CreateQuotes":
		var q model.QuoteRequest
		if err = decode(&q); err == nil {
			if q.Demo {
				c.Demo = true
			}
			out, err = model.CreateQuotes(c, q)
		}
	case "SubmitPayment":
		out, err = model.SubmitPayment(c)
	case "RecordStatus":
		out, err = model.RecordStatus(c)
	case "PutTier":
		var t model.TierInput
		if err = decode(&t); err == nil {
			out, err = model.PutTier(c, t)
		}
	case "WithdrawTier", "GetTier", "WithdrawRateByID", "GetAddressTypes":
		var s string
		if s, err = arg(0); err == nil {
			switch fn {
			case "WithdrawTier":
				out, err = model.WithdrawTier(c, s)
			case "GetTier":
				out, err = model.GetTier(c, s)
			case "WithdrawRateByID":
				out, err = model.WithdrawRateByID(c, s)
			default:
				out, err = model.AddressTypes(c, s)
			}
		}
	case "ListTiers", "ListRates":
		expired := len(args) > 0 && args[0] == "true"
		if fn == "ListTiers" {
			out, err = model.ListTiers(c, expired)
		} else {
			out, err = model.ListRates(c, expired)
		}
	case "PutRelationship", "EndRelationship", "SetPSPImprovement":
		var r model.RelationshipInput
		if err = decode(&r); err == nil {
			switch fn {
			case "PutRelationship":
				out, err = model.PutRelationship(c, r)
			case "EndRelationship":
				err = model.EndRelationship(c, r)
			default:
				out, err = model.SetPSPImprovement(c, r)
			}
		}
	case "GetRelationship":
		var p iso.Agent
		if err = decode(&p); err == nil {
			out, err = model.GetRelationship(c, p)
		}
	case "ListRelationships":
		fxp := ""
		if len(args) > 0 {
			fxp = args[0]
		}
		out, err = model.ListRelationships(c, fxp)
	case "PutAddressTypes":
		var a model.AddressTypesInput
		if err = decode(&a); err == nil {
			err = model.PutAddressTypes(c, a)
		}
	case "PutSAP":
		var s model.SAP
		if err = decode(&s); err == nil {
			err = model.PutSAP(c, s)
		}
	case "ListInstitutions":
		out, err = model.Institutions(c)
	case "PutOwnFXAccount":
		var a model.OwnFXAccount
		if err = decode(&a); err == nil {
			err = model.PutOwnFXAccount(c, a)
		}
	case "FeesAndAmounts":
		var f model.FeesAndAmountsRequest
		if err = decode(&f); err == nil {
			out, err = model.FeesAndAmounts(c, f)
		}
	case "ListTransactions":
		var from, to string
		if from, err = arg(0); err == nil {
			if to, err = arg(1); err == nil {
				out, err = model.ListTransactions(c, from, to)
			}
		}
	case "CloseDay":
		var in model.CloseDayInput
		if err = decode(&in); err == nil {
			out, err = model.CloseDay(c, in)
		}
	case "GetManifest":
		if len(args) != 3 {
			return nil, nil, fmt.Errorf("%w: GetManifest needs type, participant MSP and day", model.ErrInvalid)
		}
		out, err = model.GetManifest(c, args[0], args[1], args[2])
	case "GetReportFile":
		var s string
		if s, err = arg(0); err == nil {
			var b []byte
			if b, err = model.GetReportFile(c, s); err == nil {
				return b, nil, nil // raw XML
			}
		}
	case "GetReportFileForMode":
		var name, mode string
		if name, err = arg(0); err == nil {
			if mode, err = arg(1); err == nil {
				err = selectMode(c, mode)
				if err == nil {
					var b []byte
					if b, err = model.GetReportFile(c, name); err == nil {
						return b, nil, nil
					}
				}
			}
		}
	case "GetReportFileForParty":
		var name, participant, mode string
		if name, err = arg(0); err == nil {
			if participant, err = arg(1); err == nil {
				if mode, err = arg(2); err == nil {
					err = selectMode(c, mode)
					if err == nil {
						var b []byte
						if b, err = model.GetReportFileFor(c, participant, name); err == nil {
							return b, nil, nil
						}
					}
				}
			}
		}
	case "ReportParticipants":
		out, err = model.ReportParticipants(c)
	case "SubmitServiceRequest":
		var r model.ServiceRequest
		if err = decode(&r); err == nil {
			out, err = model.SubmitServiceRequest(c, r)
		}
	case "SubmitServiceRequestFor":
		var participant string
		if participant, err = arg(0); err == nil {
			var request string
			if request, err = arg(1); err != nil {
				break
			}
			var r model.ServiceRequest
			if err = model.Decode(request, &r); err == nil {
				out, err = model.SubmitServiceRequestFor(c, r, participant)
			}
		}
	case "RequestStatus":
		out, err = model.RequestStatus(c)
	case "RecordResolution":
		out, err = model.RecordResolution(c)
	case "GetReturnTrace":
		var s string
		if s, err = arg(0); err == nil {
			out, err = model.GetReturnTrace(c, s)
		}
	case "GetReturnTraceForMode":
		var id, mode string
		if id, err = arg(0); err == nil {
			if mode, err = arg(1); err == nil {
				err = selectMode(c, mode)
				if err == nil {
					out, err = model.GetReturnTrace(c, id)
				}
			}
		}
	case "ListTickets":
		out, err = model.ListTickets(c)
	case "ListTicketsForMode":
		var mode string
		if mode, err = arg(0); err == nil {
			err = selectMode(c, mode)
			if err == nil {
				out, err = model.ListTickets(c)
			}
		}
	case "SubmitLookup":
		out, err = model.SubmitLookup(c)
	case "RecordLookupReport":
		out, err = model.RecordLookupReport(c)
	case "GetLookup":
		var s string
		if s, err = arg(0); err == nil {
			out, err = model.GetLookup(c, s)
		}
	case "ExpireDue":
		limit := 50
		if len(args) > 0 {
			if limit, err = strconv.Atoi(args[0]); err != nil {
				return nil, nil, fmt.Errorf("%w: limit", model.ErrInvalid)
			}
		}
		out, err = model.ExpireDue(c, limit)
	case "ExpireDueForMode":
		limit := 50
		if len(args) > 0 {
			if limit, err = strconv.Atoi(args[0]); err != nil {
				return nil, nil, fmt.Errorf("%w: limit", model.ErrInvalid)
			}
		}
		mode := "live"
		if len(args) > 1 {
			mode = args[1]
		}
		err = selectMode(c, mode)
		if err == nil {
			out, err = model.ExpireDue(c, limit)
		}
	case "GetCountry":
		var s string
		if s, err = arg(0); err == nil {
			out, err = model.GetCountry(c, s)
		}
	case "ListCountries":
		out, err = model.ListCountries(c)
	case "GetQuote":
		var s string
		if s, err = arg(0); err == nil {
			out, err = model.GetQuote(c, s)
		}
	case "GetFeeFormula":
		var k, ccy string
		if k, err = arg(0); err == nil {
			if ccy, err = arg(1); err == nil {
				out, err = model.FeeFormula(c, k, ccy)
			}
		}
	case "GetOutbound":
		var s string
		if s, err = arg(0); err == nil {
			var b []byte
			if b, err = model.GetOutbound(c, s); err == nil {
				return b, nil, nil // raw XML
			}
		}
	case "GetOutboundForMode":
		var id, mode string
		if id, err = arg(0); err == nil {
			if mode, err = arg(1); err == nil {
				err = selectMode(c, mode)
				if err == nil {
					var b []byte
					if b, err = model.GetOutbound(c, id); err == nil {
						return b, nil, nil
					}
				}
			}
		}
	case "GetOutboundForParty":
		var id, participant, mode string
		if id, err = arg(0); err == nil {
			if participant, err = arg(1); err == nil {
				if mode, err = arg(2); err == nil {
					err = selectMode(c, mode)
					if err == nil {
						var b []byte
						if b, err = model.GetOutboundFor(c, participant, id); err == nil {
							return b, nil, nil
						}
					}
				}
			}
		}
	case "GetPayment":
		var s string
		if s, err = arg(0); err == nil {
			out, err = model.GetPayment(c, s)
		}
	case "GetPaymentForMode":
		var id, mode string
		if id, err = arg(0); err == nil {
			if mode, err = arg(1); err == nil {
				err = selectMode(c, mode)
				if err == nil {
					out, err = model.GetPayment(c, id)
				}
			}
		}
	case "GetPaymentForParty":
		var id, participant, mode string
		if id, err = arg(0); err == nil {
			if participant, err = arg(1); err == nil {
				if mode, err = arg(2); err == nil {
					err = selectMode(c, mode)
					if err == nil {
						out, err = model.GetPaymentForParty(c, id, participant)
					}
				}
			}
		}
	case "GetQuoteForMode":
		var id, mode string
		if id, err = arg(0); err == nil {
			if mode, err = arg(1); err == nil {
				err = selectMode(c, mode)
				if err == nil {
					out, err = model.GetQuote(c, id)
				}
			}
		}
	case "GetLookupForMode":
		var id, mode string
		if id, err = arg(0); err == nil {
			if mode, err = arg(1); err == nil {
				err = selectMode(c, mode)
				if err == nil {
					out, err = model.GetLookup(c, id)
				}
			}
		}
	case "ListTransactionsForMode":
		var from, to, mode string
		if from, err = arg(0); err == nil {
			if to, err = arg(1); err == nil {
				if mode, err = arg(2); err == nil {
					err = selectMode(c, mode)
					if err == nil {
						out, err = model.ListTransactions(c, from, to)
					}
				}
			}
		}
	case "ListTransactionsForParty":
		var from, to, mode, participant string
		if from, err = arg(0); err == nil {
			if to, err = arg(1); err == nil {
				if mode, err = arg(2); err == nil {
					if participant, err = arg(3); err == nil {
						err = selectMode(c, mode)
						if err == nil {
							out, err = model.ListTransactionsForParty(c, from, to, participant)
						}
					}
				}
			}
		}
	case "GetManifestForMode":
		var typ, participant, day, mode string
		if typ, err = arg(0); err == nil {
			if participant, err = arg(1); err == nil {
				if day, err = arg(2); err == nil {
					if mode, err = arg(3); err == nil {
						err = selectMode(c, mode)
						if err == nil {
							out, err = model.GetManifest(c, typ, participant, day)
						}
					}
				}
			}
		}
	case "GetManifestForParty":
		var typ, participant, day, mode string
		if typ, err = arg(0); err == nil {
			if participant, err = arg(1); err == nil {
				if day, err = arg(2); err == nil {
					if mode, err = arg(3); err == nil {
						err = selectMode(c, mode)
						if err == nil {
							out, err = model.GetManifestForParty(c, typ, participant, day)
						}
					}
				}
			}
		}
	default:
		return nil, nil, fmt.Errorf("%w: unknown function %s", model.ErrInvalid, fn)
	}
	if err != nil {
		return nil, nil, err
	}
	var ev *model.Event
	if r, ok := out.(model.Result); ok && r.Event != nil && (len(r.Event.Deliveries) > 0 || len(r.Event.Notifications) > 0 ||
		len(r.Event.Overdue) > 0 || len(r.Event.Tickets) > 0) {
		ev = r.Event
	}
	if out == nil {
		return []byte("{}"), nil, nil
	}
	b, err := json.Marshal(out)
	return b, ev, err
}
