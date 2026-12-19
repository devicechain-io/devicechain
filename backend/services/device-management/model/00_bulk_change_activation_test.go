// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise real registration, heartbeat, inventory, raise and reader. Only
// PostgreSQL implements Inspect, so feed its database-time snapshot below.
func activateSnapshotFixture(t *testing.T, api *Api) (rolloutfence.Inspection, rolloutfence.Process) {
	t.Helper()
	ctx := t.Context()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Exec(`CREATE TABLE rollout_protocol_floors (
instance TEXT, area TEXT, level INTEGER, PRIMARY KEY(instance,area))`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE rollout_protocol_advertisements (
instance TEXT, area TEXT, pod_uid TEXT, pod_name TEXT, incarnation TEXT, image_digest TEXT,
level INTEGER, last_seen INTEGER, PRIMARY KEY(instance,area,pod_uid,incarnation))`).Error)
	p := rolloutfence.Process{Area: snapshotWriter, PodUID: "uid", PodName: "writer", Incarnation: "container",
		ImageDigest: "sha256:" + strings.Repeat("a", 64), State: rolloutfence.Running}
	observe := func(_ context.Context, _ string, areas []string, _ []rolloutfence.Evidence) ([]rolloutfence.Process, error) {
		require.Equal(t, []string{"device-management"}, areas)
		pod := p
		pod.Area = "device-management"
		return []rolloutfence.Process{pod}, nil
	}
	a, err := newFleetSnapshotActivation(db, "instance", time.Minute, observe)
	require.NoError(t, err)
	api.fleetSnapshots = a
	verify := func(context.Context, string) (rolloutfence.Identity, error) {
		return rolloutfence.Identity{Instance: "instance", Process: p}, nil
	}
	registrar, err := rolloutfence.NewRegistrar(a.ledger, verify, verify, rolloutfence.Manifest{snapshotWriter: {p.ImageDigest: 1}})
	require.NoError(t, err)
	require.ErrorIs(t, a.raise(ctx), rolloutfence.ErrBlocked)
	require.NoError(t, registrar.Register(ctx, "startup"))
	require.NoError(t, registrar.Heartbeat(ctx, "projected"))
	require.NoError(t, a.reader.Refresh(ctx))
	require.NoError(t, a.raise(ctx))
	in := rolloutfence.Inspection{Status: rolloutfence.Status{Floors: snapshotRequirements()}, AsOfMillis: 100000,
		Evidence: []rolloutfence.Evidence{{Area: p.Area, PodUID: p.PodUID, PodName: p.PodName, Incarnation: p.Incarnation,
			ImageDigest: p.ImageDigest, Level: 1, LastSeenMillis: 99000}}}
	a.publish(time.Now(), in, []rolloutfence.Process{p})
	require.False(t, api.snapshotActivated(), "reader has not observed the commit")
	require.NoError(t, a.reader.Refresh(ctx))
	require.True(t, api.snapshotActivated())
	return in, p
}

func TestSnapshotLongExactnessAndSealedReplay(t *testing.T) {
	for _, field := range []string{"configSet", "snapshotKeys"} {
		t.Run(field, func(t *testing.T) {
			armed(t)
			f := newSnapshotCopyFixture(t, 1)
			activateSnapshotFixture(t, f.api)
			create := func(value string) (*FleetOperation, error) {
				req := *f.req
				key := FleetConfigSetIntent{Key: "count", ValueType: "LONG", Value: &value}
				var keys []FleetConfigSetIntent
				if field == "snapshotKeys" {
					keys = []FleetConfigSetIntent{*req.ConfigSet, key}
					req.ConfigSet = nil
				} else {
					req.ConfigSet = &key
				}
				return f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, &req, keys, nil, "creator")
			}
			for raw := range inexactLongs {
				_, err := create(raw)
				requireFleetCode(t, err, FleetCodeInvalidRequest)
				require.ErrorContains(t, err, "exact signed 64-bit integer")
				require.Nil(t, f.op(), "rejection must leave the token free")
			}
			// Seal the canonical bytes an older writer stored for this spelling.
			const raw = "9007199254740993.0"
			op, err := create(inexactLongs[raw])
			require.NoError(t, err)
			replay, err := create(raw)
			require.NoError(t, err)
			require.Equal(t, op.ID, replay.ID)
			require.Equal(t, op.ContractDigest, replay.ContractDigest)
			_, err = create("9007199254740993")
			requireFleetCode(t, err, FleetCodeConflict)
		})
	}
}

func TestExplicitCreateAfterSnapshotOptOut(t *testing.T) {
	armed(t)
	for _, state := range []string{FleetDispatchPlanning, FleetDispatchReady} {
		t.Run(state, func(t *testing.T) {
			api, ctx := admissionFixture(t)
			db := api.RDB.DB(ctx)
			// Leave one ordinary slot. A snapshot reservation or a sealed
			// PLANNED line would consume it under shared accounting.
			for i, n := range []int32{ledger.MaxLinesPerOperation, ledger.TenantUnpostedLines - ledger.MaxLinesPerOperation - 1} {
				op := FleetOperation{Token: fmt.Sprint(i), Dispatch: FleetDispatchPlanning,
					DriverProtocol: 1, TargetKind: fleetTargetKindDeviceList, TargetCount: n}
				require.NoError(t, db.Create(&op).Error)
			}
			snap := FleetOperation{Token: "snapshot", Kind: FleetKindConfigSet, Dispatch: state,
				DriverProtocol: 2, TargetKind: fleetTargetKindSnapshot, TargetCount: 1,
				SnapshotId: sql.NullInt64{Int64: 1, Valid: true}}
			require.NoError(t, db.Create(&snap).Error)
			if state == FleetDispatchReady {
				require.NoError(t, db.Create(&FleetOperationLine{OperationId: int64(snap.ID), Ordinal: 1, Posting: FleetPostingPlanned}).Error)
			}

			api.EnableSnapshotScalePreview("self", nil)
			_, err := api.CreateFleetOperation(ctx, setReq("list", "d1"), "creator")
			requireAdmissionQuota(t, err, "tenant.unpostedLines") // Even while waiting for the census.
			off := NewApi(api.RDB)
			readyOp(t, off, ctx, "list", FleetSafetyRequest{}, "d1")
			_, err = off.CreateFleetOperation(ctx, setReq("overflow", "d1"), "creator")
			requireAdmissionQuota(t, err, "tenant.unpostedLines")
		})
	}
}

// Snapshot headers also leave the tenant's unstarted and create-rate counts on an
// opted-out replica: a full set of parked snapshot reservations, all created in the
// last hour, refuses a list create where snapshots share budgets and admits it here.
func TestExplicitCreateAfterSnapshotOptOutIgnoresSnapshotHeaders(t *testing.T) {
	armed(t)
	api, ctx := admissionFixture(t)
	db := api.RDB.DB(ctx)
	for i := range ledger.TenantUnstartedOperations {
		require.NoError(t, db.Create(&FleetOperation{Token: fmt.Sprint("snapshot", i), Kind: FleetKindConfigSet,
			Dispatch: FleetDispatchPlanning, DriverProtocol: 2, TargetKind: fleetTargetKindSnapshot, TargetCount: 1,
			SnapshotId: sql.NullInt64{Int64: 1, Valid: true}}).Error)
	}
	api.EnableSnapshotScalePreview("self", nil)
	_, err := api.CreateFleetOperation(ctx, setReq("list", "d1"), "creator")
	requireAdmissionQuota(t, err, "tenant.unstartedOperations")
	readyOp(t, NewApi(api.RDB), ctx, "list", FleetSafetyRequest{}, "d1")
}

// The instance ceilings are physical, so an opted-out replica still counts
// snapshot work against them even though the tenant's ordinary budget does not.
func TestExplicitCreateAfterSnapshotOptOutKeepsInstanceCeilings(t *testing.T) {
	armed(t)
	api, ctx := admissionFixture(t)
	db := api.RDB.DB(ctx)
	snap := FleetOperation{Token: "snapshot", Kind: FleetKindConfigSet, Dispatch: FleetDispatchPlanning,
		DriverProtocol: 2, TargetKind: fleetTargetKindSnapshot, TargetCount: ledger.InstanceUnpostedLines,
		SnapshotId: sql.NullInt64{Int64: 1, Valid: true}}
	require.NoError(t, db.Create(&snap).Error)
	_, err := api.CreateFleetOperation(ctx, setReq("list", "d1"), "creator")
	requireAdmissionQuota(t, err, "instance.unpostedLines")
	// The control: without the snapshot reservation the same create is admitted.
	require.NoError(t, db.Delete(&snap).Error)
	readyOp(t, api, ctx, "list", FleetSafetyRequest{}, "d1")
}

// An interrupted copy reserved by an earlier writer resumes under the request it
// was admitted with, even a LONG spelling a new reservation would now refuse.
func TestSnapshotInterruptedCopyResumesItsOwnRequest(t *testing.T) {
	armed(t)
	f := newSnapshotCopyFixture(t, 1)
	activateSnapshotFixture(t, f.api)
	const raw = "9007199254740993.0"
	value := raw
	keys := []FleetConfigSetIntent{{Key: "count", ValueType: "LONG", Value: &value}}
	input := *f.req
	input.ConfigSet = nil
	patch := &fleetSnapshotPatch{V: ledger.SnapshotPlanContractVersion, Keys: keys}
	// What a pre-fix writer did: plan without the exactness check, and stop mid-copy.
	_, err := f.api.planSnapshot(f.ctx, f.api.snapshotActivated, f.snap.ID, &input, "creator", patch,
		fleetSnapshotPlanHooks{beforeCommit: func(*gorm.DB) error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	reserved := f.op()
	require.NotNil(t, reserved)
	require.Equal(t, FleetDispatchPlanning, reserved.Dispatch)

	req := *f.req
	req.ConfigSet = &FleetConfigSetIntent{Key: "count", ValueType: "LONG", Value: &value}
	op, err := f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, &req, nil, nil, "creator")
	require.NoError(t, err)
	require.Equal(t, reserved.ID, op.ID)
	require.Equal(t, FleetDispatchReady, op.Dispatch)
}

func TestSnapshotWriterConvergence(t *testing.T) {
	api := new(Api)
	require.False(t, api.SnapshotCapabilities().StartActivated)
	in, p := activateSnapshotFixture(t, api)
	a := api.fleetSnapshots
	for _, test := range []string{"empty", "missing", "old", "mixed", "changed", "restart", "stale", "future", "expired", "pending", "floor", "unobserved"} {
		t.Run(test, func(t *testing.T) {
			a.publish(time.Now(), in, []rolloutfence.Process{p})
			c := api.SnapshotCapabilities()
			require.True(t, c.CanStart(FleetKindConfigSet))
			require.EqualValues(t, 100000, c.MaxTargets)
			bad := in
			bad.Evidence = append([]rolloutfence.Evidence(nil), in.Evidence...)
			ad := &bad.Evidence[0]
			writers := []rolloutfence.Process{p}
			start := time.Now()
			switch test {
			case "empty":
				writers, bad.Evidence = nil, nil
			case "missing":
				bad.Evidence = nil
			case "old":
				ad.Level = 0
			case "mixed":
				old := p
				old.PodUID = "v116"
				writers = append(writers, old)
			case "changed":
				ad.ImageDigest = "sha256:" + strings.Repeat("b", 64)
			case "restart":
				writers[0].Incarnation = "replacement"
			case "stale":
				ad.LastSeenMillis -= 60000
			case "future":
				ad.LastSeenMillis = in.AsOfMillis + 1
			case "expired":
				start = start.Add(-59 * time.Second)
			case "pending":
				bad.Pending = map[string]rolloutfence.PendingRaise{snapshotWriter: {Epoch: 2}}
			case "floor":
				bad.Floors = map[string]int64{"device-management": 2}
			case "unobserved":
				extra := *ad
				extra.PodUID = "gone"
				bad.Evidence = append(bad.Evidence, extra)
			}
			a.publish(start, bad, writers)
			require.False(t, api.SnapshotCapabilities().StartActivated)
		})
	}
}

func TestSnapshotParticipantPublishesAndWithdraws(t *testing.T) {
	api := new(Api)
	in, p := activateSnapshotFixture(t, api)
	a := api.fleetSnapshots
	a.until.Store(nil)
	// SQLite lacks Inspect's PostgreSQL snapshot. Substitute only that read.
	a.inspect = func(ctx context.Context, areas []string, observe rolloutfence.Observe) (rolloutfence.Inspection, error) {
		_, err := observe(ctx, "instance", areas, in.Evidence)
		return in, err
	}
	verify := func(context.Context, string) (rolloutfence.Identity, error) {
		return rolloutfence.Identity{Instance: "instance", Process: p}, nil
	}
	registrar, err := rolloutfence.NewRegistrar(a.ledger, verify, verify, rolloutfence.Manifest{snapshotWriter: {p.ImageDigest: 1}})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	calls := 0
	err = a.run(ctx, registrar, "startup", func() string {
		calls++
		if calls == 1 {
			return "projected"
		}
		require.True(t, api.snapshotActivated())
		return "" // heartbeat failure
	}, 100*time.Millisecond, func(error) {
		require.False(t, api.snapshotActivated())
		cancel()
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 2, calls)
	require.False(t, api.snapshotActivated())
}

func TestSnapshotCreateSealedReplay(t *testing.T) {
	armed(t)
	f := newSnapshotCopyFixture(t, 2)
	activateSnapshotFixture(t, f.api)
	create := func(token string) (*FleetOperation, error) {
		return f.api.CreateFleetSnapshotOperation(f.ctx, &token, f.req, nil, nil, "creator")
	}
	op, err := create(f.snap.Token)
	require.NoError(t, err)
	installWaveRecount(t, f)
	replay := func(state string) {
		t.Helper()
		got, err := create(f.snap.Token)
		require.NoError(t, err)
		require.Equal(t, op.ID, got.ID)
		require.Equal(t, op.ContractDigest, got.ContractDigest)
		require.Equal(t, state, got.Dispatch)
	}
	require.NoError(t, f.api.expireFleetTargetSnapshot(f.ctx, f.snap.ID))
	require.NoError(t, f.api.purgeFleetTargetSnapshot(f.ctx, f.snap.ID))
	replay(FleetDispatchReady)
	_, err = f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	replay(FleetDispatchRunning)
	replacement := f.snap
	replacement.ID = 0
	require.NoError(t, f.db.Create(&replacement).Error)
	require.NotEqual(t, f.snap.ID, replacement.ID)
	f.api.FleetCeiling = nil
	replay(FleetDispatchRunning)
	_, err = create("different")
	requireFleetCode(t, err, FleetCodeConflict)
	f.req.ConfigSet.Key = "different"
	_, err = create(f.snap.Token)
	requireFleetCode(t, err, FleetCodeConflict)
}

func TestSnapshotCopyWithdrawal(t *testing.T) {
	f := newSnapshotCopyFixture(t, 2)
	activateSnapshotFixture(t, f.api)
	a := f.api.fleetSnapshots
	until := time.Now().Add(5 * time.Second)
	a.until.Store(&until)
	_, err := f.api.planSnapshot(f.ctx, f.api.snapshotActivated, f.snap.ID, f.req, "creator", nil,
		fleetSnapshotPlanHooks{beforeCommit: func(tx *gorm.DB) error {
			deadline, ok := tx.Statement.Context.Deadline()
			require.True(t, ok)
			require.False(t, deadline.After(until))
			a.until.Store(nil)
			return nil
		}})
	require.ErrorIs(t, err, errSnapshotInactive)
	require.Empty(t, f.lines(f.op()))
}

// Convergence lost while the reservation is inside its transaction, after the admission
// locks and the activation check under them have passed (here: at the header INSERT),
// still leaves no header and no runtime row. Only the check before commit can catch this.
func TestSnapshotReservationWithdrawnInsideItsTransaction(t *testing.T) {
	armed(t)
	f := newSnapshotCopyFixture(t, 2)
	in, p := activateSnapshotFixture(t, f.api)
	a := f.api.fleetSnapshots
	withdrawn := false
	require.NoError(t, f.db.Callback().Create().Before("gorm:create").Register("test:withdraw", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*FleetOperation); ok && !withdrawn {
			withdrawn = true
			a.publish(time.Now(), in, nil)
		}
	}))
	t.Cleanup(func() { _ = f.db.Callback().Create().Remove("test:withdraw") })
	_, err := f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	require.True(t, withdrawn, "the reservation reached its header INSERT")
	require.ErrorIs(t, err, errSnapshotInactive)
	require.Nil(t, f.op())
	var runtime int64
	require.NoError(t, f.db.Model(&FleetOperationRuntime{}).Count(&runtime).Error)
	require.Zero(t, runtime)
	// The same request succeeds once convergence is back.
	a.publish(time.Now(), in, []rolloutfence.Process{p})
	op, err := f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	require.NoError(t, err)
	require.NotNil(t, op)
}

func TestSnapshotInterruptedUpgrade(t *testing.T) {
	armed(t)
	f := newSnapshotCopyFixture(t, 3)
	api := f.api
	create := func() (*FleetOperation, error) {
		return api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	}
	_, err := create()
	require.ErrorIs(t, err, errSnapshotInactive)
	require.Nil(t, f.op())
	in, p := activateSnapshotFixture(t, api)
	a := api.fleetSnapshots
	restore := func() { a.publish(time.Now(), in, []rolloutfence.Process{p}) }
	interrupt := func() { a.publish(time.Now(), in, nil) }

	_, err = api.planSnapshot(f.ctx, api.snapshotActivated, f.snap.ID, f.req, "creator", nil, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	legacy := f.op()
	requireFleetCode(t, api.fleetControlRefusal(legacy, fleetEventStart), FleetCodeNewerThanServer)
	requireFleetCode(t, api.fleetControlRefusal(legacy, fleetEventResume), FleetCodeNewerThanServer)
	requireFleetCode(t, api.fleetControlRefusal(legacy, fleetEventAbort), FleetCodeNewerThanServer)
	// Losing evidence while waiting for admission cannot leave a reservation.
	f.req.Token = "v2"
	interrupt()
	_, err = api.planSnapshot(f.ctx, api.snapshotActivated, f.snap.ID, f.req, "creator", nil, fleetSnapshotPlanHooks{})
	require.ErrorIs(t, err, errSnapshotInactive)
	require.Nil(t, f.op())
	restore()
	op, err := create()
	require.NoError(t, err)
	require.EqualValues(t, 2, op.ContractVersion)
	installWaveRecount(t, f)
	var due int64
	require.NoError(t, fleetRetentionProtocol(f.db.Model(&FleetOperation{})).Count(&due).Error)
	require.Zero(t, due)
	after := op.ExpiresAt.Time.Add(time.Second)
	list := &FleetOperation{Token: "due-list", Kind: FleetKindConfigSet, DriverProtocol: 1,
		TargetKind: fleetTargetKindDeviceList, Dispatch: FleetDispatchReady, ExpiresAt: op.ExpiresAt}
	require.NoError(t, f.db.Create(list).Error)
	var ordinary, planned []uint
	require.NoError(t, fleetExpiryCandidates(f.db.Model(&FleetOperation{}), after).Pluck("id", &ordinary).Error)
	require.Equal(t, []uint{list.ID}, ordinary)
	require.NoError(t, fleetSnapshotPlanExpiryCandidates(f.db.Model(&FleetOperation{}), after).Pluck("id", &planned).Error)
	require.ElementsMatch(t, []uint{legacy.ID, op.ID}, planned)
	requireFleetCode(t, api.fleetControlRefusal(op, fleetEventExpire), FleetCodeNewerThanServer)
	reviews := 0
	require.NoError(t, f.db.Callback().Query().Before("gorm:query").Register("test:reviews", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*FleetOperationContract); ok {
			reviews++
		}
	}))
	_, err = api.StartFleetOperation(f.ctx, op.Token, "forged", alice)
	require.Zero(t, reviews)
	requireFleetCode(t, err, FleetCodeContractDigestMismatch)
	interrupt()
	_, err = api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	require.Equal(t, FleetDispatchReady, f.op().Dispatch)
	restore()
	op, err = api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	require.Positive(t, reviews)
	require.True(t, api.fleetCanPost(op))
	line := f.lines(op)[0]
	lease := FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(time.Minute)}
	interrupt()
	post, err := api.PostFleetLine(f.ctx, op.ID, line.ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, post.Outcome)
	refusal, err := api.recordFleetRefusal(f.ctx, op.TenantId, op.ID, line.ID, lease, fleetDecision{posting: "REFUSED"})
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, refusal.Outcome)
	require.Equal(t, FleetPostingPlanned, f.lines(op)[0].Posting)
	_, err = api.PauseFleetOperation(f.ctx, op.Token, alice.Name)
	require.NoError(t, err)
	_, err = api.ResumeFleetOperation(f.ctx, op.Token, op.ContractDigest, nil, alice)
	requireFleetCode(t, err, FleetCodeNotActivated)
	require.Equal(t, FleetDispatchPaused, f.op().Dispatch)
	_, err = api.PreviewFleetOperationResume(f.ctx, op.Token, nil)
	requireFleetCode(t, err, FleetCodeNotActivated)
	version := op.ContractVersion
	require.NoError(t, f.db.Model(op).Update("contract_version", version+1).Error)
	_, err = api.PreviewFleetOperationResume(f.ctx, op.Token, nil)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	_, err = api.ResumeFleetOperation(f.ctx, op.Token, op.ContractDigest, nil, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	require.NoError(t, f.db.Model(op).Update("contract_version", version).Error)
	restore()
	_, err = api.PreviewFleetOperationResume(f.ctx, op.Token, nil)
	require.NoError(t, err)
	withdrawn := false
	require.NoError(t, f.db.Callback().Query().After("gorm:query").Register("test:withdraw-during-resume", func(tx *gorm.DB) {
		if _, locked := tx.Statement.Clauses["FOR"]; locked && !withdrawn {
			withdrawn = true
			interrupt()
		}
	}))
	t.Cleanup(func() { _ = f.db.Callback().Query().Remove("test:withdraw-during-resume") })
	_, err = api.ResumeFleetOperation(f.ctx, op.Token, op.ContractDigest, nil, alice)
	require.True(t, withdrawn, "resume reached the locked operation read")
	requireFleetCode(t, err, FleetCodeNotActivated)
	require.Equal(t, FleetDispatchPaused, f.op().Dispatch)
	restore()
	_, err = api.ResumeFleetOperation(f.ctx, op.Token, op.ContractDigest, nil, alice)
	require.NoError(t, err)
	interrupt()
	_, err = api.AbortFleetOperation(f.ctx, op.Token, alice.Name)
	require.NoError(t, err)
	require.NoError(t, api.RetainFleetOperations(f.ctx, time.Now()))
	require.True(t, f.op().LinesPurgedAt.Valid)
	require.NotEmpty(t, f.lines(legacy))
}
