// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type rolloutUnitLookup struct {
	*syncDevices
	generation atomic.Uint64
}

func (d *rolloutUnitLookup) DeviceUnitOf(ctx context.Context, tenant, token string) (DeviceFacts, bool, error) {
	facts, found, err := d.DeviceOf(ctx, tenant, token)
	facts.Unit = &unitswap.ResolvedUnit{Tenant: tenant, DeviceID: uint(facts.Incarnation), Generation: uint(d.generation.Load())}
	return facts, found, err
}

func (d *rolloutUnitLookup) DeviceUnitsOf(ctx context.Context, tenant string, tokens []string) (map[string]unitswap.ResolvedUnit, error) {
	units := make(map[string]unitswap.ResolvedUnit, len(tokens))
	for _, token := range tokens {
		if facts, found, err := d.DeviceUnitOf(ctx, tenant, token); err != nil {
			return nil, err
		} else if found {
			units[token] = *facts.Unit
		}
	}
	return units, nil
}

func TestPhysicalUnitClosePostgres(t *testing.T) {
	e := newPGRollouts(t, 2)
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	const token, id = "dev-0", 11
	e.devices.incarnations = map[string]uint64{e.tenant + "/dev-0": id, e.tenant + "/dev-1": 22}
	devices := &rolloutUnitLookup{syncDevices: e.devices}
	a, b, reports := e.replica(), e.replica(), e.replica()
	for _, api := range []*Api{a, b, reports} {
		api.Devices, api.PhysicalUnits = devices, true
		api.SetControlPolicySource(func(_ context.Context, tenant string) (cj.Policy, error) {
			return cj.Policy{TenantId: tenant, Requested: control.ModeInherit, Effective: control.ModeShadow}, nil
		})
	}
	binding := unitswap.Binding{Tenant: e.tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: id, Next: 7, Operation: "8b13afd7-547a-43fc-a814-fc4b6e66596c"}
	db := a.RDB.DB(ctx)
	probe := func(api *Api, generation uint, want UnitCloseResult) {
		t.Helper()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			got, err := api.CloseUnit(tx, id, generation)
			require.Equal(t, want, got)
			return err
		}))
	}
	probe(a, 0, UnitStillPending)
	e.groups.set(e.tenant, "fleet", token)
	e.start(t, a, "finished", 1)
	current := func() *UpdateAssignmentView {
		t.Helper()
		views, err := a.CurrentUpdates(ctx, token)
		require.NoError(t, err)
		require.Len(t, views, 1)
		return &views[0]
	}
	apply := func(rep ota.Report) {
		t.Helper()
		got, err := a.ApplyReport(ctx, token, rep)
		require.NoError(t, err)
		require.Equal(t, ota.VerdictApplied, got)
	}
	install := func(v *UpdateAssignmentView, finish bool) {
		t.Helper()
		for i, stage := range []ota.ReportStage{ota.StageReceived, ota.StageDownloading, ota.StageDownloaded, ota.StageVerified, ota.StageInstalling} {
			apply(progress(v, uint64(i+1), stage, "initial-boot"))
		}
		if finish {
			apply(running(v, 6, "installed-boot"))
		}
	}
	finished := current()
	install(finished, true)
	installed, err := a.InstalledComponents(ctx, token)
	require.NoError(t, err)
	require.Len(t, installed, 1)
	e.availableArtifact(t, "fw-3", "2.0.0", []byte("firmware three"))
	draft := func(name string) {
		t.Helper()
		_, err := a.CreateRollout(ctx, RolloutCreateRequest{Token: name, ArtifactToken: "fw-3", GroupToken: "fleet", MaxInFlight: 1})
		require.NoError(t, err)
	}
	draft("unresolved")
	_, err = a.StartRollout(ctx, "unresolved")
	require.NoError(t, err)
	unresolved := current()
	install(unresolved, false)
	state, err := a.tickOne(ctx, unresolved.Attempt.ID, time.Now().Add(24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, ota.StateUnknown, state)
	require.Equal(t, 1, e.progress(t, a, "unresolved").Unknown)
	e.groups.set(e.tenant, "fleet", "dev-1", token)
	draft("pending")
	_, err = a.StartRollout(ctx, "pending")
	require.NoError(t, err)
	require.Equal(t, 1, e.progress(t, a, "pending").Pending)
	e.groups.set(e.tenant, "fleet", token)
	draft("stepping")
	stepEntered, finishStep := make(chan struct{}), make(chan struct{})
	resumeStep := sync.OnceFunc(func() { close(finishStep) })
	defer resumeStep()
	a.beforeDispatch = func() { close(stepEntered); <-finishStep }
	stepped := make(chan error, 1)
	go func() {
		_, err := a.StartRollout(ctx, "stepping")
		stepped <- err
	}()
	select {
	case <-stepEntered:
	case err := <-stepped:
		t.Fatalf("rollout did not reach dispatch: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	reportEntered, finishReport := make(chan struct{}), make(chan struct{})
	resumeReport := sync.OnceFunc(func() { close(finishReport) })
	defer resumeReport()
	reports.beforeSave = func(UpdateAttempt) { close(reportEntered); <-finishReport }
	reported := make(chan error, 1)
	verdict := make(chan ota.Verdict, 1)
	go func() {
		v, err := reports.ApplyReport(ctx, token, running(unresolved, 6, "late-boot"))
		verdict <- v
		reported <- err
	}()
	select {
	case <-reportEntered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	closed := make(chan UnitCloseResult, 2)
	owner := func(api *Api) unitswap.Owner {
		return unitswap.Owner{Store: api.RDB, CloseWork: func(tx *gorm.DB, key unitswap.Binding) error {
			result, err := api.CloseUnit(tx, key.DeviceID, key.Expected)
			closed <- result
			return err
		}}
	}
	done := make(chan error, 2)
	for _, api := range []*Api{a, b} {
		go func() { _, err := owner(api).Close(ctx, binding); done <- err }()
	}
	waiting := false
	require.Eventually(t, func() bool {
		return db.Raw(`SELECT count(DISTINCT waiter.pid) >= 2 AND coalesce(bool_or(blocker.state = 'idle in transaction'), false)
			FROM pg_stat_activity waiter JOIN pg_stat_activity blocker ON blocker.pid = ANY(pg_blocking_pids(waiter.pid))
			WHERE waiter.query LIKE '%unit_admission_gates%'`).Scan(&waiting).Error == nil && waiting
	}, 5*time.Second, 20*time.Millisecond, "the outgoing unit must stay gated through the rollout step")
	resumeStep()
	require.NoError(t, <-stepped)
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	require.Equal(t, UnitClosed, <-closed)
	require.Empty(t, closed, "the second owner replay ran the close again")
	probe(b, 0, UnitAlreadyClosed)
	resumeReport()
	require.NoError(t, <-reported)
	require.Equal(t, VerdictUnknownAssignment, <-verdict)

	f, err := a.AssignmentByToken(ctx, finished.Assignment.Token)
	require.NoError(t, err)
	require.True(t, f.Assignment.SupersededAt.Valid)
	require.Equal(t, ota.StateUpdated, ota.State(f.Attempt.State))
	require.Empty(t, f.Attempt.FailureCode)
	u, err := a.AssignmentByToken(ctx, unresolved.Assignment.Token)
	require.NoError(t, err)
	require.True(t, u.Assignment.SupersededAt.Valid)
	require.Equal(t, ota.StateUnknown, ota.State(u.Attempt.State))
	require.Equal(t, CodeDeviceReplaced, u.Attempt.FailureCode)
	require.True(t, u.Attempt.FailurePlatform)
	// A closed attempt can no longer be cancelled, abandoned or timed out.
	_, err = a.CancelUpdate(ctx, unresolved.Assignment.Token)
	requireRefusal(t, err, CodeAttemptTerminal)
	_, err = a.AbandonUnknown(ctx, unresolved.Assignment.Token, "operator checked")
	requireRefusal(t, err, CodeAttemptTerminal)
	state, err = a.tickOne(ctx, unresolved.Attempt.ID, time.Now().Add(48*time.Hour))
	require.NoError(t, err)
	require.Empty(t, state)
	require.Equal(t, RolloutProgress{Total: 1, Succeeded: 1}, e.progress(t, a, "finished"))
	for _, rollout := range []string{"unresolved", "stepping"} {
		require.Equal(t, RolloutProgress{Total: 1, Skipped: 1}, e.progress(t, a, rollout))
	}
	require.Equal(t, RolloutProgress{Total: 2, InFlight: 1, Skipped: 1}, e.progress(t, a, "pending"))
	installed, err = a.InstalledComponents(ctx, token)
	require.NoError(t, err)
	require.Empty(t, installed)

	_, err = owner(a).Release(ctx, binding, 7)
	require.NoError(t, err)
	devices.generation.Store(7)
	oldTargets, err := a.RolloutTargets(ctx, "finished", RolloutTargetCriteria{Pagination: paginationAll()})
	require.NoError(t, err)
	live, _, _ := devices.DeviceUnitOf(ctx, e.tenant, token)
	code, _, _ := rolloutTargetIdentity(oldTargets.Results[0].Target, live, f.Assignment.SupersededAt)
	require.Equal(t, CodeDeviceReplaced, code)
	oldFacts := DeviceFacts{Incarnation: id, Unit: &unitswap.ResolvedUnit{Tenant: e.tenant, DeviceID: id}}
	require.ErrorIs(t, a.recordDeviceInstalled(ctx, token, oldFacts, "firmware", "from-a", "", time.Now(), InstalledSourceUpdated), unitswap.ErrBlocked)
	got, err := a.ApplyReport(WithReportUnit(ctx, 0), token, ota.Report{Kind: ota.KindInventory, Component: "firmware", Running: &ota.Running{Version: "from-a"}})
	require.NoError(t, err)
	require.Equal(t, VerdictStaleIncarnation, got)
	e.start(t, b, "successor", 1)
	successor := current()
	require.EqualValues(t, 7, successor.Assignment.UnitGeneration.Int64)
	require.NotEqual(t, finished.Assignment.ID, successor.Assignment.ID)
	install(successor, true)
	probe(b, 0, UnitAlreadyClosed)
	require.Equal(t, RolloutProgress{Total: 1, Succeeded: 1}, e.progress(t, a, "successor"))
	installed, err = a.InstalledComponents(ctx, token)
	require.NoError(t, err)
	require.Len(t, installed, 1)
	require.Equal(t, successor.Artifact.Version, installed[0].Version)
}

// CloseUnit accepts only a gate its own closure has just closed: the gate is closed, still
// unreleased, waiting on this outgoing generation and holding the incoming one. A gate that a
// different closure reserved, that was released, or that was never closed is somebody else's
// replacement and is reported as already closed, with nothing closed here.
func TestPhysicalUnitCloseRefusesAnotherClosurePostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	api := e.replica()
	api.PhysicalUnits = true
	db := api.RDB.DB(ctx)
	now := time.Now()
	for _, c := range []struct {
		name string
		id   uint
		gate unitswap.Gate
		want UnitCloseResult
	}{
		{"its own closure", 31, unitswap.Gate{Generation: 7, Expected: 2, ClosedAt: &now}, UnitClosed},
		{"another closure expected a different generation", 32, unitswap.Gate{Generation: 7, Expected: 3, ClosedAt: &now}, UnitAlreadyClosed},
		{"its own closure, released", 33, unitswap.Gate{Generation: 7, Expected: 2, ClosedAt: &now, ReleasedAt: &now}, UnitAlreadyClosed},
		{"never closed, already advanced", 34, unitswap.Gate{Generation: 7, Expected: 2}, UnitAlreadyClosed},
		{"not advanced", 35, unitswap.Gate{Generation: 2, Expected: 2, ClosedAt: &now}, UnitStillPending},
	} {
		c.gate.TenantId, c.gate.DeviceID = e.tenant, c.id
		require.NoError(t, db.Create(&c.gate).Error, c.name)
		// The closure's work is observable: it clears the installed projection of the unit.
		require.NoError(t, db.Create(&DeviceInstalledComponent{TenantId: e.tenant, DeviceToken: "dev-x", DeviceIncarnation: int64(c.id),
			Component: "app", Version: "1", ObservedAt: now, Source: "INVENTORY"}).Error, c.name)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			got, err := api.CloseUnit(tx, c.id, 2)
			require.Equal(t, c.want, got, c.name)
			return err
		}), c.name)
		var left int64
		require.NoError(t, db.Model(&DeviceInstalledComponent{}).Where("device_incarnation = ?", c.id).Count(&left).Error)
		if c.want == UnitClosed {
			require.Zero(t, left, "%s closes the unit's work", c.name)
		} else {
			require.EqualValues(t, 1, left, "%s must close nothing", c.name)
		}
	}
}

// An update opened before units were stamped has a NULL generation and belongs to the original
// unit. With the mode on it is told to the device on generation 0 and to no replacement, and the
// closure of that unit ends it.
func TestPhysicalUnitLegacyAssignmentSyncsAndClosesPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	const token, id = "dev-0", 11
	e.devices.incarnations = map[string]uint64{e.tenant + "/dev-0": id}
	devices := &rolloutUnitLookup{syncDevices: e.devices}
	api := e.replica()
	api.Devices = devices
	api.SetControlPolicySource(func(_ context.Context, tenant string) (cj.Policy, error) {
		return cj.Policy{TenantId: tenant, Requested: control.ModeInherit, Effective: control.ModeShadow}, nil
	})
	e.groups.set(e.tenant, "fleet", token)
	e.start(t, api, "legacy", 1) // the mode is off: the assignment is written with no generation
	var row UpdateAssignment
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", token).Take(&row).Error)
	require.False(t, row.UnitGeneration.Valid, "written before units were stamped")
	api.PhysicalUnits = true
	sync := func(generation uint) int {
		t.Helper()
		devices.generation.Store(uint64(generation))
		views, err := api.CurrentUpdates(ctx, token)
		require.NoError(t, err)
		return len(views)
	}
	require.Equal(t, 1, sync(0), "told to the device on its original unit")
	require.Equal(t, 0, sync(7), "never told to a replacement unit")

	now := time.Now()
	require.NoError(t, api.RDB.DB(ctx).Create(&unitswap.Gate{TenantId: e.tenant, DeviceID: id, Generation: 7, Expected: 0, ClosedAt: &now}).Error)
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		got, err := api.CloseUnit(tx, id, 0)
		require.Equal(t, UnitClosed, got)
		return err
	}))
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", token).Take(&row).Error)
	require.True(t, row.SupersededAt.Valid, "the closure retired the legacy assignment")
	var att UpdateAttempt
	require.NoError(t, api.RDB.DB(ctx).Where("assignment_id = ?", row.ID).Take(&att).Error)
	require.Equal(t, CodeDeviceReplaced, att.FailureCode)
}
