// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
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

// A stop waits for the one line in flight, and no line after it is written, not even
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

// A start or a post that waits for a stop's transaction sees the stop.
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

// The lease is judged by the database's clock when the line is marked posted. One that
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

// Two intents that ask at the same time cannot both take the tenant's last wave of the day.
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

// So do two passes of one intent.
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

// A post of the same device that another session committed after the gate counts.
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

// The database itself holds one permit per approval, for good, and one open one per intent.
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

// A person's abort that lands between a pass reading the last wave and cleaning it up is the end of the
// permit: that pass makes no other wave, and the aborted one stays the last.
func TestAnAbortThatRacesTheCleanupStopsTheIntentOnPostgres(t *testing.T) {
	e := actingPG(t, 1)
	permit := e.start(t).Permit
	require.NoError(t, e.create("lost", permit))
	cleanupFleetTestOperation(t, e.api, e.ctx, "lost")
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Model(&IntentPermit{ID: permit.ID}).Update("last_wave_at", gorm.Expr("clock_timestamp() - interval '1 hour'")).Error)

	const hook = "test:read-last-wave"
	var raced atomic.Bool // not a sync.Once: the abort reads the same row through this callback
	callbacks := e.api.RDB.Database.Callback().Query()
	require.NoError(t, callbacks.After("gorm:query").Register(hook, func(tx *gorm.DB) {
		op, ok := tx.Statement.Dest.(*FleetOperation)
		if !ok || op.Token != "lost" || !raced.CompareAndSwap(false, true) {
			return
		}
		require.Equal(t, FleetDispatchReady, op.Dispatch, "the pass read it before the abort")
		_, err := e.api.AbortFleetOperation(e.ctx, "lost", "bob")
		require.NoError(t, err)
	}))
	t.Cleanup(func() { require.NoError(t, callbacks.Remove(hook)) })
	e.run(t, IntentExecutionNotActive)

	row := e.row(t)
	require.Equal(t, []string{IntentExecutionStopped, IntentWaveAborted, "bob", "lost"},
		[]string{row.State, row.Permit.StopCode, row.Permit.ClosedBy, row.Permit.LastWaveToken})
	var waves int64
	require.NoError(t, db.Model(&FleetOperation{}).Where("intent_permit_id = ?", permit.ID).Count(&waves).Error)
	require.EqualValues(t, 1, waves)
}

// The abort closes the permit while it holds the wave's fence. Every other path that takes the permit
// meets it here at the same time, and none of them deadlocks.
func TestAnAbortMeetsEveryOtherPermitLockOnPostgres(t *testing.T) {
	for name, other := range map[string]func(e *actingEnv, permit IntentPermit) error{
		"admission": func(e *actingEnv, permit IntentPermit) error { return e.create("next", permit) },
		"tenant switch": func(e *actingEnv, _ IntentPermit) error {
			_, err := e.api.SetIntentExecutionPolicy(e.ctx, false, "carol")
			return err
		},
		"withdrawal": func(e *actingEnv, permit IntentPermit) error {
			return e.api.WithdrawIntentPermits(e.ctx, []uint{permit.ID})
		},
		"start": func(e *actingEnv, permit IntentPermit) error {
			op, err := e.api.fleetOperationByToken(e.ctx, "lost")
			if err != nil {
				return err
			}
			_, err = e.api.StartFleetOperation(e.ctx, "lost", op.ContractDigest, FleetApprover{Name: permit.StartedBy,
				Authorities: fleetStartAuthorities, Session: permit.StartedSession, permit: &permit})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := actingPG(t, 1)
			permit := e.start(t).Permit
			require.NoError(t, e.create("lost", permit))
			cleanupFleetTestOperation(t, e.api, e.ctx, "lost")
			// Hold the permit until both wait: the abort holds the wave's fence, the other its own first locks.
			holder := e.api.RDB.DB(e.ctx).Begin()
			require.NoError(t, holder.Error)
			defer holder.Rollback()
			_, err := lockIntentPermit(holder, permit.ID, "UPDATE")
			require.NoError(t, err)
			aborted, met := make(chan error, 1), make(chan error, 1)
			waiting := func(n int64) {
				require.Eventually(t, func() bool {
					var got int64
					err := e.api.RDB.DB(core.WithSystemContext(e.ctx)).Raw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(&got).Error
					return err == nil && got == n
				}, 5*time.Second, 10*time.Millisecond)
			}
			go func() { _, err := e.api.AbortFleetOperation(e.ctx, "lost", "bob"); aborted <- err }()
			waiting(1)
			go func() { met <- other(e, permit) }()
			waiting(2)
			require.NoError(t, holder.Commit().Error)
			require.NoError(t, <-aborted)
			err = <-met
			var refusal *FleetOperationError
			require.True(t, err == nil || errors.As(err, &refusal), "%v", err)
			require.Equal(t, IntentExecutionStopped, e.row(t).State)
			require.Equal(t, FleetDispatchAborted, e.operation(t).Dispatch)
		})
	}
}

// One withdrawal closes every permit it names, a running wave's among 26 that never started one. It
// waits for the line in flight, and no line after it is written. A confirmation that was already on its
// way revives nothing, and a repeat leaves the next approval alone.
func TestAWithdrawalStopsEveryNamedPermitOnPostgres(t *testing.T) {
	e := actingPG(t, 2)
	db := e.api.RDB.DB(e.ctx)
	acting := e.start(t).Permit
	ids := []uint{}
	for i := range 26 {
		quiet := acting
		quiet.ID, quiet.IntentToken, quiet.ApprovalDigest = 0, fmt.Sprintf("quiet%d", i), fmt.Sprintf("sha256:%064d", i)
		require.NoError(t, db.Create(&quiet).Error)
		ids = append(ids, quiet.ID)
	}
	ids = append(ids, acting.ID)
	e.run(t, "")
	op, lines := e.operation(t), e.lines(t)
	withdrawn := make(chan error, 1)
	at(t, "claim", func() {
		go func() { withdrawn <- e.api.WithdrawIntentPermits(e.ctx, ids) }()
		requireStillWaiting(t, withdrawn)
	})
	res, err := e.postLine(op, lines[0].ID)
	require.NoError(t, err)
	require.Equal(t, FleetPosted, res.Outcome, "it was in flight before the withdrawal")
	require.NoError(t, <-withdrawn)
	open, err := e.api.IntentPermits(e.ctx)
	require.NoError(t, err)
	require.Empty(t, open)
	require.Equal(t, IntentExecutionWithdrawn, e.row(t).Permit.StopCode)

	code, err := e.api.RunIntentWave(e.ctx, acting.ID, "")
	require.NoError(t, err)
	require.Equal(t, IntentExecutionNotActive, code)
	res, err = e.postLine(op, lines[1].ID)
	require.NoError(t, err)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: IntentExecutionNotActive}, res)
	e.requireUnwritten(t, lines[1].ID, "SKIPPED")

	e.another("e")
	e.start(t)
	require.NoError(t, e.api.WithdrawIntentPermits(e.ctx, ids))
	require.Equal(t, IntentExecutionActive, e.row(t).State)
}

func TestOutcomeReservationRacesFixedStartOnPostgres(t *testing.T) {
	e := actingPG(t, 1)
	_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
	require.NoError(t, err)
	row, err := e.api.OfferIntentExecution(e.ctx, e.offer)
	require.NoError(t, err)
	tx := e.api.RDB.DB(e.ctx).Begin()
	defer tx.Rollback()
	d := e.devs[0]
	_, err = reserveOutcome(tx, d.ID, d.Token, "k")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := e.api.StartIntentExecution(e.person(e.now), row.IntentToken, row.TermsDigest, alice)
		done <- err
	}()
	requireStillWaiting(t, done)
	require.NoError(t, tx.Commit().Error)
	requireFleetCode(t, <-done, intentExecutionConflict)
	require.Equal(t, IntentExecutionOffered, e.row(t).State)
}

func TestOutcomePostRacesOnPostgres(t *testing.T) {
	for _, kind := range []string{"stop", "edit", "drivers", "session"} {
		t.Run(kind, func(t *testing.T) { outcomeRace(t, actingPG(t, 1), kind) })
	}
}

func TestOutcomeAbortWaitsForPostPG(t *testing.T) {
	e := outcomeSetup(t, actingPG(t, 1))
	s := outcomeStep{OutcomeOffer: e.offer}
	done := make(chan error, 1)
	var waited bool
	var abortErr error
	fleetPostHook = func(stage string, tx *gorm.DB) {
		switch stage {
		case "claim":
			var pid int
			require.NoError(t, tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
			go func() {
				_, err := e.api.abortFleetOperation(e.ctx, s.stepToken(), "intent:trial", false)
				done <- err
			}()
			waitForBlockedBackends(t, e.db, 1, pid)
			waited = true
		case "done":
			if waited {
				abortErr = <-done // give the abort its turn before finishDriven
			}
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	require.NoError(t, e.pass())
	require.True(t, waited)
	require.NoError(t, abortErr)
	e.posts(t, 1)
	require.Equal(t, FleetDispatchDispatched, e.firstStep(t).Dispatch)
	e.stopped(t, "")
}

func TestOutcomeStepTwoDriversPG(t *testing.T) {
	e := outcomeSetup(t, actingPG(t, 1))
	require.NoError(t, e.pass())
	e.report(t, ConfigurationApplied)
	require.NoError(t, e.db.Model(&OutcomePost{}).Where("permit_id = ?", e.offer.PermitId).Update("posted_at", e.now.Add(-31*time.Minute)).Error)
	require.NoError(t, e.db.Model(&DeviceConfigurationReport{}).Where("source = ?", "REPORT").Update("created_at", e.now.Add(-2*time.Minute)).Error)
	e.feedback(t, 0, 19, 23)
	e.before = func() { require.NoError(t, e.pass()) }
	require.NoError(t, e.pass())
	require.Nil(t, e.before)
	e.posts(t, 2)
}

func TestOutcomeAckDuringSweepPG(t *testing.T) {
	e := outcomeSetup(t, actingPG(t, 1))
	require.NoError(t, e.pass())
	require.NoError(t, e.db.Model(&OutcomePost{}).Where("permit_id = ?", e.offer.PermitId).Update("posted_at", e.now.Add(-time.Hour)).Error)
	e.feedback(t, 0, 19, 23)
	rev, err := latestConfigurationRevision(e.db, e.devs[0].ID)
	require.NoError(t, err)
	tx := e.db.Begin()
	defer tx.Rollback()
	require.NoError(t, lockDeviceConfiguration(e.ctx, tx, e.devs[0].ID))
	done := make(chan error, 2)
	go func() { done <- e.api.sweepOutcomeResponses(e.ctx) }()
	requireStillWaiting(t, done)
	go func() {
		done <- e.api.ApplyDeviceConfigurationReport(e.ctx, "dev", rev.Revision, rev.Digest, ConfigurationApplied, nil)
	}()
	requireStillWaiting(t, done)
	require.NoError(t, tx.Commit().Error)
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	e.stopped(t, "UNANSWERED")
	e.posts(t, 1)
}

func TestOutcomeHistoryDeliveryPG(t *testing.T) {
	e := outcomeSetup(t, actingPG(t, 1))
	require.NoError(t, e.pass())
	history := func(pending bool) {
		t.Helper()
		rows := readHistory(t, e)
		require.Len(t, rows, 1)
		require.Equal(t, IntentExecutionActive, rows[0].State)
		require.Equal(t, e.firstStep(t).Token, *rows[0].LastBulkChange)
		require.Equal(t, pending, rows[0].PendingDelivery)
	}
	history(true)

	e.report(t, ConfigurationApplied)
	require.NoError(t, e.db.Model(&OutcomePost{}).Where("permit_id = ?", e.offer.PermitId).Update("posted_at", e.now.Add(-10*time.Minute)).Error)
	require.NoError(t, e.db.Model(&DeviceConfigurationReport{}).Where("source = ?", "REPORT").Update("created_at", e.now.Add(-2*time.Minute)).Error)
	e.feedback(t, 0, 19, 23)
	require.NoError(t, e.pass())
	e.posts(t, 1)
	var post OutcomePost
	require.NoError(t, e.db.Take(&post).Error)
	require.NotNil(t, post.AppliedAt)
	history(false)
}

func TestOutcomeHandoffLocksPG(t *testing.T) {
	e := outcomeSetup(t, actingPG(t, 1))
	e.api.DeviceDesiredPublisher = nil
	require.NoError(t, e.pass())
	rev := desiredOf(t, e.api, e.ctx, "dev")
	enableRouteExclusion(t, true)
	send := func() error { return e.api.sendDesiredConfiguration(e.ctx, "dev", rev) }
	e.api.DeviceDesiredPublisher = desiredPublishFunc(func(context.Context) DesiredPublishOutcome {
		t.Fatal("published while Stop owned the offer")
		return DesiredNotSent
	})
	lock := e.db.Begin()
	defer lock.Rollback()
	require.NoError(t, lock.Exec("SELECT 1 FROM outcome_offers WHERE review_digest = ? FOR UPDATE", e.offer.ReviewDigest).Error)
	require.ErrorIs(t, send(), errControlDeferred)
	require.NoError(t, lock.Rollback().Error)

	// Losing the answer keeps this exact attempt pending even when a later
	// attempt succeeds. An independent reader sees no handoff yet.
	e.api.DeviceDesiredPublisher = desiredPublishFunc(func(context.Context) DesiredPublishOutcome {
		return DesiredPublishUnknown
	})
	require.NoError(t, send())
	pending := func() []desiredPublishObligation {
		rows, err := listPendingDesiredPublishObligations(e.db, e.offer.TenantId, "", 2)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows
	}
	lost := pending()
	t.Cleanup(func() { _, _ = deleteProvenDesiredPublishObligation(e.db, lost[0]) })

	// With publication inside the broker call, Stop must wait for commit.
	stopped := make(chan error, 1)
	e.api.DeviceDesiredPublisher = desiredPublishFunc(func(context.Context) DesiredPublishOutcome {
		var before OutcomePost
		require.NoError(t, e.db.Take(&before).Error)
		require.Nil(t, before.HandedAt)
		go func() { stopped <- e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest) }()
		requireStillWaiting(t, stopped)
		return DesiredSentAndFlushed
	})
	require.NoError(t, send())
	require.NoError(t, <-stopped)
	require.Equal(t, lost, pending())
	var post OutcomePost
	require.NoError(t, e.db.Take(&post).Error)
	require.NotNil(t, post.HandedAt)
}

func TestOutcomeStopWinsSecondTransactionPG(t *testing.T) {
	e := outcomeSetup(t, actingPG(t, 1))
	e.api.DeviceDesiredPublisher = nil
	require.NoError(t, e.pass())
	rev := desiredOf(t, e.api, e.ctx, "dev")
	enableRouteExclusion(t, true)
	e.api.DeviceDesiredPublisher = desiredPublishFunc(func(context.Context) DesiredPublishOutcome {
		t.Error("Stop won before the configuration lock")
		return DesiredNotSent
	})
	lock := e.db.Begin()
	defer lock.Rollback()
	require.NoError(t, lockDeviceConfiguration(e.ctx, lock, rev.DeviceId))
	done := make(chan error, 1)
	go func() { done <- e.api.sendDesiredConfiguration(e.ctx, "dev", rev) }()
	waitBlockedBy(t, e.db, unitBackend(t, lock), "%pg_advisory_xact_lock%")
	require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
	require.NoError(t, lock.Commit().Error)
	require.ErrorIs(t, <-done, errControlDeferred)
}

// A profile change that commits first is seen by the hand-off that waited for it.
func TestOutcomeHandoffWaitsForProfileChangePG(t *testing.T) {
	e := outcomeSetup(t, actingPG(t, 1))
	e.api.DeviceDesiredPublisher = nil
	require.NoError(t, e.pass())
	rev := desiredOf(t, e.api, e.ctx, "dev")
	enableRouteExclusion(t, true)
	e.api.DeviceDesiredPublisher = desiredPublishFunc(func(context.Context) DesiredPublishOutcome {
		t.Error("sent under limits that no longer apply")
		return DesiredNotSent
	})
	change := e.db.Begin()
	defer change.Rollback()
	require.NoError(t, change.Exec("UPDATE device_profiles SET active_version = NULL WHERE token = 'prof'").Error)
	done := make(chan error, 1)
	go func() { done <- e.api.sendDesiredConfiguration(e.ctx, "dev", rev) }()
	waitBlockedBy(t, e.db, unitBackend(t, change), "%device_profiles%")
	require.NoError(t, change.Commit().Error)
	require.ErrorIs(t, <-done, errControlDeferred)
}

// jsonb containment finds the later revision that still carries the post, and
// not one whose key was written again by somebody else.
func TestOutcomeDeliveryCarriedPG(t *testing.T) {
	e := outcomeSetup(t, actingPG(t, 1))
	e.api.DeviceDesiredPublisher = nil
	require.NoError(t, e.pass())
	require.Equal(t, new("UNKNOWN"), readHistory(t, e)[0].DeliveryStatus)
	first := desiredOf(t, e.api, e.ctx, "dev")
	require.Len(t, first.OutcomeSources, 1)
	setShared(t, e.api, e.ctx, "dev", "k", AttributeValueLong, "22")
	require.Empty(t, desiredOf(t, e.api, e.ctx, "dev").OutcomeSources)
	e.report(t, ConfigurationApplied)
	require.Equal(t, new("UNKNOWN"), readHistory(t, e)[0].DeliveryStatus, "an independent revision")

	next := *desiredOf(t, e.api, e.ctx, "dev")
	next.ID, next.Revision, next.OutcomeSources = 0, next.Revision+1, first.OutcomeSources
	require.NoError(t, e.db.Create(&next).Error)
	require.NoError(t, e.db.Create(&DeviceConfigurationReport{DeviceId: next.DeviceId, Revision: next.Revision,
		Digest: next.Digest, Status: string(ConfigurationRejected), Source: "REPORT"}).Error)
	require.Equal(t, new("REPORTED"), readHistory(t, e)[0].DeliveryStatus, "a carried revision")
}
