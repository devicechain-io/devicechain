// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The served form of the same steps, as OwnerProcess.Answer calls it.
func TestClaimsV20CDApplyControlOperation(t *testing.T) {
	for _, target := range []control.Mode{control.ModeShadow, control.ModeEnforce} {
		t.Run(string(target), func(t *testing.T) {
			api, ctx := commandActivationFixture(t)
			db := api.RDB.DB(ctx)
			now := time.Now().UTC().Truncate(time.Microsecond)
			floor := int64(11)
			op := commandOwnerFixture(target, now)
			apply := func(kind controljournal.ReceiptKind, change func(*controljournal.OwnerOperation)) error {
				r := op
				r.Action = kind
				if kind == controljournal.ReceiptAck || kind == controljournal.ReceiptReleased {
					r.DeviceErasureEpoch = &floor
				}
				if kind == controljournal.ReceiptReleased {
					r.Release = commandReleaseFor(t, op.ActivationProof)
				}
				if change != nil {
					change(&r)
				}
				at, err := ownerqual.Apply(t, api, ctx, r)
				if err == nil {
					require.False(t, at.Before(now) || at.After(time.Now()), "%s was observed at %s", kind, at)
				}
				return err
			}
			require.ErrorIs(t, apply(controljournal.ReceiptWritersIdle, nil), errControlDeferred, "a read-back staged the tenant")
			for name, change := range map[string]func(*controljournal.OwnerOperation){
				"past its deadline": func(r *controljournal.OwnerOperation) {
					r.Deadline = time.Now().UTC().Add(-time.Millisecond).Truncate(time.Microsecond)
				},
				"another floor": func(r *controljournal.OwnerOperation) { r.ErasureEpoch = &floor },
				"another area": func(r *controljournal.OwnerOperation) {
					r.Owner, r.Boot.Area = controljournal.DeviceManagement, controljournal.DeviceManagement
				},
				"malformed": func(r *controljournal.OwnerOperation) { r.Boot.PodUID = "" },
			} {
				require.ErrorIs(t, apply(controljournal.ReceiptStaged, change), errControlDeferred, name)
			}
			if !control.Enforced { // An enforcing build checks control with no boundary too.
				boundary := api.commandBoundary
				api.commandBoundary = nil
				require.ErrorIs(t, apply(controljournal.ReceiptStaged, nil), errControlDeferred, "enforcement is off")
				api.commandBoundary = boundary
			}
			require.ErrorIs(t, api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(inner context.Context, _ *gorm.DB) error {
				r := op
				r.Action = controljournal.ReceiptStaged
				_, err := ownerqual.Apply(t, api, inner, r)
				return err
			}), errControlDeferred, "inside a caller's transaction")
			var stages int64
			require.NoError(t, db.Model(&controljournal.ActivationStage{}).Count(&stages).Error)
			require.Zero(t, stages, "a refusal staged something")

			cmd := enqueueFor(t, api, ctx, "open", "pump")
			require.NoError(t, db.Model(&Command{}).Where("id = ?", cmd.ID).UpdateColumn("status", CommandSent.String()).Error)
			for range 2 {
				require.NoError(t, apply(controljournal.ReceiptStaged, nil))
				require.NoError(t, apply(controljournal.ReceiptWritersIdle, nil))
			}
			require.ErrorIs(t, apply(controljournal.ReceiptStaged, func(r *controljournal.OwnerOperation) {
				r.Epoch, r.Revision, r.RequestID = r.Epoch+1, r.Revision+1, "next"
			}), errControlDeferred, "a later operation replaced a stage that was never released")
			require.ErrorIs(t, apply(controljournal.ReceiptGrantsClear, nil), errControlDeferred, "a SENT command is open")
			require.ErrorIs(t, apply(controljournal.ReceiptAck, nil), errControlDeferred, "committed over a SENT command")
			require.NoError(t, db.Model(&Command{}).Where("id = ?", cmd.ID).UpdateColumn("status", CommandTimeout.String()).Error)
			require.NoError(t, apply(controljournal.ReceiptGrantsClear, nil))
			require.ErrorIs(t, apply(controljournal.ReceiptGrantsClear, func(r *controljournal.OwnerOperation) { r.RequestID = "other" }), errControlDeferred, "another operation's stage")
			require.ErrorIs(t, apply(controljournal.ReceiptHandoffsClear, func(r *controljournal.OwnerOperation) { r.Subject = r.Boot.KeyID }), errControlDeferred, "this fixture never registered a process")

			op.ProofRound++ // a later round of the same operation finds the same stage
			require.NoError(t, apply(controljournal.ReceiptStaged, nil))
			for range 2 {
				require.NoError(t, apply(controljournal.ReceiptAck, nil))
			}
			_, err := api.commandActivation(db)
			require.ErrorIs(t, err, errControlDeferred, "ACK opened the stage")
			if target == control.ModeEnforce {
				other := floor + 1
				require.ErrorIs(t, apply(controljournal.ReceiptAck, func(r *controljournal.OwnerOperation) { r.DeviceErasureEpoch = &other }), errControlDeferred, "another device floor")
			}
			for range 2 {
				require.NoError(t, apply(controljournal.ReceiptReleased, nil))
			}
			releaseOpForTest(t, api, op)
			active, err := api.commandActivation(db)
			require.NoError(t, err)
			require.Equal(t, target == control.ModeEnforce, active.Verified)

			// The answer was lost and the operation has moved on. Only the original release,
			// under its own round, reads the result back. It may come to a later process.
			original := commandReleaseFor(t, op.ActivationProof)
			require.ErrorIs(t, apply(controljournal.ReceiptReleased, func(r *controljournal.OwnerOperation) {
				r.ProofRound, r.Release = r.ProofRound+1, original
				require.False(t, r.Valid(), "the request itself is malformed")
			}), errControlDeferred, "a release under another round")
			require.ErrorIs(t, apply(controljournal.ReceiptReleased, func(r *controljournal.OwnerOperation) {
				r.ProofRound++
				r.Release = commandReleaseFor(t, r.ActivationProof)
				require.True(t, r.Valid(), "only the stored release can refuse this one")
			}), errControlDeferred, "a second release")
			require.NoError(t, apply(controljournal.ReceiptReleased, func(r *controljournal.OwnerOperation) {
				r.Boot.ContainerID, r.Deadline = "restart", now.Add(10*time.Minute)
			}))
			if target != control.ModeEnforce {
				return
			}
			other := floor + 1
			require.ErrorIs(t, apply(controljournal.ReceiptReleased, func(r *controljournal.OwnerOperation) { r.DeviceErasureEpoch = &other }), errControlDeferred, "another device floor on a retry")
			// A hold since the release closes the gate and opens it under the next number.
			gate := db.Model(&dispatchGate{}).Where("tenant_id = ?", "acme").Session(&gorm.Session{})
			require.NoError(t, gate.Updates(map[string]any{"sequence": 2, "state": h.GateSealed}).Error)
			require.NoError(t, apply(controljournal.ReceiptReleased, nil))
			require.NoError(t, gate.Update("epoch", 19).Error)
			require.ErrorIs(t, apply(controljournal.ReceiptReleased, nil), errControlDeferred, "another operation's gate")
		})
	}
}

func commandOwnerFixture(target control.Mode, now time.Time) controljournal.OwnerOperation {
	return controljournal.OwnerOperation{ActivationProof: controljournal.ActivationProof{ActivationBinding: controljournal.ActivationBinding{
		TenantId: "acme", Incarnation: 1, ErasureEpoch: new(int64), Epoch: 18, Revision: 4, RequestID: "served", Target: target}, ProofRound: 1, CensusHash: make([]byte, 32)},
		Owner: controljournal.CommandDelivery, Subject: controljournal.StoreSubject, Deadline: now.Add(time.Minute),
		Boot: controljournal.OwnerBoot{Instance: "i", Namespace: "n", ServiceAccount: "s", AccountUID: "a", PodName: "p", PodUID: "u", Area: controljournal.CommandDelivery,
			Release: "r", ImageDigest: "d", ContainerID: "c", StartedAt: now.Add(-time.Hour), KeyID: "k"}}
}

// GRANTS_CLEAR and ACK each take a second transaction. Something may happen before it.
func TestClaimsV20CDOwnerReadsBack(t *testing.T) {
	setup := func(t *testing.T) (*Api, context.Context, controljournal.OwnerOperation, func(nth int, fn func(*gorm.DB))) {
		api, ctx := commandActivationFixture(t)
		op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
		op.Action = controljournal.ReceiptStaged
		_, err := ownerqual.Apply(t, api, ctx, op)
		require.NoError(t, err)
		return api, ctx, op, func(nth int, fn func(*gorm.DB)) {
			require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:owner_read", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*commandIdentity); ok {
					if nth--; nth == 0 {
						fn(tx.Session(&gorm.Session{NewDB: true}))
					}
				}
			}))
		}
	}
	t.Run("the stage is gone after the grants check", func(t *testing.T) {
		api, ctx, op, before := setup(t)
		before(1, func(tx *gorm.DB) {
			for _, row := range []any{&controljournal.ActivationStage{}, &commandIdentity{}, &commandRelease{}, &controljournal.Policy{}} {
				require.NoError(t, tx.Where("tenant_id = ?", "acme").Delete(row).Error)
			}
		})
		op.Action = controljournal.ReceiptGrantsClear
		_, err := ownerqual.Apply(t, api, ctx, op)
		require.ErrorIs(t, err, errControlDeferred, "the read-back staged the tenant again")
	})
	t.Run("the grants check dates its receipt", func(t *testing.T) {
		api, ctx, op, before := setup(t)
		var readBack time.Time
		before(1, func(*gorm.DB) {
			// The read-back starts in a later microsecond, so its own time would show.
			readBack = time.Now().Truncate(time.Microsecond)
			for !time.Now().Truncate(time.Microsecond).After(readBack) {
			}
		})
		op.Action = controljournal.ReceiptGrantsClear
		at, err := ownerqual.Apply(t, api, ctx, op)
		require.NoError(t, err)
		require.False(t, readBack.IsZero())
		require.False(t, at.After(readBack))
	})
	t.Run("the commit is not there to acknowledge", func(t *testing.T) {
		api, ctx, op, before := setup(t)
		before(2, func(tx *gorm.DB) {
			require.NoError(t, tx.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme").Update("revision", 3).Error)
		})
		op.Action, op.DeviceErasureEpoch = controljournal.ReceiptAck, new(int64)
		_, err := ownerqual.Apply(t, api, ctx, op)
		require.ErrorIs(t, err, errControlDeferred)
	})
}

// commandReleaseFor is user-management's decision. The same call always gives the same bytes.
func commandReleaseFor(t *testing.T, proof controljournal.ActivationProof) []byte {
	t.Helper()
	proof.ErasureEpoch = nil
	payload, err := json.Marshal(controljournal.ActivationReceipt{ActivationProof: proof, Owner: controljournal.UserManagement, Kind: controljournal.ReceiptRelease,
		Subject: controljournal.StoreSubject, ObservedAt: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)})
	require.NoError(t, err)
	evidence, err := controljournal.SignActivationEvidence(controljournal.PurposeReleaseAuthorization, ed25519.NewKeyFromSeed(make([]byte, 32)), payload)
	require.NoError(t, err)
	return evidence
}
