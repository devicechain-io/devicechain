// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// releaseCommandOwner gives api the released owner process of an ENFORCE activation,
// which an enforcing build asks for before it lets the tenant send. The claimsfixture
// build sets it; without that tag there is no owner to build.
var releaseCommandOwner func(t *testing.T, api *Api, op controljournal.OwnerOperation)

// releaseCommandOwnerAt is releaseCommandOwner for the rows installReleasedCommandOwner
// writes. The claimsfixture build sets it too.
var releaseCommandOwnerAt func(t *testing.T, api *Api, epoch, revision int64)

// releaseForTest follows installReleasedCommandOwner, whose rows the release matches.
func releaseForTest(t *testing.T, api *Api, epoch, revision int64) {
	t.Helper()
	if control.Enforced && releaseCommandOwnerAt != nil {
		releaseCommandOwnerAt(t, api, epoch, revision)
	}
}

// releaseOpForTest gives api the released owner of the activation op names.
func releaseOpForTest(t *testing.T, api *Api, op controljournal.OwnerOperation) {
	t.Helper()
	if control.Enforced && releaseCommandOwner != nil && op.Target == control.ModeEnforce {
		releaseCommandOwner(t, api, op)
	}
}

func installReleasedCommandOwner(t *testing.T, db *gorm.DB, epoch, revision int64) {
	t.Helper()
	now := time.Now().UTC()
	b := controljournal.ActivationBinding{TenantId: "acme", Incarnation: 1, ErasureEpoch: new(int64),
		Epoch: epoch, Revision: revision, RequestID: fmt.Sprint(epoch), Target: control.ModeEnforce}
	binding, err := b.Canonical()
	require.NoError(t, err)
	hash := sha256.Sum256(binding)
	h := sha256.Sum256([]byte("signed"))
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&commandIdentity{}).Error)
	require.NoError(t, db.Where("tenant_id = ? AND epoch = ?", "acme", epoch).Delete(&commandRelease{}).Error)
	require.NoError(t, db.Create(&commandIdentity{ActivationBinding: b, BindingHash: hash[:], State: controljournal.OwnerReleased,
		PreparedAt: now, CommittedAt: &now, ReleasedAt: &now}).Error)
	require.NoError(t, db.Create(&commandRelease{ActivationBinding: b, BindingHash: hash[:], ReleaseHash: h[:],
		Authorization: []byte("signed"), ReleasedAt: now}).Error)
}

func TestClaimsV20CDOwner(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(ctx)
	op := commandOperation{Binding: controljournal.ActivationBinding{TenantId: "acme", Incarnation: 1,
		ErasureEpoch: new(int64), Epoch: 18, Revision: 4, Target: control.ModeShadow, RequestID: "return"},
		Phase: controljournal.OwnerPrepared, Deadline: time.Now().Add(time.Minute)}
	apply := func() error { _, err := api.applyCommandOperation(ctx, op); return err }
	require.NoError(t, apply())
	require.NoError(t, apply())
	op.Binding.Incarnation++
	require.Error(t, apply())
	op.Binding.Incarnation--
	op.Phase = controljournal.OwnerCommitted
	require.NoError(t, apply())
	require.NoError(t, apply())
	_, err := api.commandActivation(db)
	require.ErrorIs(t, err, errControlDeferred)
	op.Phase = controljournal.OwnerReleased
	require.Error(t, apply())
	op.Authorization = []byte("signed release")
	require.NoError(t, apply())
	require.NoError(t, apply())
	op.Authorization = []byte("changed")
	require.Error(t, apply())
	active, err := api.commandActivation(db)
	require.NoError(t, err)
	require.False(t, active.Verified)
	op.Phase = controljournal.OwnerPrepared
	require.Error(t, apply())
	require.NoError(t, db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme").UpdateColumn("revision", 5).Error)
	_, err = api.commandActivation(db)
	require.NoError(t, err)
	require.NoError(t, db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme").UpdateColumn("revision", 3).Error)
	_, err = api.commandActivation(db)
	require.ErrorIs(t, err, errControlDeferred)
}

func TestClaimsV20CDIncompleteProof(t *testing.T) {
	for _, damage := range []string{
		"DELETE FROM control_activation_identities",
		"DELETE FROM control_activation_releases",
		"DELETE FROM control_admission_policies",
		"UPDATE control_activation_identities SET state = 'COMMITTED'",
		"UPDATE control_activation_releases SET binding_hash = 'other'",
		"UPDATE control_activation_releases SET authorization = 'other'",
		"UPDATE control_activation_releases SET incarnation = 2",
		"UPDATE control_activation_releases SET placement_epoch = 1",
		"UPDATE control_activation_releases SET erasure_epoch = 1",
		"UPDATE control_admission_policies SET requested = 'SHADOW'",
	} {
		t.Run(damage, func(t *testing.T) {
			api, ctx := commandActivationFixture(t)
			db := api.RDB.DB(ctx)
			require.NoError(t, db.Exec(damage).Error)
			_, err := api.commandActivation(db)
			require.ErrorIs(t, err, errControlDeferred)
		})
	}
}

func TestClaimsV20CDEvidenceAtAdmission(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	req := &CommandCreateRequest{Token: "queued", DeviceToken: "held", Name: "reboot"}
	_, err := api.CreateCommand(ctx, req)
	var refusal *EnqueueRejected
	require.ErrorAs(t, err, &refusal)
	_, err = api.CreateCommandBatch(ctx, batchRequest("batch", []string{"held"}))
	require.ErrorAs(t, err, &refusal)

	// The same held device was reachable in SHADOW. A queued row is
	// not permission to send after the hold becomes enforcing.
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&commandIdentity{}).Error)
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&commandRelease{}).Error)
	require.NoError(t, db.Exec("UPDATE control_admission_policies SET requested='SHADOW',effective='SHADOW',activation_epoch=NULL").Error)
	cmd, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.NoError(t, db.Exec("UPDATE control_admission_policies SET requested='ENFORCE',effective='ENFORCE',activation_epoch=17").Error)
	installReleasedCommandOwner(t, db, 17, 3)
	scaleJournal(t, api)
	api.syncDispatchGroup(ctx, "acme", cmd.Name, dispatchControlEffect(*cmd), []Command{*cmd},
		dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
	_, won, err := api.MarkSent(ctx, cmd.ID)
	require.ErrorAs(t, err, &refusal)
	require.False(t, won)
	stored := loadOrFail(t, api, ctx, cmd.ID)
	require.Equal(t, CommandQueued.String(), stored.Status)
	require.Zero(t, stored.DeliveryAttempts.Int32)
}

// A lost race rolls the whole enqueue back and tells the caller to send it again.
func TestClaimsV20CDLostRaceIsRetryable(t *testing.T) {
	for _, code := range []string{"40P01", "40001"} {
		api, ctx := commandActivationFixture(t)
		db := api.RDB.Database
		tables := []any{&Command{}, &CommandBatch{}}
		before := make([]int64, len(tables))
		for i, row := range tables {
			require.NoError(t, api.RDB.DB(ctx).Model(row).Count(&before[i]).Error)
		}
		lose := true
		require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:lose", func(tx *gorm.DB) {
			if lose && tx.Statement.Table == "commands" {
				tx.AddError(&pgconn.PgError{Code: code})
			}
		}))
		single := &CommandCreateRequest{Token: "single", DeviceToken: "free", Name: "reboot"}
		_, err := api.CreateCommand(ctx, single)
		require.ErrorIs(t, err, errEnqueueContended)
		_, err = api.CreateCommandBatch(ctx, batchRequest("bulk", []string{"free"}))
		require.ErrorIs(t, err, errEnqueueContended)
		for i, row := range tables {
			var stored int64
			require.NoError(t, api.RDB.DB(ctx).Model(row).Count(&stored).Error)
			require.Equal(t, before[i], stored)
		}

		lose = false
		_, err = api.CreateCommand(ctx, single)
		require.NoError(t, err)
		_, err = api.CreateCommandBatch(ctx, batchRequest("bulk", []string{"free"}))
		require.NoError(t, err)
	}
}

func TestClaimsV20CDFrozenGuard(t *testing.T) {
	// The normalized dump cannot pin raw PL/pgSQL. Guard changes after
	// qualification require a successor migration.
	require.Equal(t, "ba5d881078f5695b4984bd145c0357590b119bd89289e55842a873b5c571025c", fmt.Sprintf("%x", sha256.Sum256([]byte(dispatchSourceV20))))
	require.Equal(t, "796e8f0f58de5d8f4332f2d57a01ea358d0bb7316bf97a615e9ad42ea7b61b07", fmt.Sprintf("%x", sha256.Sum256([]byte(enqueueSourceV20))))
	require.Contains(t, commandGuardSwap, "commands ENABLE ALWAYS TRIGGER dc_require_control_enqueue")
	require.Contains(t, batchGuardSwap, "command_batches ENABLE ALWAYS TRIGGER dc_require_control_batch_enqueue")
}

func TestClaimsV20CDDrainLegacySentAndSettlement(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	cmd := enqueueFor(t, api, ctx, "legacy", "pump")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&Command{}).Where("id = ?", cmd.ID).UpdateColumn("status", CommandSent.String()).Error)
	require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 18, Revision: 4}
	_, clear, err := api.CommandGrantsClear(ctx, stamp)
	require.NoError(t, err)
	require.False(t, clear)
	require.NoError(t, db.Model(&Command{}).Where("id = ?", cmd.ID).UpdateColumn("status", CommandTimeout.String()).Error)
	_, clear, err = api.CommandGrantsClear(ctx, stamp)
	require.NoError(t, err)
	require.True(t, clear)
	require.ErrorIs(t, api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(inner context.Context, _ *gorm.DB) error {
		_, _, err := api.CommandGrantsClear(inner, stamp)
		return err
	}), errControlDeferred, "inside a caller's transaction")
}

func TestClaimsV20CDEnqueueMarker(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.Database
	db.Dialector = admissionDialect{db.Dialector}
	var markers [][]any
	require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "SELECT pg_advisory_xact_lock(?)" {
			return // existing batch headroom lock
		}
		if tx.Statement.SQL.String() == sharedOwnerFence {
			return // the owner fence, taken before the policy row
		}
		require.Contains(t, tx.Statement.SQL.String(), "set_config('dc.control_enqueue'")
		require.Contains(t, tx.Statement.SQL.String(), "::text, true)")
		require.NotSame(t, db.Statement.ConnPool, tx.Statement.ConnPool)
		markers = append(markers, tx.Statement.Vars)
	}))
	_, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "single", DeviceToken: "free", Name: "reboot"})
	require.NoError(t, err)
	_, err = api.CreateCommandBatch(ctx, batchRequest("bulk", []string{"free"}))
	require.NoError(t, err)
	require.Equal(t, [][]any{
		{"acme", int64(17), int64(3), "direct", "single"},
		{"acme", int64(17), int64(3), "batch", "bulk"},
	}, markers)
}

// A writer from the previous release does not take the stage interlock: during a rolling upgrade
// it can copy user-management's committed SHADOW return into the projection before this owner
// commits. The stage still fences dispatch, so the owner finishes the return instead of refusing
// COMMIT on every retry. Anything else ahead of the stage still refuses.
func TestClaimsV20CDCommitsAReturnAnOldWriterAlreadyCopied(t *testing.T) {
	for _, plant := range []string{"copied", "enforce", "ahead"} {
		t.Run(plant, func(t *testing.T) {
			api, ctx := commandActivationFixture(t)
			db := api.RDB.DB(ctx)
			op := commandOperation{Binding: controljournal.ActivationBinding{TenantId: "acme", Incarnation: 1,
				ErasureEpoch: new(int64), Epoch: 18, Revision: 4, Target: control.ModeShadow, RequestID: "return"},
				Phase: controljournal.OwnerPrepared, Deadline: time.Now().Add(time.Minute)}
			apply := func() error { _, err := api.applyCommandOperation(ctx, op); return err }
			require.NoError(t, apply())
			copied := map[string]any{"effective": control.ModeShadow, "requested": control.ModeShadow, "revision": 4, "activation_epoch": nil}
			switch plant {
			case "enforce":
				copied = map[string]any{"revision": 4}
			case "ahead":
				copied["revision"] = 5
			}
			require.NoError(t, db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme").Updates(copied).Error)
			op.Phase = controljournal.OwnerCommitted
			if plant != "copied" {
				require.ErrorIs(t, apply(), errControlDeferred)
				return
			}
			require.NoError(t, apply())
			require.NoError(t, apply(), "a retry")
			op.Phase, op.Authorization = controljournal.OwnerReleased, []byte("signed release")
			require.NoError(t, apply())
			active, err := api.commandActivation(db)
			require.NoError(t, err)
			require.False(t, active.Verified)
		})
	}
}
