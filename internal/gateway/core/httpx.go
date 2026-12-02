// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/nexus/xsd"
)

// MaxMessage is the largest ISO 20022 message accepted (bytes).
const MaxMessage = 1 << 20

// ErrorAPIResponse is the spec's error body (11.7): statusCode is always RJCT; no personal data.
type ErrorAPIResponse struct {
	StatusCode  string `json:"statusCode"`
	ReasonCode  string `json:"reasonCode"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// APIError writes an ErrorApiResponse.
func APIError(w http.ResponseWriter, status int, code, name, desc string) {
	JSON(w, status, ErrorAPIResponse{StatusCode: "RJCT", ReasonCode: code, Name: name, Description: desc})
}

// JSON writes v as JSON.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ReadXML reads an ISO 20022 request body (application/xml, at most MaxMessage bytes).
func ReadXML(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.HasPrefix(ct, "application/xml") && !strings.HasPrefix(ct, "text/xml") {
		APIError(w, http.StatusUnsupportedMediaType, "TE001", "INVALID_REQUEST", "Content-Type must be application/xml")
		return nil, false
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxMessage))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			APIError(w, http.StatusRequestEntityTooLarge, "TE001", "INVALID_REQUEST", "message too large")
		} else {
			APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", "cannot read body")
		}
		return nil, false
	}
	return b, true
}

// Accepted answers 202: "received for processing", never "payment succeeded" (spec 11.7).
func Accepted(w http.ResponseWriter, ref string) {
	JSON(w, http.StatusAccepted, map[string]string{"status": "ACCEPTED_FOR_PROCESSING", "reference": ref})
}

// LedgerError maps a chaincode error to an HTTP answer.
func LedgerError(w http.ResponseWriter, err error) {
	code := beCode.FindString(err.Error()) // operations codes BE901–BE913 carried in the chaincode error
	pick := func(def string) string {
		if code != "" {
			return code
		}
		return def
	}
	switch {
	case IsConflict(err):
		APIError(w, http.StatusConflict, pick("BE912"), "CONFLICT", trimErr(err))
	case code == "BE902":
		w.Header().Set("Retry-After", "60")
		APIError(w, http.StatusConflict, code, "REPORT_NOT_READY", trimErr(err))
	case IsInvalid(err):
		APIError(w, http.StatusBadRequest, pick("TE001"), "INVALID_REQUEST", trimErr(err))
	case IsForbidden(err):
		APIError(w, http.StatusForbidden, "AE003", "FORBIDDEN", trimErr(err))
	case IsNotFound(err):
		APIError(w, http.StatusNotFound, pick("TE001"), "NOT_FOUND", trimErr(err))
	default:
		APIError(w, http.StatusInternalServerError, "TE099", "INTERNAL_ERROR", "the ledger could not process the request")
	}
}

var beCode = regexp.MustCompile(`BE9[0-9]{2}`)

func trimErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, "desc = "); i >= 0 { // gRPC status text from the Fabric gateway
		s = s[i+7:]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// SubmitISO is the common path of the ISO 20022 receiving endpoints: read, schema-check
// (400), submit to the chaincode as the calling organisation with the XML in the transient
// field, and answer 202 once committed (503 if the ledger is unavailable: the sender retries,
// and Message IDs are deduplicated by the chaincode).
func SubmitISO(w http.ResponseWriter, r *http.Request, l Ledger, log *slog.Logger, m xsd.Message, fn, kind string) {
	b, ok := ReadXML(w, r)
	if !ok {
		return
	}
	root, err := xsd.Validate(m, b)
	if err != nil {
		APIError(w, http.StatusBadRequest, "TE001", "INVALID_REQUEST", err.Error())
		return
	}
	ref := msgID(root)
	if _, err := l.Submit(r.Context(), Caller(r).MSP, fn, nil, map[string][]byte{model.TransientKey(kind): b}); err != nil {
		if IsInvalid(err) || IsForbidden(err) {
			LedgerError(w, err)
			return
		}
		log.Error(fn+" failed", "msgId", SafeLogValue(ref), "err", SafeLogValue(err.Error()))
		APIError(w, http.StatusServiceUnavailable, "TE099", "SERVICE_UNAVAILABLE", "the ledger is unavailable; send again (Message IDs are deduplicated)")
		return
	}
	Accepted(w, ref)
}

// SafeLogValue strips line breaks and control characters from participant-supplied values.
func SafeLogValue(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, value)
}

// msgID finds the Message ID of any Nexus message: GrpHdr/MsgId (pacs) or Assgnmt/MsgId (acmt, camt).
func msgID(root *xsd.Node) string {
	if len(root.Children) == 0 {
		return ""
	}
	m := root.Children[0]
	if v := m.Value("GrpHdr/MsgId"); v != "" {
		return v
	}
	return m.Value("Assgnmt/MsgId")
}
