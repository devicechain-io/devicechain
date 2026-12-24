// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"reflect"
	"time"
)

// OperationLifetime bounds how far ahead a request may set its deadline, whatever
// user-management wrote.
const OperationLifetime = 15 * time.Minute

// ShadowBoot identifies one possible publisher. The process key ID is
// also the receipt subject, even if Kubernetes reuses the pod UID.
type ShadowBoot struct {
	BootID  string `gorm:"primaryKey"`
	PodName string
	PodUID  string `gorm:"column:pod_uid"`
}

// OwnerOperation is user-management's request to one owner process for one receipt. Its
// stored form is PurposeActivationBinding evidence. It is neither a lease nor a permission to
// activate: the owner applies it only if its own rows, read under its lock, agree.
type OwnerOperation struct {
	ActivationProof
	Action         ReceiptKind
	Owner, Subject string
	// Boot selects the process, also for an observation of the store.
	Boot OwnerBoot
	// Deadline ends acceptance. It is also the expiry of a receipt given before COMMIT.
	Deadline time.Time
	// CreationChallenge distinguishes retries of the same restricted birth.
	CreationChallenge string `json:",omitempty"`
	// DeviceErasureEpoch is device-management's purge floor. command-delivery binds its
	// dispatch gate to it, so only its ACK and RELEASED carry one.
	DeviceErasureEpoch *int64
	// Release is user-management's stored RELEASE evidence, for RELEASED only. The owner keeps
	// these bytes. A rotated key may have signed them, which an owner cannot look up, so the
	// signature on this request vouches for them. user-management checks theirs in VerifyReceipt.
	Release []byte
	// Abort and its registry public key travel inside the fresh, live-key signature.
	// This lets the owner verify the decision even after a registry rotation.
	Abort    []byte            `json:",omitempty"`
	AbortKey ed25519.PublicKey `json:",omitempty"`
	// Separately signed by UM and rechecked under the owner fence.
	Continuity []byte `json:",omitempty"`
	// For CD GRANTS_CLEAR, UM signs the boot IDs whose HANDOFFS_CLEAR
	// answers it verified for this exact proof. CD rechecks the registry.
	ClearedBoots []string `json:",omitempty"`

	// opened is the SHA-256 of the request Answer opened. It is never sent or stored, and no
	// other package can set it. See Authenticated.
	opened [sha256.Size]byte
}

// Canonical is what an owner hashes to recognize the operation again. It holds neither the
// round nor the census, which change while the operation stays the same.
func (b ActivationBinding) Canonical() ([]byte, error) { return ownerBytes(b) }

// committed identifies requests that bind the command dispatch gate.
func (o OwnerOperation) committed() bool {
	return o.Action == ReceiptAck || o.Action == ReceiptReleased
}

func (o OwnerOperation) receipt(observed time.Time, evidence []byte) ActivationReceipt {
	r := ActivationReceipt{ActivationProof: o.ActivationProof, Owner: o.Owner, Kind: o.Action, Subject: o.Subject, ObservedAt: observed, Evidence: evidence}
	if !o.committed() && o.Action != ReceiptAborted {
		r.ValidUntil = &o.Deadline
	}
	return r
}

// Valid checks the request alone, its size on the wire included. It says nothing about who
// signed it.
func (o OwnerOperation) Valid() bool {
	_, err := o.Encode()
	return err == nil
}

func (o OwnerOperation) validShape() bool {
	device := o.Owner == CommandDelivery && o.committed()
	if (o.Action == ReceiptCreationClean) != (o.CreationChallenge != "") {
		return false
	}
	if o.Action == ReceiptAborted {
		if !o.aborts() {
			return false
		}
	} else if o.Abort != nil || o.AbortKey != nil {
		return false
	}
	if len(o.ClearedBoots) != 0 && (o.Owner != CommandDelivery || o.Action != ReceiptGrantsClear) {
		return false
	}
	return o.Boot.valid() && o.Owner == o.Boot.Area && (o.Action != ReceiptHandoffsClear || o.Subject == o.Boot.KeyID) &&
		!o.Deadline.IsZero() && o.Deadline.Location() == time.UTC && o.Deadline.Nanosecond()%1000 == 0 &&
		device == (o.DeviceErasureEpoch != nil) && (!device || *o.DeviceErasureEpoch >= 0) &&
		(o.Action == ReceiptReleased) == (len(o.Release) > 0) && (len(o.Release) == 0 || o.releases()) &&
		(ActivationReceipt{ActivationProof: o.ActivationProof, Owner: o.Owner, Kind: o.Action, Subject: o.Subject}).validSlot()
}

// releases checks that Release states user-management's decision on this very operation.
func (o OwnerOperation) releases() bool {
	var r ActivationReceipt
	if len(o.Release) <= activationEvidenceHeader ||
		o.Release[0] != activationEvidenceVersion || decodeOwner(o.Release[activationEvidenceHeader:], &r) != nil {
		return false
	}
	want := o.ActivationProof
	want.ErasureEpoch = nil // user-management has no purge floor of its own
	return r.Owner == UserManagement && r.Kind == ReceiptRelease && r.Subject == StoreSubject && r.Evidence == nil &&
		r.ValidUntil == nil && !r.ObservedAt.IsZero() && r.ObservedAt.Location() == time.UTC && r.ObservedAt.Nanosecond()%1000 == 0 &&
		reflect.DeepEqual(r.ActivationProof, want)
}

// Encode returns the bytes for the registry to sign as PurposeActivationBinding.
func (o OwnerOperation) Encode() ([]byte, error) {
	if !o.validShape() {
		return nil, ErrOwnerProof
	}
	o.opened = [sha256.Size]byte{} // the canonical form refuses what it cannot carry
	return ownerBytes(o)
}

func openOperation(authorization []byte, live OwnerBoot, keys KeyLookup, now time.Time) (OwnerOperation, error) {
	var o OwnerOperation
	data, err := VerifyActivationEvidence(PurposeActivationBinding, authorization, keys)
	if err != nil || decodeOwner(data, &o) != nil || !o.Valid() || o.Boot != live ||
		!now.Before(o.Deadline) || o.Deadline.After(now.Add(OperationLifetime)) {
		return OwnerOperation{}, ErrOwnerProof
	}
	if !o.matchesContinuity(keys, now) {
		return OwnerOperation{}, ErrOwnerProof
	}
	return o, nil
}

func (o OwnerOperation) matchesContinuity(keys KeyLookup, now time.Time) bool {
	s, err := openContinuity(o.Continuity, keys, now)
	p := o.ActivationProof
	p.ErasureEpoch = nil
	return err == nil && s.Instance == o.Boot.Instance && reflect.DeepEqual(s.ActivationProof, p) &&
		s.Floors != nil && o.ErasureEpoch != nil && s.Floors.Matches(o.Owner, *o.ErasureEpoch) &&
		(o.DeviceErasureEpoch == nil || *o.DeviceErasureEpoch == s.Floors.Device)
}

// CheckContinuity requires this process's endorsement and the exact statement
// carried by the request. A routing context for ordinary traffic or discovery
// cannot authorize an owner step. CheckPlacement repeats the signature, clock
// and route checks against the local database after lock acquisition.
func (o OwnerOperation) CheckContinuity(ctx context.Context) bool {
	keys, ok := ownerKeys(ctx, o.Boot, o.Continuity)
	return ok && o.matchesContinuity(keys, time.Now())
}

// Authenticated reports that OwnerProcess.Answer opened this operation from a signed request
// and that no field has changed since. The continuity statement covers only the proof and the
// floors, so an owner checks this too before it acts on the action, subject, deadline, cleared
// boots or decision bytes. An authenticated operation is also Valid.
func (o OwnerOperation) Authenticated() bool {
	data, err := o.Encode()
	return err == nil && o.opened == sha256.Sum256(data)
}

// OwnerReceipt says what the owner's database held at ObservedAt, its own clock. Operation is
// the SHA-256 of the exact request it answers. Its wire form is PurposeOwnerOperation evidence,
// signed by the key that Endorsement vouches for.
type OwnerReceipt struct {
	Operation, Endorsement []byte
	ObservedAt             time.Time
}

// Answer opens a request made to this process, applies it and signs what apply observed. It is
// the only source of an Authenticated operation. apply must have committed when it returns, and
// returns its database's time in that transaction.
func (p *OwnerProcess) Answer(authorization []byte, apply func(OwnerOperation) (time.Time, error)) ([]byte, error) {
	boot, issuer, _, err := p.endorsed(time.Now())
	if err != nil {
		return nil, err
	}
	// The process knows the registry key of its last renewal. After a rotation it refuses
	// until the next one.
	o, err := openOperation(authorization, boot, func(string) (ed25519.PublicKey, error) { return issuer, nil }, time.Now())
	if err != nil {
		return nil, err
	}
	data, err := o.Encode()
	if err != nil {
		return nil, err
	}
	o.opened = sha256.Sum256(data)
	observed, err := apply(o)
	return p.signOperationAnswer(authorization, o, observed, err)
}

func (p *OwnerProcess) signOperationAnswer(authorization []byte, o OwnerOperation, observed time.Time, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	boot, _, endorsement, err := p.endorsed(time.Now())
	if err != nil || boot != o.Boot || !observed.Before(o.Deadline) {
		return nil, ErrOwnerProof
	}
	sum := sha256.Sum256(authorization)
	observed = observed.UTC().Truncate(time.Microsecond)
	payload, err := ownerBytes(OwnerReceipt{Operation: sum[:], Endorsement: endorsement, ObservedAt: observed})
	if err != nil {
		return nil, err
	}
	evidence, err := SignActivationEvidence(PurposeOwnerOperation, p.key, payload)
	if err != nil || !o.receipt(observed, evidence).ValidShape() {
		return nil, ErrOwnerProof
	}
	return evidence, nil
}

// CollectorKeys are the two ways user-management reads its key registry. Live finds only the
// active key, for a request or an endorsement in use. Stored finds retired keys too, for
// evidence that was written down before a rotation.
type CollectorKeys struct{ Live, Stored KeyLookup }

// VerifyReceipt accepts only an answer to this request, from the process it names. The caller
// takes Boot from its own reading of the cluster. The result is not yet a journal row: the
// caller still compares the times with its database clock and signs its own evidence.
func (o OwnerOperation) VerifyReceipt(authorization, evidence []byte, keys CollectorKeys, now time.Time) (ActivationReceipt, error) {
	sent, err := openOperation(authorization, o.Boot, keys.Live, now)
	if err != nil || !reflect.DeepEqual(sent, o) {
		return ActivationReceipt{}, ErrOwnerProof
	}
	return o.verifyAnswer(authorization, evidence, keys, now)
}

// Both protocols require the exact authenticated request, including its
// original signature. The caller has already opened it in its own format.
func (o OwnerOperation) verifyAnswer(authorization, evidence []byte, keys CollectorKeys, now time.Time) (ActivationReceipt, error) {
	var r OwnerReceipt
	if len(evidence) <= activationEvidenceHeader || len(evidence) > MaxOwnerBytes ||
		decodeOwner(evidence[activationEvidenceHeader:], &r) != nil {
		return ActivationReceipt{}, ErrOwnerProof
	}
	if o.Action == ReceiptAborted {
		if _, err := VerifyActivationEvidence(PurposeAbortAuthorization, o.Abort, keys.Stored); err != nil {
			return ActivationReceipt{}, ErrOwnerProof
		}
	}
	if len(o.Release) > 0 {
		if _, err := VerifyActivationEvidence(PurposeReleaseAuthorization, o.Release, keys.Stored); err != nil {
			return ActivationReceipt{}, ErrOwnerProof
		}
	}
	// The registry vouches for the process key. Only then can that key vouch for the receipt.
	c, err := VerifyOwnerEndorsement(o.Boot, r.Endorsement, keys.Live, now)
	if err != nil {
		return ActivationReceipt{}, ErrOwnerProof
	}
	_, err = VerifyActivationEvidence(PurposeOwnerOperation, evidence, func(string) (ed25519.PublicKey, error) { return c.PublicKey, nil })
	sum := sha256.Sum256(authorization)
	out := o.receipt(r.ObservedAt, bytes.Clone(evidence))
	if err != nil || !bytes.Equal(r.Operation, sum[:]) || !out.ValidShape() || r.ObservedAt.Location() != time.UTC ||
		!r.ObservedAt.Before(o.Deadline) || r.ObservedAt.Before(o.Boot.StartedAt.Add(-OwnerClockSkew)) || r.ObservedAt.After(now.Add(OwnerClockSkew)) {
		return ActivationReceipt{}, ErrOwnerProof
	}
	return out, nil
}
