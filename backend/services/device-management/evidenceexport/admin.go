// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-device-management/evidencekeys"
	"github.com/devicechain-io/dc-microservice/auth"
)

// Keys is the instance keyring as the operator plane uses it.
type Keys interface {
	Initialize(ctx context.Context) (string, error)
	TrustBundle(ctx context.Context) ([]byte, error)
}

// Operator is the admin-plane half: initializing the instance's evidence issuer and
// publishing its public trust. It is served only on /admin/graphql, which admits identity
// tokens alone, and each call checks a system-tier authority as well: a tenant access token
// can satisfy neither, even holding "*".
type Operator struct {
	keys Keys
}

// NewOperator builds the operator half. A nil keyring refuses every call.
func NewOperator(keys Keys) *Operator { return &Operator{keys: keys} }

var (
	errKeysUnavailable = errors.New("bulk-change evidence keys are unavailable on this replica: its secret store could not be opened; see its startup log")
	errNotInitialized  = errors.New("the bulk-change evidence issuer is not initialized: run initializeBulkChangeEvidenceIssuer first")
	errInvalidRegistry = errors.New("the stored bulk-change evidence key registry is invalid; it must be reconciled before trust is published or evidence signed")
)

func operatorError(err error) error {
	switch {
	case errors.Is(err, evidencekeys.ErrNotInitialized):
		return errNotInitialized
	case errors.Is(err, evidencekeys.ErrInvalidRegistry):
		return errInvalidRegistry
	}
	return err
}

// Trust returns the issuer ID and the canonical trust document. It reads the existing
// registry and creates nothing.
func (o *Operator) Trust(ctx context.Context) (string, []byte, error) {
	if err := auth.Authorize(ctx, auth.SettingsRead); err != nil {
		return "", nil, err
	}
	if o == nil || o.keys == nil {
		return "", nil, errKeysUnavailable
	}
	raw, err := o.keys.TrustBundle(ctx)
	if err != nil {
		return "", nil, operatorError(err)
	}
	var doc struct {
		IssuerID string `json:"issuerId"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.IssuerID == "" {
		return "", nil, errInvalidRegistry
	}
	return doc.IssuerID, raw, nil
}

// Initialize creates the issuer, or returns the existing one.
func (o *Operator) Initialize(ctx context.Context) (string, error) {
	if err := auth.Authorize(ctx, auth.SettingsWrite); err != nil {
		return "", err
	}
	if o == nil || o.keys == nil {
		return "", errKeysUnavailable
	}
	issuer, err := o.keys.Initialize(ctx)
	if err != nil {
		return "", operatorError(err)
	}
	return issuer, nil
}
