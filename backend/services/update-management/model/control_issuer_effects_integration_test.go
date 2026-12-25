// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"bytes"
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
)

func closeOTAIssuer(t *testing.T, e *pgRollouts, s issuerStore) {
	t.Helper()
	_, err := s.close(e.ctx(), issuerProof(e.tenant), []issuerBoot{firstIssuer})
	require.NoError(t, err)
}

func TestClaimsV20OTAReceiptClosurePostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	ctx := e.ctx()
	req := otaRequest(t, ctx, api, "dev-0", "fw-2")
	decision, err := api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, decision.AssignmentToken)
	require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
	closeOTAIssuer(t, e, s)

	replay, err := api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.Equal(t, decision, replay)
	req.LineID++
	_, err = api.AssignWithOTAReceipt(ctx, req)
	fresh, readErr := api.ReadOTAReceipt(ctx, req)
	require.NoError(t, readErr)
	require.Nil(t, fresh, "closure must leave no fresh receipt")
	require.ErrorIs(t, err, errUpdateDeferred)
	require.Len(t, e.desired.sent, 1)
}

func TestClaimsV20OTAReceiptLockOrderPostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	ctx := e.ctx()
	req := otaRequest(t, ctx, api, "dev-0", "fw-2")
	db := s.db.DB(ctx)
	holder := db.Begin()
	defer holder.Rollback()
	var pid int
	require.NoError(t, holder.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	require.NoError(t, holder.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270415000001))", e.tenant).Error)

	result := make(chan error, 1)
	go func() {
		_, err := api.AssignWithOTAReceipt(ctx, req)
		result <- err
	}()
	var locks []struct{ Registry, Purge bool }
	require.Eventually(t, func() bool {
		err := db.Raw(`SELECT
			EXISTS (SELECT FROM pg_locks l WHERE l.pid = a.pid AND l.locktype = 'advisory' AND l.granted
				AND l.classid::bigint = (20270415000001::bigint >> 32)
				AND l.objid::bigint = (20270415000001::bigint & 4294967295)) AS registry,
			EXISTS (SELECT FROM pg_locks l WHERE l.pid = a.pid AND l.relation = 'purged_tenants'::regclass
				AND l.mode = 'ShareLock' AND l.granted) AS purge
			FROM pg_stat_activity a WHERE ? = ANY(pg_blocking_pids(a.pid)) AND a.wait_event = 'advisory'`, pid).Scan(&locks).Error
		return err == nil && len(locks) == 1
	}, 450*time.Millisecond, 5*time.Millisecond)
	require.True(t, locks[0].Registry, "registry must be held before waiting for tenant")
	require.False(t, locks[0].Purge, "purge protection must follow tenant admission")
	require.NoError(t, holder.Rollback().Error)
	require.NoError(t, <-result)
}

func TestClaimsV20OTAReceiptPreflightPostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	req := otaRequest(t, e.ctx(), api, "dev-0", "fw-2")
	read := api.updateControl
	api.updateControl = func(ctx context.Context, tenant, device, target string) (updateAdmission, error) {
		closeOTAIssuer(t, e, s)
		return read(ctx, tenant, device, target)
	}
	_, err := api.AssignWithOTAReceipt(e.ctx(), req)
	require.ErrorIs(t, err, errUpdateDeferred)
	receipt, err := api.ReadOTAReceipt(e.ctx(), req)
	require.NoError(t, err)
	require.Nil(t, receipt, "a closure during the policy lookup must win before receipt admission")
}

func TestClaimsV20OTARolloutClosurePostgres(t *testing.T) {
	t.Run("open", func(t *testing.T) {
		e, api, _ := assignmentIssuerPG(t)
		e.start(t, api, "open", 1)
		require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
	})
	t.Run("before tick", func(t *testing.T) {
		e, api, s := assignmentIssuerPG(t)
		closeOTAIssuer(t, e, s)
		id := e.start(t, api, "closed", 1)
		_, err := api.StepRollout(e.ctx(), id)
		require.Empty(t, e.inFlightAttempts(t, api), "a closed issuer must not dispatch a target")
		require.Empty(t, e.desired.sent)
		require.ErrorIs(t, err, errUpdateDeferred)
	})
	t.Run("after tick commit", func(t *testing.T) {
		e, api, s := assignmentIssuerPG(t)
		admit := api.updateControl
		api.updateControl = func(ctx context.Context, tenant, device, target string) (updateAdmission, error) {
			if len(e.inFlightAttempts(t, api)) == 1 {
				closeOTAIssuer(t, e, s)
			}
			return admit(ctx, tenant, device, target)
		}
		e.start(t, api, "committed", 1)
		require.Len(t, e.inFlightAttempts(t, api), 1)
		require.Empty(t, e.desired.sent)
		require.EqualValues(t, 1, api.Undelivered.Load(), "post-commit publication reached issuer admission")
	})
}

func TestClaimsV20OTASyncClosurePostgres(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		kind := ota.KindUpdateAssignment
		if cancel {
			kind = ota.KindUpdateCancel
		}
		t.Run(kind, func(t *testing.T) {
			e, api, s := assignmentIssuerPG(t)
			ctx := e.ctx()
			v, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
			require.NoError(t, err)
			if cancel {
				require.NoError(t, e.mgr.DB(ctx).Model(&v.Attempt).Update("cancel_requested", true).Error)
			}
			views, err := api.CurrentUpdates(ctx, "dev-0")
			require.NoError(t, err)
			require.Len(t, views, 1)
			require.NoError(t, api.PublishSyncAnswer(ctx, "dev-0", views))
			require.Equal(t, []string{ota.KindUpdateAssignment, kind}, e.desired.kinds(t, "dev-0"))

			closeOTAIssuer(t, e, s)
			err = api.PublishSyncAnswer(ctx, "dev-0", views)
			require.Len(t, e.desired.sent, 2, "a closed issuer must not answer sync")
			require.ErrorIs(t, err, errUpdateDeferred)
		})
	}
}

func TestClaimsV20OTACancelClosurePostgres(t *testing.T) {
	for _, effect := range []string{"cancel", "abandon", "deadline", "stale request reply"} {
		t.Run(effect, func(t *testing.T) {
			e, api, s := assignmentIssuerPG(t)
			ctx := e.ctx()
			v, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
			require.NoError(t, err)
			if effect == "abandon" {
				require.NoError(t, e.mgr.DB(ctx).Model(&v.Attempt).Update("state", string(ota.StateUnknown)).Error)
			}
			closeOTAIssuer(t, e, s)

			switch effect {
			case "cancel":
				_, err = api.CancelUpdate(ctx, v.Assignment.Token)
			case "abandon":
				_, err = api.AbandonUnknown(ctx, v.Assignment.Token, "operator verified")
			case "deadline":
				_, err = api.tickOne(ctx, v.Attempt.ID, api.now().Add(2*time.Hour))
			case "stale request reply":
				err = api.PublishCancelFor(ctx, "dev-0", v.Attempt.Token, v.Assignment.Token)
			}
			require.Len(t, e.desired.sent, 1, "a closed issuer must not publish cancel")
			current, readErr := api.AssignmentByToken(ctx, v.Assignment.Token)
			require.NoError(t, readErr)
			require.Equal(t, v.Attempt.Version, current.Attempt.Version, "a closed issuer must not update the attempt")
			require.ErrorIs(t, err, errUpdateDeferred)
		})
	}
}

func TestClaimsV20OTAGrantClosurePostgres(t *testing.T) {
	e, api, s := assignmentIssuerPG(t)
	ctx := e.ctx()
	v, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	kp, err := secrets.NewInstanceKeyProvider(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	store := secrets.NewStore(e.mgr.Database, kp)
	api.Secrets, api.DownloadBaseURL = store, "https://updates.example.test"
	grant, err := api.GrantDownload(ctx, "dev-0", v.Assignment.Token)
	require.NoError(t, err)
	require.NoError(t, api.PublishGrant(ctx, "dev-0", v.Assignment.Token, grant))
	require.Len(t, e.desired.sent, 2)

	closeOTAIssuer(t, e, s)
	t.Run("mint", func(t *testing.T) {
		replica := e.issuerReplica()
		reads := &countingResolves{SecretStore: store}
		replica.Secrets, replica.DownloadBaseURL = reads, api.DownloadBaseURL
		fresh, err := replica.GrantDownload(ctx, "dev-0", v.Assignment.Token)
		require.Nil(t, fresh, "a closed issuer must not mint a capability")
		require.Zero(t, reads.n)
		require.ErrorIs(t, err, errUpdateDeferred)
	})
	t.Run("deliver", func(t *testing.T) {
		err := api.PublishGrant(ctx, "dev-0", v.Assignment.Token, grant)
		require.Len(t, e.desired.sent, 2, "a closed issuer must not deliver an earlier grant")
		require.ErrorIs(t, err, errUpdateDeferred)
	})
}

func TestClaimsV20OTAFinishLostReplyPostgres(t *testing.T) {
	e, _, s := assignmentIssuerPG(t)
	ctx := e.ctx()
	ticket, err := s.begin(ctx, firstIssuer, issuerScope{TenantId: e.tenant})
	require.NoError(t, err)
	closeOTAIssuer(t, e, s)
	_ = s.finish(ctx, ticket) // The first reply is lost after the deletion commits.
	var pending int64
	require.NoError(t, e.mgr.DB(ctx).Model(&issuerWork{}).Count(&pending).Error)
	require.Zero(t, pending, "the first finish committed")
	require.NoError(t, s.finish(ctx, ticket), "replaying the original finish must report completion")
}

// A caller that goes away after the effect completed must not strand the ticket: the removal runs
// on its own context.
func TestClaimsV20OTASettleSurvivesCancelledCallerPostgres(t *testing.T) {
	e, api, _ := assignmentIssuerPG(t)
	ctx, cancel := context.WithCancel(e.ctx())
	started, err := api.runIssuerWork(ctx, issuerScope{TenantId: e.tenant}, func() error {
		cancel() // the caller disconnects as the effect returns
		return nil
	})
	require.NoError(t, err)
	require.True(t, started)
	var pending int64
	require.NoError(t, e.mgr.DB(e.ctx()).Model(&issuerWork{}).Count(&pending).Error)
	require.Zero(t, pending, "a completed effect leaves no ticket behind")
}

// A key that cannot be resolved has issued nothing, so it must not leave a ticket either.
func TestClaimsV20OTAMintWithoutKeyTakesNoTicketPostgres(t *testing.T) {
	e, api, _ := assignmentIssuerPG(t)
	ctx := e.ctx()
	api.Secrets = nil
	_, err := api.mintCapability(ctx, issuerScope{TenantId: e.tenant}, Capability{Tenant: e.tenant})
	require.Error(t, err)
	var pending int64
	require.NoError(t, e.mgr.DB(ctx).Model(&issuerWork{}).Count(&pending).Error)
	require.Zero(t, pending)
}

// A cancel that cannot be framed onto a device channel sent nothing, so it leaves no ticket.
func TestClaimsV20OTACancelWithoutChannelTakesNoTicketPostgres(t *testing.T) {
	e, api, _ := assignmentIssuerPG(t)
	ctx := e.ctx()
	api.Desired = nil
	err := api.publishCancel(ctx, UpdateAssignment{DeviceToken: "dev-0", Token: "assignment"}, "attempt", issuerScope{TenantId: e.tenant})
	require.Error(t, err)
	var pending int64
	require.NoError(t, e.mgr.DB(ctx).Model(&issuerWork{}).Count(&pending).Error)
	require.Zero(t, pending)
}

// vanishingDevice reports the device gone on every unit lookup, as a replacement between the
// grant of the work and the check inside its ticket would. The check inside the ticket is the
// only one, so its lookup is the first.
type vanishingDevice struct {
	DeviceLookup
	tenant string
}

func (d *vanishingDevice) DeviceUnitOf(_ context.Context, tenant, _ string) (DeviceFacts, bool, error) {
	return DeviceFacts{}, false, nil
}

// A publication the unit check refuses sent nothing, so it leaves no ticket.
func TestClaimsV20OTARefusedPublicationLeavesNoTicketPostgres(t *testing.T) {
	e, api, _ := assignmentIssuerPG(t)
	ctx := e.ctx()
	api.PhysicalUnits = true
	asg := UpdateAssignment{DeviceToken: "dev-0", Token: "assignment", UnitGeneration: sql.NullInt64{Valid: true},
		DeviceIncarnation: sql.NullInt64{Valid: true, Int64: 1}}
	api.Devices = &vanishingDevice{DeviceLookup: api.Devices, tenant: e.tenant}
	err := api.publishCancel(ctx, asg, "attempt", issuerScope{TenantId: e.tenant})
	require.ErrorIs(t, err, unitswap.ErrBlocked, "the check inside the ticket refused")
	var pending int64
	require.NoError(t, e.mgr.DB(ctx).Model(&issuerWork{}).Count(&pending).Error)
	require.Zero(t, pending, "a refused check settles the ticket it took")
}

func TestClaimsV20OTAEffectsDormantPostgres(t *testing.T) {
	e, _, s := assignmentIssuerPG(t)
	closeOTAIssuer(t, e, s)
	api, ctx := e.replica(), e.ctx()
	kp, err := secrets.NewInstanceKeyProvider(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	api.Secrets = secrets.NewStore(e.mgr.Database, kp)
	api.DownloadBaseURL = "https://updates.example.test"
	req := otaRequest(t, ctx, api, "dev-0", "fw-2")

	original := e.mgr.Database.Logger
	trace := rdbtest.NewStatementCounter("control_issuer")
	e.mgr.Database.Logger = trace
	t.Cleanup(func() { e.mgr.Database.Logger = original })
	var previous int64
	// Counts measured against 38088fbf4 with this fixture.
	count := func(effect string, want int64) {
		t.Helper()
		all, issuer := trace.Counts()
		require.Zero(t, issuer, effect)
		require.Equal(t, want, all-previous, effect)
		previous = all
	}

	decision, err := api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, decision.AssignmentToken)
	count("receipt and delivery", 25)
	views, err := api.CurrentUpdates(ctx, "dev-0")
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.NoError(t, api.PublishSyncAnswer(ctx, "dev-0", views))
	count("sync", 5)

	grant, err := api.GrantDownload(ctx, "dev-0", decision.AssignmentToken)
	require.NoError(t, err)
	count("grant with cold capability key", 9)
	require.NoError(t, api.PublishGrant(ctx, "dev-0", decision.AssignmentToken, grant))
	count("grant delivery", 0)
	require.Len(t, e.desired.sent, 3)
}
