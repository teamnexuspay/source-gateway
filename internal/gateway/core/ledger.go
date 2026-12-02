// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"strings"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
)

// Ledger is the gateway's view of the nexuspay chaincode. msp selects whose identity signs.
type Ledger interface {
	Submit(ctx context.Context, msp, fn string, args []string, transient map[string][]byte) ([]byte, error)
	Evaluate(ctx context.Context, msp, fn string, args ...string) ([]byte, error)
	// Events calls handle for each nexuspay chaincode event in commit order, resuming after the
	// last event the named checkpoint confirmed. It returns when ctx ends.
	Events(ctx context.Context, checkpoint string, handle func(model.Event) error) error
}

// IsInvalid reports a chaincode rejection of the input (malformed or rule-breaking) rather than
// an infrastructure failure. Errors from the Fabric gateway arrive as text, so both are checked.
func IsInvalid(err error) bool {
	return errors.Is(err, model.ErrInvalid) || (err != nil && strings.Contains(err.Error(), model.ErrInvalid.Error()+":"))
}

// IsForbidden reports an access-rule refusal by the chaincode.
func IsForbidden(err error) bool {
	return errors.Is(err, model.ErrForbidden) || (err != nil && strings.Contains(err.Error(), model.ErrForbidden.Error()+":"))
}

// IsConflict reports a conflicting repeat (e.g. an idempotency key reused with other content).
func IsConflict(err error) bool {
	return errors.Is(err, model.ErrConflict) || (err != nil && strings.Contains(err.Error(), model.ErrConflict.Error()+":"))
}

// IsNotFound reports a missing record.
func IsNotFound(err error) bool {
	return errors.Is(err, model.ErrNotFound) || (err != nil && strings.Contains(err.Error(), model.ErrNotFound.Error()+":"))
}
