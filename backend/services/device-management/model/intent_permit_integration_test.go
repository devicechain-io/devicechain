// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// actingPG is actingFixture over the real store, in a tenant of its own.
func actingPG(t *testing.T, n int) *actingEnv {
	t.Helper()
	openTheEngine(t)
	api := NewApi(newPostgresRdbManager(t))
	ctx, cancel := context.WithTimeout(attributeTestTenant(fmt.Sprintf("permit%d", time.Now().UnixNano())), 3*time.Minute)
	t.Cleanup(cancel)
	devs := []*Device{seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})}
	for i := 1; i < n; i++ {
		d, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: fmt.Sprintf("dev%d", i), DeviceTypeToken: "sensor"})
		require.NoError(t, err)
		devs = append(devs, d)
	}
	e := actingOn(t, &driveEnv{postEnv: &postEnv{api: api, ctx: ctx}, devs: devs})
	t.Cleanup(func() {
		ctx := context.WithoutCancel(ctx)
		var waves []string
		require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperation{}).Where("dispatch = ?", FleetDispatchRunning).Pluck("token", &waves).Error)
		for _, wave := range waves {
			_, err := api.AbortFleetOperation(ctx, wave, "test-cleanup")
			require.NoError(t, err)
		}
	})
	return e
}

// at runs step once, at the named point of the next post, in its own session.
func at(t *testing.T, stage string, step func()) {
	t.Helper()
	var once sync.Once
	fleetPostHook = func(s string, _ *gorm.DB) {
		if s == stage {
			once.Do(step)
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
}

func (e *actingEnv) postLine(op *FleetOperation, line uint) (FleetPostResult, error) {
	return e.api.PostFleetLine(e.ctx, op.ID, line, FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(20 * time.Second)})
}

func (e *actingEnv) requireUnwritten(t *testing.T, line uint, posting string) {
	t.Helper()
	db := e.api.RDB.DB(e.ctx)
	var row FleetOperationLine
	require.NoError(t, db.First(&row, line).Error)
	require.Equal(t, posting, row.Posting)
	var writes int64
	require.NoError(t, db.Model(&EntityAttribute{}).Where("attr_key = ? AND entity_id = ?", "k", row.TargetId.Int64).Count(&writes).Error)
	require.Zero(t, writes)
}

func requireStillWaiting[T any](t *testing.T, done <-chan T) {
	t.Helper()
	select {
	case v := <-done:
		t.Fatalf("it did not wait: %v", v)
	case <-time.After(time.Second):
	}
}

// Finding 1: a stop waits for the one line in flight, and no line after it is written, not even
// when another approval of the same intent is acting by then.
func TestAStopOrdersWithThePostOnPostgres(t *testing.T) {
	e := actingPG(t, 3)
	permit := e.start(t).Permit
	e.run(t, "")
	op, lines := e.operation(t), e.lines(t)
	closeOnly := func() error {
		return e.api.RDB.DB(e.ctx).Transaction(func(tx *gorm.DB) error {
			_, err := closeIntentPermits(tx, tx.Where("id = ?", permit.ID), IntentExecutionUserStop, "bob")
			return err
		})
	}
	stopped := make(chan error, 1)
	at(t, "claim", func() {
		go func() { stopped <- closeOnly() }()
		requireStillWaiting(t, stopped)
	})
	res, err := e.postLine(op, lines[0].ID)
	require.NoError(t, err)
	require.Equal(t, FleetPosted, res.Outcome, "it was in flight before the stop")
	require.NoError(t, <-stopped)

	res, err = e.postLine(op, lines[1].ID)
	require.NoError(t, err)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: IntentExecutionNotActive}, res)
	e.requireUnwritten(t, lines[1].ID, "SKIPPED")

	e.another("b")
	e.start(t)
	e.run(t, IntentWaveOpen)
	require.Equal(t, IntentExecutionActive, e.row(t).State)
	res, err = e.postLine(op, lines[2].ID)
	require.NoError(t, err)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: IntentExecutionNotActive}, res)
	e.requireUnwritten(t, lines[2].ID, "SKIPPED")
}

// Finding 1: a start or a post that waits for a stop's transaction sees the stop.
func TestAStartAndAPostThatWaitForAStopSeeItOnPostgres(t *testing.T) {
	e := actingPG(t, 1)
	permit := e.start(t).Permit
	stop := func(waiter func() error) error {
		tx := e.api.RDB.DB(e.ctx).Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		_, err := closeIntentPermits(tx, tx.Where("id = ?", permit.ID), IntentExecutionUserStop, "bob")
		require.NoError(t, err)
		done := make(chan error, 1)
		go func() { done <- waiter() }()
		requireStillWaiting(t, done)
		require.NoError(t, tx.Commit().Error)
		return <-done
	}
	require.NoError(t, e.create("late", permit))
	cleanupFleetTestOperation(t, e.api, e.ctx, "late")
	op := e.operation(t)
	err := stop(func() error {
		by := FleetApprover{Name: permit.StartedBy, Authorities: fleetStartAuthorities, Session: permit.StartedSession, permit: &permit}
		_, err := e.api.StartFleetOperation(e.ctx, op.Token, op.ContractDigest, by)
		return err
	})
	requireFleetCode(t, err, IntentExecutionNotActive)
	require.Equal(t, FleetDispatchReady, e.operation(t).Dispatch)
	_, err = e.api.AbortFleetOperation(e.ctx, op.Token, "")
	require.NoError(t, err)

	e.another("b")
	permit = e.start(t).Permit
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Model(&IntentPermit{}).Where("closed_at IS NOT NULL").Update("last_wave_at", nil).Error)
	e.run(t, "")
	op = e.operation(t)
	line := e.lines(t)[0].ID
	var res FleetPostResult
	require.NoError(t, stop(func() (err error) {
		res, err = e.postLine(op, line)
		return err
	}))
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: IntentExecutionNotActive}, res)
	e.requireUnwritten(t, line, "SKIPPED")
}

// Finding 5: the lease is judged by the database's clock when the line is marked posted. One that
// another session ended, or that ran out after the gate, writes nothing.
func TestALeaseThatEndsStopsThePostOnPostgres(t *testing.T) {
	e := actingPG(t, 2)
	permit := e.start(t).Permit
	e.run(t, "")
	op, lines := e.operation(t), e.lines(t)
	lease := func(until string) {
		require.NoError(t, e.api.RDB.DB(e.ctx).Model(&intentPermitRuntime{}).Where("id = ?", permit.ID).Update("lease_until", gorm.Expr(until)).Error)
	}
	at(t, "locked", func() { lease("clock_timestamp()") })
	res, err := e.postLine(op, lines[0].ID)
	require.NoError(t, err)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: intentPermitLapsed}, res)
	e.requireUnwritten(t, lines[0].ID, "SKIPPED")

	lease("clock_timestamp() + interval '1500 milliseconds'")
	at(t, "claim", func() { time.Sleep(1600 * time.Millisecond) })
	res, err = e.postLine(op, lines[1].ID)
	require.NoError(t, err)
	require.Equal(t, FleetPostLostRace, res.Outcome)
	e.requireUnwritten(t, lines[1].ID, FleetPostingPlanned)
}

// Finding 7: two intents that ask at the same time cannot both take the tenant's last wave of the day.
func TestTwoIntentsCannotBothTakeTheLastWaveOnPostgres(t *testing.T) {
	e := actingPG(t, 2)
	first := e.start(t).Permit
	db := e.api.RDB.DB(e.ctx)
	second := first
	second.ID, second.IntentToken, second.IntentId, second.ApprovalDigest = 0, "other", 8, "sha256:"+strings.Repeat("b", 64)
	require.NoError(t, db.Create(&second).Error)
	seedIntentWaves(t, e, intentWavesPerTenantDay-1)

	// Hold the admission lock until both wait for it, so each has looked before either creates.
	tenant := first.TenantId
	holder := db.Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	require.NoError(t, fleetLockAdmission(holder, tenant))
	done := make(chan error, 2)
	for i, p := range []IntentPermit{first, second} {
		go func() { done <- e.create(fmt.Sprintf("last-%d", i), p) }()
	}
	requireStillWaiting(t, done)
	require.NoError(t, holder.Commit().Error)
	errs := []error{<-done, <-done}
	i := slices.Index(errs, nil)
	require.GreaterOrEqual(t, i, 0, "%v", errs)
	requireFleetCode(t, errs[1-i], IntentWaveTenantLimit)
	var today int64
	require.NoError(t, db.Model(&FleetOperation{}).Where("driver_protocol = ?", int32(fleetProtocolIntent)).Count(&today).Error)
	require.EqualValues(t, ledger.TenantCreatesPerDay/2, today)
}

// Finding 7: so do two passes of one intent.
func TestTwoPassesOfOneIntentMakeOneWaveOnPostgres(t *testing.T) {
	e := actingPG(t, 1)
	permit := e.start(t).Permit
	codes := make(chan string, 6)
	for range cap(codes) {
		go func() {
			code, err := e.api.RunIntentWave(e.ctx, permit.ID, "")
			if err != nil {
				code = err.Error()
			}
			codes <- code
		}()
	}
	made := 0
	for range cap(codes) {
		if code := <-codes; code == "" {
			made++
		} else {
			require.Equal(t, IntentWaveOpen, code)
		}
	}
	require.Equal(t, 1, made)
}

// Finding 8: a post of the same device that another session committed after the gate counts.
func TestTheDailyLimitCountsAPostThatLandsFirstOnPostgres(t *testing.T) {
	e := actingPG(t, 1)
	permit := e.start(t).Permit
	e.run(t, "")
	op, line := e.operation(t), e.lines(t)[0]
	db := e.api.RDB.DB(e.ctx)
	posted := func(name string) {
		other := seedExpiryOperation(t, e.api, e.ctx, name, FleetDispatchAborted, time.Now())
		require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ?", other.ID).Updates(map[string]any{"posting": FleetPostingPosted,
			"target_id": line.TargetId, "target_key": line.TargetKey, "intent_permit_id": permit.ID, "posted_at": gorm.Expr("clock_timestamp() - interval '23 hours'")}).Error)
	}
	posted("one")
	at(t, "claim", func() { posted("two") }) // The spec allows two a day.
	res, err := e.postLine(op, line.ID)
	require.NoError(t, err)
	require.Equal(t, FleetPostLostRace, res.Outcome)
	e.requireUnwritten(t, line.ID, FleetPostingPlanned)
	fleetPostHook = nil
	res, err = e.postLine(op, line.ID)
	require.NoError(t, err)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: intentDailyLimit}, res)
}

// Finding 4: the database itself holds one permit per approval, for good, and one open one per intent.
func TestTheStoreAllowsOnePermitPerApprovalOnPostgres(t *testing.T) {
	e := actingPG(t, 1)
	permit := e.start(t).Permit
	db := e.api.RDB.DB(e.ctx)
	open := func(digest string) error {
		again := permit
		again.ID, again.ApprovalDigest = 0, digest
		return db.Create(&again).Error
	}
	require.True(t, rdb.IsUniqueViolation(open("sha256:"+strings.Repeat("b", 64))), "one open permit per intent")
	require.NoError(t, e.api.closeIntentPermitID(e.ctx, permit.ID, IntentExecutionUserStop))
	require.True(t, rdb.IsUniqueViolation(open(permit.ApprovalDigest)), "an approval is used once")
	require.NoError(t, open("sha256:"+strings.Repeat("b", 64)))
}
