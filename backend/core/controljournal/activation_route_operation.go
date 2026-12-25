// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"reflect"
	"time"
)

// RouteContinuity is a separate, post-discovery placement statement. Do
// not extend Continuity with optional fields. Its original bytes remain
// the only input to legacy placement, discovery and delivery readers.
type RouteContinuity struct {
	Placement Continuity
	Routes    RouteProof
}

// Encode returns the PurposeContinuity payload. The interval covers the
// original placement epoch. Only the mirror generation may have advanced.
func (s RouteContinuity) Encode(pin RoutePin) ([]byte, error) {
	c := s.Placement
	if _, err := c.Encode(); err != nil || c.Instance != pin.Instance || c.VPartition != pin.VPartition ||
		c.Floors == nil || *c.Floors != pin.Floors || s.Routes.Check(pin, c.ActivationProof) != nil {
		return nil, ErrOwnerProof
	}
	return routePayload(s)
}

// Leave room for the evidence header even on the innermost signing path.
func routePayload[T any](v T) ([]byte, error) {
	data, err := ownerBytes(v)
	if err != nil || len(data) > maxActivationEvidence-activationEvidenceHeader {
		return nil, ErrOwnerProof
	}
	return data, nil
}

// VerifyRouteContinuity verifies the statement against the original pin.
// Recheck after lock waits against database time and the local mirror.
// This verifies no database state and grants no authority by itself.
func VerifyRouteContinuity(raw []byte, live KeyLookup, pin RoutePin, now time.Time) (RouteContinuity, error) {
	var s RouteContinuity
	data, err := VerifyActivationEvidence(PurposeContinuity, raw, live)
	if err != nil || decodeOwner(data, &s) != nil || !now.Before(s.Placement.Deadline) ||
		s.Placement.IssuedAt.After(now.Add(OwnerClockSkew)) {
		return RouteContinuity{}, ErrOwnerProof
	}
	if _, err := s.Encode(pin); err != nil {
		return RouteContinuity{}, err
	}
	return s, nil
}

// RouteOperation is a v2 DM/CD request. The nested operation is never
// separately signed or marked Authenticated for the legacy apply path.
// Issue a fresh request on retry, even for a frozen RELEASE.
type RouteOperation struct {
	Version             int // 2, or recoveryVersion
	Operation           OwnerOperation
	ManifestHash, Nonce []byte
}

// recoveryVersion lets a committed ENFORCE finish after a part of its manifest
// was lost. It carries the same frozen round and manifest, for ACK and RELEASED
// alone. User-management signs one only after both owners acknowledged their
// delivery holds, and the owner takes it only while its own hold on that very
// activation is open. See CheckRound.
const recoveryVersion = 3

// NewRecoveryOperation is NewRouteOperation for a held, committed ENFORCE.
func NewRecoveryOperation(o OwnerOperation, routes RouteProof) (RouteOperation, error) {
	q, err := NewRouteOperation(o, routes)
	q.Version = recoveryVersion
	return q, err
}

func NewRouteOperation(o OwnerOperation, routes RouteProof) (RouteOperation, error) {
	hash, err := routes.CensusHash()
	if err != nil || !bytes.Equal(o.CensusHash, hash) {
		return RouteOperation{}, ErrOwnerProof
	}
	nonce := make([]byte, sha256.Size)
	rand.Read(nonce)
	return RouteOperation{2, o, bytes.Clone(routes.ManifestHash), nonce}, nil
}

// Encode returns the PurposeActivationBinding payload. Require an already
// signed, current continuity statement for the very same round and boot's
// instance. A request cannot substitute a different primary floor.
func (q RouteOperation) Encode(pin RoutePin, live KeyLookup, now time.Time) ([]byte, error) {
	if _, err := q.check(pin, live, now); err != nil {
		return nil, err
	}
	return routePayload(q)
}

func (q RouteOperation) check(pin RoutePin, live KeyLookup, now time.Time) (RouteContinuity, error) {
	o := q.Operation
	if q.Version != 2 && (q.Version != recoveryVersion || !o.committed()) || !routeDigest(q.Nonce) || !routeDigest(q.ManifestHash) || !o.validShape() ||
		!now.Before(o.Deadline) || o.Deadline.After(now.Add(OperationLifetime)) {
		return RouteContinuity{}, ErrOwnerProof
	}
	s, err := VerifyRouteContinuity(o.Continuity, live, pin, now)
	p := o.ActivationProof
	p.ErasureEpoch = nil
	// The placement statement is the shorter lived one, and only the
	// operation deadline is persisted. It may never outlive the placement.
	if err != nil || o.Deadline.After(s.Placement.Deadline) || !reflect.DeepEqual(s.Placement.ActivationProof, p) || !bytes.Equal(q.ManifestHash, s.Routes.ManifestHash) ||
		o.Boot.Instance != pin.Instance || !pin.Floors.Matches(o.Owner, *o.ErasureEpoch) ||
		o.DeviceErasureEpoch != nil && *o.DeviceErasureEpoch != pin.Floors.Device {
		return RouteContinuity{}, ErrOwnerProof
	}
	if o.Action == ReceiptAborted {
		// validShape authenticated the decision and checked the local
		// floor. The original pair must agree, including the other store.
		a, err := DecodeAbort(o.Abort[activationEvidenceHeader:])
		if err != nil || a.DeviceFloor != pin.Floors.Device || a.CommandFloor != pin.Floors.Command {
			return RouteContinuity{}, ErrOwnerProof
		}
	}
	return s, nil
}

// VerifyRouteOperation requires independently selected boot and expected
// manifest digest. Owners must compare the actual closures under lock,
// enforce idempotency and refuse delayed operations after a tombstone.
func VerifyRouteOperation(raw []byte, boot OwnerBoot, live KeyLookup, pin RoutePin, expectedHash []byte, now time.Time) (RouteOperation, RouteContinuity, error) {
	var q RouteOperation
	data, err := VerifyActivationEvidence(PurposeActivationBinding, raw, live)
	if err != nil || decodeOwner(data, &q) != nil || q.Operation.Boot != boot || !bytes.Equal(q.ManifestHash, expectedHash) {
		return RouteOperation{}, RouteContinuity{}, ErrOwnerProof
	}
	s, err := q.check(pin, live, now)
	if err != nil {
		return RouteOperation{}, RouteContinuity{}, err
	}
	return q, s, nil
}

// AnswerRouteOperation takes the pin and manifest hash from owner-local state.
// apply must compare the complete round and route closures under the owner
// locks and return its database time after commit. The legacy apply path
// cannot use this operation, which is never marked Authenticated.
func (p *OwnerProcess) AnswerRouteOperation(raw []byte, pin RoutePin, hash []byte, apply func(RouteOperation, RouteContinuity) (time.Time, error)) ([]byte, error) {
	boot, issuer, _, err := p.endorsed(time.Now())
	if err != nil {
		return nil, err
	}
	q, s, err := VerifyRouteOperation(raw, boot, func(string) (ed25519.PublicKey, error) { return issuer, nil }, pin, hash, time.Now())
	if err != nil {
		return nil, err
	}
	observed, err := apply(q, s)
	return p.signOperationAnswer(raw, q.Operation, observed, err)
}

// VerifyReceipt binds a boot-signed answer to the collector's outstanding
// request, including the nonce, signed continuity and exact deadline.
// The caller consumes the challenge once and persists the observation.
func (q RouteOperation) VerifyReceipt(raw, evidence []byte, keys CollectorKeys, pin RoutePin, now time.Time) (ActivationReceipt, error) {
	sent, s, err := VerifyRouteOperation(raw, q.Operation.Boot, keys.Live, pin, q.ManifestHash, now)
	if err != nil || !reflect.DeepEqual(sent, q) {
		return ActivationReceipt{}, ErrOwnerProof
	}
	r, err := q.Operation.verifyAnswer(raw, evidence, keys, now)
	if err != nil || r.ObservedAt.Before(s.Placement.IssuedAt.Add(-OwnerClockSkew)) ||
		!r.ObservedAt.Before(s.Placement.Deadline) {
		return ActivationReceipt{}, ErrOwnerProof
	}
	return r, nil
}
