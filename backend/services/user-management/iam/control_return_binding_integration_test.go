// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	dctest "github.com/devicechain-io/dc-microservice/test"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var returnLogs *dctest.LogSink

func TestMain(m *testing.M) {
	returnLogs = dctest.InstallLogSink()
	os.Exit(m.Run())
}

func returnFixture(t *testing.T) (*Coordinator, *gorm.DB, ControlRequest) {
	t.Helper()
	s, db, key := claimsStore(t, false)
	_, err := s.EnsurePlacement(t.Context(), 4)
	require.NoError(t, err)
	c := testCoordinator(s)
	installAbortOwners(c, db)
	return c, db, requested(key.tenant)
}

func TestClaimsV20ReturnDormant(t *testing.T) {
	ctx := t.Context()
	c, db, in := returnFixture(t)
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}

	require.False(t, control.Enforced)
	in.Target, in.RequestID = control.ModeShadow, "back"
	c.store.db.Database = c.store.db.Database.Debug()
	off := c.store.Coordinator(func(ctx context.Context, tenant, rev string) cr.Census {
		require.Equal(t, "peer", tenant)
		require.Equal(t, "1", rev)
		require.NoError(t, v118TenantPolicy(db, tenant))
		return cleanCensus()
	}, nil, nil, "")
	logs := returnLogs.Capture(t)
	status, err := off.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, &ControlStatus{Tenant: in.Tenant, RequestID: in.RequestID, Phase: recoveryRequired,
		Target: control.ModeShadow, Effective: control.ModeShadow, Revision: 1, Fenced: true,
		Blockers: []cj.ReadinessBlocker{deliveryRecoveryBlocker}}, status)
	in.Tenant = "peer"
	status, err = off.Request(ctx, in)
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
	require.Nil(t, status)
	// Compare the actual SQL debug log to main, including lock strengths
	// and order. Ignore timings, source line numbers and random savepoint IDs.
	var got []string
	dec := json.NewDecoder(strings.NewReader(logs.String()))
	for dec.More() {
		var entry struct{ Message, SQL, Level string }
		require.NoError(t, dec.Decode(&entry))
		if entry.Message == "slow database statement" {
			require.Equal(t, "warn", entry.Level)
		} else {
			require.Equal(t, "database statement", entry.Message)
			require.Equal(t, "info", entry.Level)
		}
		if strings.HasPrefix(entry.SQL, "SAVEPOINT sp") {
			entry.SQL = "SAVEPOINT"
		}
		got = append(got, entry.SQL)
	}

	// Let GORM expand the tenant and tier projections just as TenantByToken does.
	lookup := db.Session(&gorm.Session{DryRun: true}).Joins("Tier").
		Where("iam_tenants.token = ?", in.Tenant).First(&Tenant{})
	require.NoError(t, lookup.Error)
	tenant := []string{
		`SELECT * FROM "iam_tenants" WHERE token = $1 AND "iam_tenants"."deleted_at" IS NULL ORDER BY "iam_tenants"."id" LIMIT $2 FOR UPDATE`,
		`SELECT * FROM "user-management"."purged_tenants" WHERE completed_at IS NULL AND token IN ($1) LIMIT $2`,
	}
	replay := []string{
		`SELECT epoch, request_hash FROM "iam_control_activation_requests" WHERE tenant_id = $1 AND incarnation = $2 AND request_id = $3 LIMIT $4`,
		`SELECT "request_hash" FROM "iam_control_shadow_receipts" WHERE tenant_id = $1 AND incarnation = $2 AND request_id = $3 LIMIT $4`,
		`SELECT "request_hash" FROM "iam_control_activation_returns" WHERE tenant_id = $1 AND incarnation = $2 AND request_id = $3 LIMIT $4`,
	}
	check := append(tenant,
		`LOCK TABLE iam_control_admission_policy_revisions IN SHARE ROW EXCLUSIVE MODE`,
		`SELECT * FROM "iam_control_admission_policy_revisions" WHERE tenant_id = $1 ORDER BY revision DESC LIMIT $2`,
		`SELECT * FROM "iam_control_admission_policy_revisions" WHERE tenant_id = $1 ORDER BY revision DESC LIMIT $2`,
		`SAVEPOINT`,
		`SELECT * FROM "iam_partition_config" WHERE "iam_partition_config"."id" = $1 ORDER BY "iam_partition_config"."id" LIMIT $2 FOR SHARE`,
		`SELECT * FROM "iam_vpartition_assignments" ORDER BY vpartition`,
		`SELECT * FROM "iam_tenant_vpartition_overrides"`,
	)
	check = append(check, replay...)
	check = append(check, `SELECT * FROM "iam_control_activation_requests" WHERE tenant_id = $1 AND incarnation = $2 ORDER BY epoch DESC LIMIT $3 FOR UPDATE`)
	first := append([]string{lookup.Statement.SQL.String()}, tenant...)
	first = append(first, replay...)
	first = append(first, check...)
	want := append(first, `SELECT * FROM "iam_control_activation_returns" WHERE tenant_id = $1 AND incarnation = $2 AND after_epoch = $3 LIMIT $4`)
	want = append(want, first...)
	want = append(want, `SELECT count(*) FROM "iam_control_shadow_receipts" WHERE tenant_id = $1 AND incarnation = $2 AND revision = $3`)
	want = append(want, check...)
	require.Equal(t, want, got)
}

func TestClaimsV20ReturnAcrossSuccessor(t *testing.T) {
	ctx := t.Context()
	c, db, in := returnFixture(t)
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	back := in
	back.Target, back.RequestID = control.ModeShadow, "slow"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2

	// Pause the return inside discovery. A second coordinator must be able
	// to finish a return and commit a fresh ENFORCE before discovery returns.
	slow := testCoordinator(c.store)
	var before journalRequest
	slow.scan = func(ctx context.Context, tenant, revision string) cr.Census {
		require.Equal(t, "2", revision)
		other := back
		other.RequestID = "fast"
		_, err := c.Request(ctx, other)
		require.NoError(t, err)
		for range 6 {
			require.NoError(t, c.Resume(ctx))
		}
		in.RequestID, in.ExpectedRevision, in.ExpectedEffectiveRevision = "successor", 3, 3
		_, err = c.Request(ctx, in)
		require.NoError(t, err)
		for range 3 {
			require.NoError(t, c.Resume(ctx))
		}
		require.NoError(t, db.Where("request_id = ?", in.RequestID).Take(&before).Error)
		require.Equal(t, commitActivation, before.Phase)
		_, err = claimJournalLease(db, before.key(), "successor-worker", 0, time.Minute)
		require.NoError(t, err)
		require.NoError(t, before.key().request(db).Take(&before).Error)
		require.Equal(t, "successor-worker", before.LeaseOwner)
		return lostParticipation(ctx, tenant, revision)
	}
	_, err = slow.Request(ctx, back)
	var count int64
	require.NoError(t, db.Model(&deliveryRecovery{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Model(&pendingReturn{}).Count(&count).Error)
	require.Zero(t, count)
	var after journalRequest
	require.NoError(t, before.key().request(db).Take(&after).Error)
	require.Equal(t, before, after)
	require.ErrorIs(t, err, errActivationFenced)
}

// A scan is valid for one operation, proof round and serving revision.
func TestClaimsV20ReturnScanChanges(t *testing.T) {
	for _, change := range []string{"successor", "round", "commit", "local-to-owner", "owner-to-local"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			c, db, in := returnFixture(t)
			back := in
			back.Target, back.RequestID = control.ModeShadow, "slow"
			var opened *ControlStatus
			if change != "local-to-owner" {
				var err error
				opened, err = c.Request(ctx, in)
				require.NoError(t, err)
				require.NoError(t, c.Resume(ctx))
			}
			if change == "owner-to-local" {
				back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
				for range 5 {
					require.NoError(t, c.Resume(ctx))
				}
			}
			slow := testCoordinator(c.store)
			scanned := false
			slow.scan = func(ctx context.Context, tenant, revision string) cr.Census {
				scanned = true
				switch change {
				case "successor":
					// Abort before COMMIT so the new operation has exactly the
					// same revisions and proof round as its predecessor.
					_, err := c.Abort(ctx, ControlAbort{Tenant: tenant, RequestID: in.RequestID, ExpectedEpoch: opened.Epoch,
						ExpectedIncarnation: opened.Incarnation, Actor: "second operator", Reason: "change"})
					require.NoError(t, err)
					require.NoError(t, c.Resume(ctx))
					in.RequestID = "next"
					next, err := c.Request(ctx, in)
					require.NoError(t, err)
					require.Greater(t, next.Epoch, opened.Epoch)
					require.Equal(t, opened.Revision, next.Revision)
					return cleanCensus()
				case "round":
					scan := c.scan
					c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
						v := scan(ctx, tenant, revision)
						v.Writers[cj.CommandDelivery][1].UID = "replacement"
						return v
					}
					require.NoError(t, c.Resume(ctx))
					var row journalRequest
					require.NoError(t, db.Take(&row).Error)
					require.EqualValues(t, 2, row.ProofRound)
					return cleanCensus()
				case "commit":
					for range 2 {
						require.NoError(t, c.Resume(ctx))
					}
				case "local-to-owner":
					_, err := c.Request(ctx, in)
					require.NoError(t, err)
					for range 3 {
						require.NoError(t, c.Resume(ctx))
					}
				case "owner-to-local":
					other := back
					other.RequestID = "fast"
					_, err := c.Request(ctx, other)
					require.NoError(t, err)
					for range 6 {
						require.NoError(t, c.Resume(ctx))
					}
					return cleanCensus()
				}
				return lostParticipation(ctx, tenant, revision)
			}
			_, err := slow.Request(ctx, back)
			require.True(t, scanned)
			for _, model := range []any{&deliveryRecovery{}, &pendingReturn{}, &shadowReceipt{}} {
				var count int64
				require.NoError(t, db.Model(model).Count(&count).Error)
				require.Zero(t, count, "%T", model)
			}
			require.ErrorIs(t, err, errActivationFenced)
		})
	}
}

func TestClaimsV20ReturnGoverningRevision(t *testing.T) {
	ctx := t.Context()
	c, db, in := returnFixture(t)
	opened, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}

	// A cancelled SHADOW leaves epoch one governing. Only a caller
	// expecting the live policy revisions can fence that release.
	back := in
	back.Target, back.RequestID = control.ModeShadow, "cancelled"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	cancelled, err := c.Request(ctx, back)
	require.NoError(t, err)
	_, err = c.Abort(ctx, ControlAbort{Tenant: in.Tenant, RequestID: back.RequestID, ExpectedEpoch: cancelled.Epoch,
		ExpectedIncarnation: opened.Incarnation, Actor: "second operator", Reason: "cancel change"})
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
		require.Equal(t, "2", revision)
		return lostParticipation(ctx, tenant, revision)
	}
	back.RequestID, back.ExpectedRevision, back.ExpectedEffectiveRevision = "stale", 1, 1
	_, err = c.Request(ctx, back)
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
	var count int64
	require.NoError(t, db.Model(&deliveryRecovery{}).Count(&count).Error)
	require.Zero(t, count)
	back.RequestID, back.ExpectedRevision, back.ExpectedEffectiveRevision = "recover", 2, 2
	queued, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", queued.Phase)
	var d deliveryRecovery
	require.NoError(t, db.Take(&d).Error)
	require.Equal(t, opened.Incarnation, d.Incarnation)
	require.Equal(t, opened.Epoch, d.Epoch)
	require.Equal(t, opened.RequestID, d.RequestID)
	require.Equal(t, opened.Revision, d.Revision)
	require.EqualValues(t, 1, d.ProofRound)
	require.Equal(t, "PARTICIPATION_LOST", d.Reason)
	var pending pendingReturn
	require.NoError(t, db.Take(&pending).Error)
	require.Equal(t, cancelled.Epoch, pending.AfterEpoch)
}

func TestClaimsV20StatusDoesNotDecideDeliveryLoss(t *testing.T) {
	ctx := t.Context()
	c, db, in := returnFixture(t)
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	released := resumeUntil(t, c, in.Tenant, completeActivation)
	require.True(t, released.Active)

	scan := c.scan
	c.scan = lostParticipation
	for range 3 {
		status, err := c.Status(ctx, in.Tenant)
		require.NoError(t, err)
		require.False(t, status.Active)
		require.True(t, status.Fenced)
		require.Equal(t, control.ModeShadow, status.Effective)
		require.Equal(t, released.Epoch, status.Epoch)
		var n int64
		require.NoError(t, db.Model(&deliveryRecovery{}).Count(&n).Error)
		require.Zero(t, n, "status must not commit a recovery decision")
		require.True(t, hasBlocker(status, "PARTICIPATION_LOST"))
	}
	c.scan = scan
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, released, status, "a later healthy read can attest the same release")
}

func TestClaimsV20StaleReturnAfterSuccessorRelease(t *testing.T) {
	ctx := t.Context()
	c, db, in := returnFixture(t)
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	first := resumeUntil(t, c, in.Tenant, completeActivation)
	back := in
	back.Target, back.RequestID = control.ModeShadow, "back"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	_, err = c.Request(ctx, back)
	require.NoError(t, err)
	resumeUntil(t, c, in.Tenant, completeActivation)
	in.RequestID, in.ExpectedRevision, in.ExpectedEffectiveRevision = "successor", 3, 3
	_, err = c.Request(ctx, in)
	require.NoError(t, err)
	successor := resumeUntil(t, c, in.Tenant, completeActivation)
	require.Greater(t, successor.Epoch, first.Epoch)
	require.True(t, successor.Active)

	scan := c.scan
	c.scan = lostParticipation
	back.RequestID = "stale"
	_, err = c.Request(ctx, back)
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
	var n int64
	require.NoError(t, db.Model(&deliveryRecovery{}).Count(&n).Error)
	require.Zero(t, n, "the stale return must not fence the successor")
	c.scan = scan
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, successor, status)
}
