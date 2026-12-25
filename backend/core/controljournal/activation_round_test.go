// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"slices"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The round is read again under the owner lock: another step may have replaced
// it after AnswerRoute chose the manifest.
func TestCheckRoundJudgesTheLockedRow(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ActivationRound{}))
	m := manifestFixture()
	var own []RouteComponentEvidence
	for _, c := range m.Components {
		if c.Owner == DeviceManagement {
			own = append(own, RouteComponentEvidence{Route: c.Route, Part: c.Part, Generation: c.Generation, Digest: c.Digest, AdmissionGeneration: c.AdmissionGeneration})
		}
	}
	manifest, err := m.Encode()
	require.NoError(t, err)
	round := ActivationRound{"acme", 1, 7, 2, "r", bytes.Repeat([]byte{3}, 32), manifest}
	check := func(action ReceiptKind, want ActivationRound, unstaged bool, parts []RouteComponentEvidence) error {
		ctx := context.WithValue(t.Context(), roundKey{}, boundRound{action: action, deadline: time.Now().Add(time.Minute), want: want})
		return CheckRound(ctx, db, DeviceManagement, unstaged, func() ([]RouteComponentEvidence, error) { return parts, nil })
	}
	stored := func() (row ActivationRound) {
		require.NoError(t, db.Limit(1).Find(&row).Error)
		return row
	}

	for i := range own { // every part of this owner is required
		require.ErrorIs(t, check(ReceiptStaged, round, true, slices.Delete(slices.Clone(own), i, i+1)), ErrOwnerProof)
	}
	other := slices.Clone(own)
	other[0].Digest = bytes.Repeat([]byte{9}, 32)
	require.ErrorIs(t, check(ReceiptStaged, round, true, other), ErrOwnerProof)
	other = slices.Clone(own)
	other[0].AdmissionGeneration++
	require.ErrorIs(t, check(ReceiptStaged, round, true, other), ErrOwnerProof)
	other = slices.Clone(own)
	other[0].Generation++
	require.ErrorIs(t, check(ReceiptStaged, round, true, other), ErrOwnerProof)
	due := time.Now().Add(20 * time.Millisecond)
	late := context.WithValue(t.Context(), roundKey{}, boundRound{action: ReceiptStaged, deadline: due, want: round})
	require.ErrorIs(t, CheckRound(late, db, DeviceManagement, true, func() ([]RouteComponentEvidence, error) {
		<-time.After(time.Until(due)) // the evidence read outlives the request
		return own, nil
	}), ErrOwnerProof)
	require.Zero(t, stored())
	require.NoError(t, CheckRound(t.Context(), db, DeviceManagement, true, nil), "SHADOW and ABORT bind no round")
	require.NoError(t, check(ReceiptStaged, round, true, own))
	require.Equal(t, round, stored())

	for name, change := range map[string]func(*ActivationRound){
		"incarnation": func(r *ActivationRound) { r.Incarnation++ },
		"epoch":       func(r *ActivationRound) { r.Epoch++ },
		"round":       func(r *ActivationRound) { r.ProofRound-- },
		"request":     func(r *ActivationRound) { r.RequestID = "s" },
		"census":      func(r *ActivationRound) { r.CensusHash = bytes.Repeat([]byte{4}, 32) },
		"manifest":    func(r *ActivationRound) { r.Manifest = append(bytes.Clone(manifest), ' ') },
	} {
		wrong := round
		change(&wrong)
		require.ErrorIs(t, check(ReceiptStaged, wrong, false, own), ErrOwnerProof, name)
		require.ErrorIs(t, check(ReceiptAck, wrong, false, own), ErrOwnerProof, name)
	}
	later := round
	later.ProofRound++
	require.ErrorIs(t, check(ReceiptAck, later, false, own), ErrOwnerProof, "only STAGED opens a round")
	require.ErrorIs(t, check(ReceiptAck, round, false, own[1:]), ErrOwnerProof)
	require.Equal(t, round, stored())
	require.NoError(t, check(ReceiptStaged, later, false, own))
	require.Equal(t, later, stored())
}

// Under a hold the owner's parts may be gone. Its own open hold on that very activation stands in
// for them, and nothing else about the round is relaxed.
func TestCheckRoundFinishesAHeldActivationWithoutItsParts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ActivationRound{}, &DeliveryHold{}))
	manifest, err := manifestFixture().Encode()
	require.NoError(t, err)
	round := ActivationRound{"acme", 1, 7, 2, "r", bytes.Repeat([]byte{3}, 32), manifest}
	require.NoError(t, db.Create(&round).Error)
	key := RecoveryKey{TenantId: "acme", Incarnation: 1, Epoch: 7, BindingHash: bytes.Repeat([]byte{5}, 32)}
	check := func(want ActivationRound, held *RecoveryKey, deadline time.Time) error {
		ctx := context.WithValue(t.Context(), roundKey{}, boundRound{action: ReceiptAck, deadline: deadline, want: want, held: held})
		return CheckRound(ctx, db, DeviceManagement, false, func() ([]RouteComponentEvidence, error) { return nil, nil })
	}
	soon := time.Now().Add(time.Minute)
	require.ErrorIs(t, check(round, &key, soon), ErrOwnerProof, "no hold")
	hold := DeliveryHold{RecoveryKey: key}
	require.NoError(t, db.Create(&hold).Error)
	require.NoError(t, check(round, &key, soon))
	require.ErrorIs(t, check(round, nil, soon), ErrOwnerProof, "an ordinary step still needs the parts")
	require.ErrorIs(t, check(round, &key, time.Now()), ErrOwnerProof, "expired")
	for name, change := range map[string]func(*RecoveryKey){
		"epoch":   func(k *RecoveryKey) { k.Epoch-- },
		"binding": func(k *RecoveryKey) { k.BindingHash = bytes.Repeat([]byte{6}, 32) },
	} {
		other := key
		change(&other)
		require.ErrorIs(t, check(round, &other, soon), ErrOwnerProof, name)
	}
	later := round
	later.ProofRound++
	require.ErrorIs(t, check(later, &key, soon), ErrOwnerProof, "another round")
	require.NoError(t, db.Model(&hold).Update("returned_epoch", 8).Error)
	require.ErrorIs(t, check(round, &key, soon), ErrOwnerProof, "a lifted hold")
}

func TestBoundPinsTheOpenedOperation(t *testing.T) {
	op := newOperationFixture(t).op
	data, err := op.Encode()
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), roundKey{}, boundRound{operation: sha256.Sum256(data)})
	require.True(t, op.Bound(ctx))
	require.False(t, op.Bound(t.Context()), "opened by nobody")
	op.Deadline = op.Deadline.Add(time.Microsecond)
	require.False(t, op.Bound(ctx), "changed after it was opened")
}
