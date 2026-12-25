// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package controljournal defines the claims journal and the evidence shared by its writers.
//
// Pattern: sign or verify exact activation evidence for a single purpose
// Use: SignActivationEvidence, VerifyActivationEvidence, ActivationKeyID
// Replaces: re-marshaling a stored activation statement or trying JWT verification keys in sequence
// Example: backend/services/user-management/identity/control_activation.go ActivationSigner.Sign and ActivationSigner.Verify
// Not for: JWTs, tenant-facing signing, deciding whether an authenticated statement authorizes a phase, or authenticating the public-key source
// Tags: control activation, journal, signature, purpose, exact bytes
package controljournal

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// ActivationPurpose is part of the signing domain. A verifier supplies the purpose
// expected by its operation, independently of the bytes it receives.
type ActivationPurpose string

const (
	PurposeReleasedContinuity   ActivationPurpose = "released-continuity"
	PurposeRegistered           ActivationPurpose = "registered"
	PurposeIdentify             ActivationPurpose = "identify"
	PurposeIdentified           ActivationPurpose = "identified"
	PurposeRenew                ActivationPurpose = "renew"
	PurposeRenewed              ActivationPurpose = "renewed"
	PurposeMQTT5Challenge       ActivationPurpose = "mqtt5-drain-challenge-v1"
	PurposeMQTT5Report          ActivationPurpose = "mqtt5-drain-report-v1"
	PurposePublisherStart       ActivationPurpose = "publisher-start"
	PurposePublisherDecision    ActivationPurpose = "publisher-decision-v1"
	PurposeContinuity           ActivationPurpose = "placement-continuity"
	PurposeFloorChallenge       ActivationPurpose = "floor-challenge"
	PurposeFloorResponse        ActivationPurpose = "floor-response"
	PurposeKeyEndorsement       ActivationPurpose = "key-endorsement"
	PurposeActivationBinding    ActivationPurpose = "activation-binding"
	PurposeOwnerOperation       ActivationPurpose = "owner-operation"
	PurposeStoredReceipt        ActivationPurpose = "stored-receipt"
	PurposeAbortAuthorization   ActivationPurpose = "abort-authorization"
	PurposeReleaseAuthorization ActivationPurpose = "release-authorization"
	PurposeUnitClose            ActivationPurpose = "unit-close-v1"
	PurposeUnitRelease          ActivationPurpose = "unit-release-v1"
	PurposeUnitSettle           ActivationPurpose = "unit-settle-v1"
	PurposeGateView             ActivationPurpose = "gate-view-v1"
	PurposeRouteControl         ActivationPurpose = "route-control-v1"
)

const (
	activationEvidenceVersion = 1
	activationEvidenceHeader  = 1 + sha256.Size + ed25519.SignatureSize
	maxActivationEvidence     = 65536 // the journal's bytea limit
)

var ErrActivationEvidence = errors.New("invalid signed activation evidence")

func (p ActivationPurpose) valid() bool {
	switch p {
	case PurposeReleasedContinuity, PurposeRegistered, PurposeIdentify, PurposeIdentified, PurposeRenew, PurposeRenewed, PurposePublisherStart, PurposePublisherDecision, PurposeContinuity, PurposeFloorChallenge, PurposeFloorResponse, PurposeKeyEndorsement, PurposeActivationBinding, PurposeOwnerOperation,
		PurposeStoredReceipt, PurposeAbortAuthorization, PurposeReleaseAuthorization,
		PurposeMQTT5Challenge, PurposeMQTT5Report, PurposeUnitClose, PurposeUnitRelease, PurposeUnitSettle, PurposeGateView, PurposeRouteControl:
		return true
	}
	return false
}

// ActivationKeyID is the hex SHA-256 digest of the raw Ed25519 public key.
func ActivationKeyID(key ed25519.PublicKey) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:])
}

// SignActivationEvidence encodes version, raw key ID, signature and original
// payload. The signature covers the purpose, version, key ID and exact payload.
func SignActivationEvidence(purpose ActivationPurpose, key ed25519.PrivateKey, payload []byte) ([]byte, error) {
	if !purpose.valid() || len(key) != ed25519.PrivateKeySize || len(payload) == 0 ||
		len(payload) > maxActivationEvidence-activationEvidenceHeader {
		return nil, ErrActivationEvidence
	}
	evidence := make([]byte, activationEvidenceHeader+len(payload))
	evidence[0] = activationEvidenceVersion
	id := sha256.Sum256(key.Public().(ed25519.PublicKey))
	copy(evidence[1:], id[:])
	copy(evidence[activationEvidenceHeader:], payload)
	copy(evidence[1+sha256.Size:], ed25519.Sign(key, activationMessage(purpose, evidence)))
	return evidence, nil
}

// VerifyActivationEvidence resolves the named key from a trusted registry and
// returns the authenticated payload as a view into evidence. Callers can decode
// it after verification and compare its claims to their expected local state.
func VerifyActivationEvidence(purpose ActivationPurpose, evidence []byte, lookup func(string) (ed25519.PublicKey, error)) ([]byte, error) {
	if !purpose.valid() || len(evidence) <= activationEvidenceHeader || len(evidence) > maxActivationEvidence ||
		evidence[0] != activationEvidenceVersion || lookup == nil {
		return nil, ErrActivationEvidence
	}
	id := hex.EncodeToString(evidence[1 : 1+sha256.Size])
	key, err := lookup(id)
	if err != nil {
		return nil, fmt.Errorf("activation verification key %s: %w", id, err)
	}
	if len(key) != ed25519.PublicKeySize || ActivationKeyID(key) != id ||
		!ed25519.Verify(key, activationMessage(purpose, evidence), evidence[1+sha256.Size:activationEvidenceHeader]) {
		return nil, ErrActivationEvidence
	}
	return evidence[activationEvidenceHeader:], nil
}

func activationMessage(purpose ActivationPurpose, evidence []byte) []byte {
	message := []byte("devicechain/control-activation\x00" + string(purpose) + "\x00")
	message = append(message, evidence[:1+sha256.Size]...)
	return append(message, evidence[activationEvidenceHeader:]...)
}
