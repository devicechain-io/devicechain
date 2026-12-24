// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// ErasureFloors are independent primary observations. The UM binding itself
// always has nil ErasureEpoch, even when the pair is known.
type ErasureFloors struct{ Device, Command int64 }

func (f ErasureFloors) Matches(area string, epoch int64) bool {
	return area == DeviceManagement && epoch == f.Device || area == CommandDelivery && epoch == f.Command
}

const ContinuityLifetime = 30 * time.Second

type Continuity struct {
	ActivationProof
	Instance                   string
	FirstEpoch, FromGeneration int64
	VPartition                 int
	Generation                 uint64
	IssuedAt, Deadline         time.Time
	Floors                     *ErasureFloors
}

func (s Continuity) Encode() ([]byte, error) {
	slot := ActivationReceipt{ActivationProof: s.ActivationProof, Owner: UserManagement, Kind: ReceiptCensus, Subject: StoreSubject}
	if !slot.validSlot() || s.Instance == "" || s.FirstEpoch <= 0 || s.FirstEpoch > s.Epoch ||
		s.FromGeneration < 0 || s.FromGeneration > s.PlacementEpoch || s.Generation < uint64(s.PlacementEpoch) ||
		s.VPartition < 0 || s.VPartition >= partition.MaxP || s.IssuedAt.IsZero() || s.IssuedAt.Location() != time.UTC ||
		s.Deadline.Location() != time.UTC || !s.Deadline.After(s.IssuedAt) || s.Deadline.After(s.IssuedAt.Add(ContinuityLifetime)) ||
		s.Floors != nil && (s.Floors.Device < 0 || s.Floors.Command < 0) {
		return nil, ErrOwnerProof
	}
	return ownerBytes(s)
}

func openContinuity(raw []byte, live KeyLookup, now time.Time) (Continuity, error) {
	return verifyContinuity(PurposeContinuity, raw, live, now)
}

func verifyContinuity(purpose ActivationPurpose, raw []byte, live KeyLookup, now time.Time) (Continuity, error) {
	var s Continuity
	data, err := VerifyActivationEvidence(purpose, raw, live)
	if err != nil || decodeOwner(data, &s) != nil || !now.Before(s.Deadline) || s.IssuedAt.After(now.Add(OwnerClockSkew)) {
		return Continuity{}, ErrOwnerProof
	}
	_, err = s.Encode()
	return s, err
}

// PlacementMirror reads the independent in-memory placement mirror, never
// the signed message or a remote service inside the owner transaction.
type PlacementMirror func() partition.Table

type placementKey struct{}
type placementCheck struct {
	boot      OwnerBoot
	discovery bool
	released  bool
	instance  string
	mirror    PlacementMirror
	live      KeyLookup
	evidence  []byte
	pin       *RoutePin // set for a route-bound statement
}

// WithContinuity carries the result of a preflight outside the transaction.
// The receiving service supplies the instance, local mirror and trusted key.
func WithContinuity(ctx context.Context, instance string, mirror PlacementMirror, live KeyLookup, evidence []byte) context.Context {
	return context.WithValue(ctx, placementKey{}, placementCheck{instance: instance, mirror: mirror, live: live, evidence: bytes.Clone(evidence)})
}

func (p *OwnerProcess) WithPlacement(ctx context.Context, boot OwnerBoot, mirror PlacementMirror, evidence []byte) context.Context {
	live := func(string) (ed25519.PublicKey, error) {
		current, key, _, err := p.endorsed(time.Now())
		if err != nil || current != boot {
			return nil, ErrOwnerProof
		}
		return key, nil
	}
	return context.WithValue(ctx, placementKey{}, placementCheck{
		boot: boot, instance: boot.Instance, mirror: mirror, live: live, evidence: bytes.Clone(evidence),
	})
}

// Only an enrolled process can supply the boot-specific verification key.
// A generic routing context or a discovery challenge cannot authorize writes.
func ownerKeys(ctx context.Context, boot OwnerBoot, evidence []byte) (KeyLookup, bool) {
	check, ok := ctx.Value(placementKey{}).(placementCheck)
	return check.live, ok && !check.discovery && check.boot == boot && check.mirror != nil &&
		len(evidence) > 0 && bytes.Equal(check.evidence, evidence)
}

// EvidenceRoute keeps the live observation coordinate separate from the
// storage key. The latter never follows a global generation advance.
type EvidenceRoute struct {
	Live, Pin uint64
	Floors    *ErasureFloors
}

func (check placementCheck) resolve(physical rdb.EvidencePlacement, now time.Time) (Continuity, error) {
	purpose := PurposeContinuity
	if check.released {
		purpose = PurposeReleasedContinuity
	}
	var s Continuity
	var err error
	if check.pin != nil {
		var routed RouteContinuity
		routed, err = VerifyRouteContinuity(check.evidence, check.live, *check.pin, now)
		s = routed.Placement
	} else {
		s, err = verifyContinuity(purpose, check.evidence, check.live, now)
	}
	if err != nil || check.mirror == nil || s.Instance != check.instance || !physical.Known || physical.Group != 0 || s.PlacementGroup != 0 ||
		physical.Generation != 0 && physical.Generation != s.Generation {
		return Continuity{}, ErrOwnerProof
	}
	table := check.mirror()
	if table.Validate() != nil || table.Generation != s.Generation || table.VPartition(s.Instance, s.TenantId) != s.VPartition ||
		table.ShardGroup(s.VPartition) != physical.Group {
		return Continuity{}, ErrOwnerProof
	}
	return s, nil
}

// FloorRoute is for observations only. It cannot authorize a transition
// or a send: those require CheckPlacement against the durable identity.
func FloorRoute(ctx context.Context, area, tenant string, epoch int64, physical rdb.EvidencePlacement, now time.Time) (EvidenceRoute, error) {
	check, ok := ctx.Value(placementKey{}).(placementCheck)
	if !ok {
		return EvidenceRoute{Live: physical.Generation, Pin: physical.Generation}, nil
	}
	s, err := check.resolve(physical, now)
	if err != nil || s.TenantId != tenant || s.Floors == nil || !s.Floors.Matches(area, epoch) {
		return EvidenceRoute{}, ErrOwnerProof
	}
	return EvidenceRoute{Live: s.Generation, Pin: uint64(s.PlacementEpoch), Floors: s.Floors}, nil
}

// CheckPlacement runs after lock waits. Without a statement only the
// original exact physical route is admissible. A previous release can
// be restored only inside the very same interval.
func CheckPlacement(ctx context.Context, area string, b ActivationBinding, physical rdb.EvidencePlacement, now time.Time, previous bool) (uint64, error) {
	check, ok := ctx.Value(placementKey{}).(placementCheck)
	if !physical.Known || physical.Group != 0 || b.PlacementGroup != 0 || b.PlacementEpoch < 0 {
		return 0, ErrOwnerProof
	}
	if !ok {
		if physical.Generation != uint64(b.PlacementEpoch) {
			return 0, ErrOwnerProof
		}
		return physical.Generation, nil
	}
	s, err := check.resolve(physical, now)
	if err != nil || (s.Floors == nil) != check.discovery || s.Floors != nil && (b.ErasureEpoch == nil || !s.Floors.Matches(area, *b.ErasureEpoch)) {
		return 0, ErrOwnerProof
	}
	b.ErasureEpoch = nil
	if previous {
		if b.TenantId != s.TenantId || b.Incarnation != s.Incarnation || b.Epoch < s.FirstEpoch || b.Epoch >= s.Epoch ||
			b.PlacementEpoch < s.FromGeneration || b.PlacementEpoch > s.PlacementEpoch {
			return 0, ErrOwnerProof
		}
	} else if b != s.ActivationBinding {
		return 0, ErrOwnerProof
	}
	return s.Generation, nil
}

// FloorChallenge is a separate read-only domain. The signed continuity
// supplies the complete UM proof, issue time, instance and deadline.
// Abort identifies an exact tombstone when recovering a lost answer.
type FloorChallenge struct {
	Boot              OwnerBoot
	Nonce             []byte
	Continuity, Abort []byte
}

func NewFloorChallenge(boot OwnerBoot, statement, abort []byte) ([]byte, error) {
	nonce := make([]byte, 32)
	rand.Read(nonce)
	return ownerBytes(FloorChallenge{boot, nonce, statement, abort})
}

func openChallenge(raw []byte, boot OwnerBoot, live KeyLookup, now time.Time) (FloorChallenge, Continuity, error) {
	var q FloorChallenge
	data, err := VerifyActivationEvidence(PurposeFloorChallenge, raw, live)
	if err != nil || decodeOwner(data, &q) != nil || !boot.valid() || q.Boot != boot || len(q.Nonce) != 32 || bytes.Equal(q.Nonce, make([]byte, 32)) {
		return q, Continuity{}, ErrOwnerProof
	}
	s, err := openContinuity(q.Continuity, live, now)
	if err != nil || s.Instance != boot.Instance || s.Floors != nil {
		return q, s, ErrOwnerProof
	}
	return q, s, nil
}

type FloorResponse struct {
	Challenge                          [32]byte
	ObservedAt                         time.Time
	Floor                              int64
	NoPurge, CatalogVerified, Undoable bool
}

func (r FloorResponse) valid(q FloorChallenge, s Continuity, now time.Time) bool {
	return r.CatalogVerified && r.Undoable && r.Floor >= 0 && r.NoPurge == (r.Floor == 0) &&
		r.ObservedAt.Location() == time.UTC && r.ObservedAt.Nanosecond()%1000 == 0 &&
		!r.ObservedAt.Before(q.Boot.StartedAt.Add(-OwnerClockSkew)) && !r.ObservedAt.Before(s.IssuedAt.Add(-OwnerClockSkew)) &&
		!r.ObservedAt.After(now.Add(OwnerClockSkew)) && r.ObservedAt.Before(s.Deadline) && now.Before(s.Deadline)
}

// AnswerFloor signs only a successful primary read after its transaction
// commits. The caller checks the final catalog and validates the undo image.
func (p *OwnerProcess) AnswerFloor(ctx context.Context, area string, raw []byte, mirror PlacementMirror, read func(context.Context, Continuity, []byte) (rdb.TenantIncarnation, time.Time, error)) ([]byte, error) {
	boot, key, _, err := p.endorsed(time.Now())
	if err != nil {
		return nil, err
	}
	if boot.Area != area {
		return nil, ErrOwnerProof
	}
	q, s, err := openChallenge(raw, boot, func(string) (ed25519.PublicKey, error) { return key, nil }, time.Now())
	if err != nil {
		return nil, err
	}
	ctx, err = p.OwnerContext(ctx, boot, mirror, q.Continuity, s.TenantId)
	if err != nil {
		return nil, err
	}
	check := ctx.Value(placementKey{}).(placementCheck)
	check.discovery = true
	inc, at, err := read(context.WithValue(ctx, placementKey{}, check), s, q.Abort)
	if err != nil {
		return nil, err
	}
	current, issuer, _, err := p.endorsed(time.Now())
	if err != nil || current != boot || !bytes.Equal(issuer, key) || !inc.Known {
		return nil, ErrOwnerProof
	}
	r := FloorResponse{Challenge: sha256.Sum256(raw), ObservedAt: at, NoPurge: inc.Epoch.IsZero(), CatalogVerified: true, Undoable: true}
	if !r.NoPurge {
		r.Floor = inc.Epoch.UnixMicro()
	}
	if !r.valid(q, s, time.Now()) {
		return nil, ErrOwnerProof
	}
	payload, err := ownerBytes(r)
	if err != nil {
		return nil, err
	}
	return SignActivationEvidence(PurposeFloorResponse, p.key, payload)
}

// VerifyFloor authenticates against the independently selected live boot,
// never a key or an endorsement supplied by the response.
func VerifyFloor(boot OwnerBoot, endorsement, challenge, response []byte, proof ActivationProof, live KeyLookup, now time.Time) (int64, error) {
	q, s, err := openChallenge(challenge, boot, live, now)
	if err != nil || !reflect.DeepEqual(proof, s.ActivationProof) {
		return 0, ErrOwnerProof
	}
	cert, err := VerifyOwnerEndorsement(boot, endorsement, live, now)
	if err != nil {
		return 0, err
	}
	data, err := VerifyActivationEvidence(PurposeFloorResponse, response, func(string) (ed25519.PublicKey, error) { return cert.PublicKey, nil })
	var r FloorResponse
	if err != nil || decodeOwner(data, &r) != nil || r.Challenge != sha256.Sum256(challenge) || !r.valid(q, s, now) {
		return 0, ErrOwnerProof
	}
	return r.Floor, nil
}
