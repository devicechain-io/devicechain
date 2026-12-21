// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

// DeliveryOperation is separate from the activation journal. The live registry
// signs this exact payload as PurposeActivationBinding. A nil Return orders a
// hold after the global COMMIT, even if the local ACK is outstanding. A non-nil
// Return attests that UM verified BOTH owners' RELEASED answers for that SHADOW
// proof. Only then can a store compare Release with its own immutable bytes.
type DeliveryOperation struct {
	Continuity []byte `json:",omitempty"`
	Held       ActivationBinding
	Boot       OwnerBoot
	Deadline   time.Time
	Return     *ActivationProof
	Release    []byte
}

func (o DeliveryOperation) Binding() ActivationBinding {
	if o.Return != nil {
		return o.Return.ActivationBinding
	}
	return o.Held
}

func (o DeliveryOperation) Encode() ([]byte, error) {
	h := o.Held
	// Use the usual owner slot validation for binding fields. No new receipt
	// kind is inserted in either activation journal.
	slot := ActivationReceipt{ActivationProof: ActivationProof{ActivationBinding: h, ProofRound: 1, CensusHash: make([]byte, sha256.Size)}, Owner: o.Boot.Area, Kind: ReceiptAck, Subject: StoreSubject}
	if h.Target != control.ModeEnforce || !o.Boot.valid() || !slot.validSlot() || o.Deadline.IsZero() || o.Deadline.Location() != time.UTC || o.Deadline.Nanosecond()%1000 != 0 {
		return nil, ErrOwnerProof
	}
	if r := o.Return; r != nil {
		slot.ActivationProof = *r
		if !slot.validSlot() || r.Target != control.ModeShadow || r.Epoch <= h.Epoch || r.Revision <= h.Revision ||
			r.TenantId != h.TenantId || r.Incarnation != h.Incarnation || r.PlacementGroup != h.PlacementGroup ||
			r.PlacementEpoch < h.PlacementEpoch || *r.ErasureEpoch != *h.ErasureEpoch || r.RequestID == h.RequestID ||
			!(OwnerOperation{ActivationProof: *r, Release: o.Release}).releases() {
			return nil, ErrOwnerProof
		}
	} else if o.Release != nil {
		return nil, ErrOwnerProof
	}
	return ownerBytes(o)
}

func openDelivery(request []byte, boot OwnerBoot, keys KeyLookup, now time.Time) (DeliveryOperation, error) {
	var o DeliveryOperation
	data, err := VerifyActivationEvidence(PurposeActivationBinding, request, keys)
	if err != nil || decodeOwner(data, &o) != nil || o.Boot != boot || !now.Before(o.Deadline) || o.Deadline.After(now.Add(OperationLifetime)) {
		return DeliveryOperation{}, ErrOwnerProof
	}
	if _, err = o.Encode(); err != nil || !o.matchesContinuity(keys, now) {
		return DeliveryOperation{}, ErrOwnerProof
	}
	return o, nil
}

// A later pin is safe only when the same protected interval covers the
// original ENFORCE binding as well as the exact SHADOW proof.
func (o DeliveryOperation) matchesContinuity(keys KeyLookup, now time.Time) bool {
	s, err := openContinuity(o.Continuity, keys, now)
	b := o.Binding()
	if err != nil || s.Instance != o.Boot.Instance || s.Floors == nil || b.ErasureEpoch == nil ||
		!s.Floors.Matches(o.Boot.Area, *b.ErasureEpoch) || o.Held.Epoch < s.FirstEpoch || o.Held.PlacementEpoch < s.FromGeneration {
		return false
	}
	b.ErasureEpoch = nil
	return b == s.ActivationBinding && (o.Return == nil || o.Return.ProofRound == s.ProofRound && bytes.Equal(o.Return.CensusHash, s.CensusHash))
}

// CheckContinuity binds the delivery request to the enrolled owner. The
// transaction still rechecks the live route and expiry under its fence.
func (o DeliveryOperation) CheckContinuity(ctx context.Context) bool {
	keys, ok := ownerKeys(ctx, o.Boot, o.Continuity)
	return ok && o.matchesContinuity(keys, time.Now())
}

// AnswerDelivery signs only after the owner's independent transaction commits.
// Delivery requests and replies cannot decode as ordinary owner operations.
func (p *OwnerProcess) AnswerDelivery(request []byte, apply func(DeliveryOperation) (time.Time, error)) ([]byte, error) {
	boot, key, _, err := p.endorsed(time.Now())
	if err != nil {
		return nil, err
	}
	o, err := openDelivery(request, boot, func(string) (ed25519.PublicKey, error) { return key, nil }, time.Now())
	if err != nil {
		return nil, err
	}
	at, err := apply(o)
	if err != nil {
		return nil, err
	}
	live, issuer, endorsement, err := p.endorsed(time.Now())
	if err != nil || live != boot || !bytes.Equal(issuer, key) || at.Before(boot.StartedAt) || !at.Before(o.Deadline) {
		return nil, ErrOwnerProof
	}
	hash := sha256.Sum256(request)
	raw, err := ownerBytes(deliveryAnswer{Delivery: hash[:], Endorsement: endorsement, ObservedAt: at.UTC().Truncate(time.Microsecond)})
	if err != nil {
		return nil, err
	}
	return SignActivationEvidence(PurposeOwnerOperation, p.key, raw)
}

type deliveryAnswer struct {
	Delivery, Endorsement []byte
	ObservedAt            time.Time
}

// VerifyAnswer checks a hold or return acknowledgement against the exact live
// request. The caller supplies the independently resolved boot and registry.
func (o DeliveryOperation) VerifyAnswer(request, answer []byte, keys CollectorKeys, now time.Time) (time.Time, error) {
	var a deliveryAnswer
	sent, err := openDelivery(request, o.Boot, keys.Live, now)
	if err != nil || len(answer) <= activationEvidenceHeader || decodeOwner(answer[activationEvidenceHeader:], &a) != nil {
		return time.Time{}, ErrOwnerProof
	}
	want, err := o.Encode()
	got, _ := sent.Encode()
	if err != nil || !bytes.Equal(want, got) {
		return time.Time{}, ErrOwnerProof
	}
	if o.Return != nil {
		if _, err := VerifyActivationEvidence(PurposeReleaseAuthorization, o.Release, keys.Stored); err != nil {
			return time.Time{}, err
		}
	}
	cert, err := VerifyOwnerEndorsement(o.Boot, a.Endorsement, keys.Live, now)
	if err != nil {
		return time.Time{}, err
	}
	_, err = VerifyActivationEvidence(PurposeOwnerOperation, answer, func(string) (ed25519.PublicKey, error) { return cert.PublicKey, nil })
	hash := sha256.Sum256(request)
	at := a.ObservedAt
	if err != nil || !bytes.Equal(a.Delivery, hash[:]) || at.Location() != time.UTC || at.Nanosecond()%1000 != 0 || at.Before(o.Boot.StartedAt.Add(-OwnerClockSkew)) || !at.Before(o.Deadline) || at.After(now.Add(OwnerClockSkew)) {
		return time.Time{}, ErrOwnerProof
	}
	return at, nil
}
