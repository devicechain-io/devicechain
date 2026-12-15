// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func budgetFixture(t *testing.T) (*gorm.DB, *gorm.DB, *time.Time) {
	t.Helper()
	now := time.Now().UTC()
	file := filepath.Join(t.TempDir(), "budget.db") + "?_pragma=busy_timeout(5000)"
	open := func() *gorm.DB {
		db, err := gorm.Open(sqlite.Open(file), &gorm.Config{NowFunc: func() time.Time { return now }})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
		return db
	}
	a, b := open(), open()
	require.NoError(t, a.AutoMigrate(&BudgetScope{}))
	enableBudgetEnforcement(t)
	return a, b, &now
}

func enableBudgetEnforcement(t *testing.T) {
	t.Helper()
	original := resolveActionAt
	t.Cleanup(func() { resolveActionAt = original })
	resolveActionAt = func(active control.Activation, stamp control.PolicyStamp, d control.Decision, at time.Time) control.Resolution {
		if active.Verified && active.Mode == control.ModeEnforce && active.PolicyStamp == stamp && d.Result == control.OutcomeAdmitted {
			return control.Resolution{Mode: control.ModeEnforce, Action: control.ActionContinue}
		}
		return original(active, stamp, d, at)
	}
}

func checkSlot(db *gorm.DB, tenant, scope, id string, mode control.Mode) (Row, *Reservation, error) {
	row := Row{TenantId: tenant, Stage: StageCommandDispatch, EffectID: id, Device: "pump"}
	active := control.Activation{PolicyStamp: control.PolicyStamp{Tenant: tenant, Epoch: 1, Revision: 2}, Mode: mode, Verified: true}
	var slot *Reservation
	err := db.WithContext(core.WithTenant(context.Background(), tenant)).Transaction(func(tx *gorm.DB) error {
		_, slot = EvaluateInterlock(tx, &row, active, func(*gorm.DB, string, string) (control.Interlock, *control.Observation, error) {
			return control.Interlock{Version: 1, Policy: active.PolicyStamp,
				Budget: &control.EffectBudget{Scope: scope, Limit: 1, TTL: time.Minute}}, nil, nil
		})
		return nil
	})
	return row, slot, err
}

func TestBudgetRetryExpiryRelease(t *testing.T) {
	a, b, now := budgetFixture(t)
	check := func(db *gorm.DB, tenant, scope, id string, mode control.Mode, reason control.Reason) *Reservation {
		t.Helper()
		row, slot, err := checkSlot(db, tenant, scope, id, mode)
		require.NoError(t, err)
		require.Equal(t, reason, row.Decision.Reason)
		if reason != control.ReasonNone {
			require.Equal(t, control.OutcomeWouldDefer, row.Decision.Result)
			require.Nil(t, slot)
		}
		return slot
	}
	require.Nil(t, check(a, "a", "site", "shadow", control.ModeShadow, control.ReasonNone))
	var n int64
	require.NoError(t, b.Model(&BudgetScope{}).Count(&n).Error)
	require.Zero(t, n)
	first := check(a, "a", "site", "one", control.ModeEnforce, control.ReasonNone)
	require.NotNil(t, first)
	require.NotNil(t, check(b, "b", "site", "two", control.ModeEnforce, control.ReasonNone))
	require.NotNil(t, check(b, "a", "other", "two", control.ModeEnforce, control.ReasonNone))
	*now = now.Add(time.Minute - 1)
	require.Equal(t, first, check(b, "a", "site", "one", control.ModeEnforce, control.ReasonNone))
	check(b, "a", "site", "two", control.ModeEnforce, control.ReasonEffectBudgetFull)
	check(b, "a", "site", "two", control.ModeShadow, control.ReasonEffectBudgetFull)
	*now = now.Add(1)
	next := check(a, "a", "site", "one", control.ModeEnforce, control.ReasonNone)
	require.NotNil(t, next)
	require.NotEqual(t, first, next)
	release := func(tenant string, slot *Reservation) error {
		return b.WithContext(core.WithTenant(context.Background(), tenant)).Transaction(slot.Release)
	}
	require.Error(t, release("b", next))
	require.NoError(t, release("a", first))
	check(a, "a", "site", "two", control.ModeEnforce, control.ReasonEffectBudgetFull)
	require.NoError(t, release("a", next))
	require.NoError(t, release("a", next))
	require.NotNil(t, check(a, "a", "site", "two", control.ModeEnforce, control.ReasonNone))
}

func TestConcurrentBudgetReplicas(t *testing.T) {
	a, b, _ := budgetFixture(t)
	type result struct {
		row  Row
		slot *Reservation
		err  error
	}
	for _, duplicate := range []bool{false, true} {
		start := make(chan struct{})
		results := make(chan result, 2)
		for i, db := range []*gorm.DB{a, b} {
			go func() {
				<-start
				scope, id := "distinct", []string{"one", "two"}[i]
				if duplicate {
					scope, id = "duplicate", "one"
				}
				row, slot, err := checkSlot(db, "a", scope, id, control.ModeEnforce)
				results <- result{row, slot, err}
			}()
		}
		close(start)
		x, y := <-results, <-results
		require.NoError(t, x.err)
		require.NoError(t, y.err)
		if duplicate {
			require.NotNil(t, x.slot)
			require.Equal(t, x.slot, y.slot)
		} else {
			require.ElementsMatch(t, []control.Reason{control.ReasonNone, control.ReasonEffectBudgetFull},
				[]control.Reason{x.row.Decision.Reason, y.row.Decision.Reason})
		}
	}
}

func TestReservationRollsBackWithEffect(t *testing.T) {
	a, b, _ := budgetFixture(t)
	lost := errors.New("lost effect")
	require.ErrorIs(t, a.Transaction(func(tx *gorm.DB) error {
		_, slot, err := checkSlot(tx, "a", "site", "lost", control.ModeEnforce)
		require.NoError(t, err)
		require.NotNil(t, slot)
		return lost
	}), lost)
	_, slot, err := checkSlot(b, "a", "site", "winner", control.ModeEnforce)
	require.NoError(t, err)
	require.NotNil(t, slot)
}

func TestScopedInterlock(t *testing.T) {
	db, _, now := budgetFixture(t)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	ctx := auth.WithClaims(core.WithTenant(t.Context(), "a"), &auth.Claims{
		TokenType: auth.TokenTypeAccess, ScopeAnchors: []string{"customer:one"},
	})
	active := control.Activation{PolicyStamp: control.PolicyStamp{Tenant: "a", Epoch: 1, Revision: 2}, Mode: control.ModeEnforce, Verified: true}
	source := func(tx *gorm.DB, device, point string) (control.Interlock, *control.Observation, error) {
		_, scoped := auth.ScopeFromContext(tx.Statement.Context)
		require.True(t, scoped, "the source still runs as the caller")
		return control.Interlock{Version: 1, Policy: active.PolicyStamp,
			Budget: &control.EffectBudget{Scope: "site", Limit: 1, TTL: time.Minute}}, nil, nil
	}
	t.Run("budget", func(t *testing.T) {
		row := Row{TenantId: "a", Stage: StageCommandDispatch, EffectID: "one", Device: "pump"}
		var slot *Reservation
		require.NoError(t, db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			_, slot = EvaluateInterlock(tx, &row, active, source)
			return nil
		}))
		require.Equal(t, control.OutcomeAdmitted, row.Decision.Result)
		require.NotNil(t, slot)
		require.ErrorIs(t, db.WithContext(core.WithTenant(ctx, "b")).Transaction(slot.Release), core.ErrNoTenant)
		require.NoError(t, db.WithContext(ctx).Transaction(slot.Release))
		var saved BudgetScope
		require.NoError(t, db.WithContext(core.WithTenant(t.Context(), "a")).Take(&saved).Error)
		require.JSONEq(t, "{}", saved.Leases)
	})
	t.Run("clock", func(t *testing.T) {
		// Substitute only the PostgreSQL clock expression, keeping the raw row callbacks.
		require.NoError(t, db.Exec("CREATE TABLE test_clock (at datetime)").Error)
		require.NoError(t, db.Exec("INSERT INTO test_clock VALUES (?)", *now).Error)
		db.Dialector = postgresLockFixture{db.Dialector}
		require.NoError(t, db.Callback().Row().Before("dc:scope_row").Register("test:clock", func(tx *gorm.DB) {
			if tx.Statement.SQL.String() == "SELECT clock_timestamp()" {
				tx.Statement.SQL.Reset()
				tx.Statement.SQL.WriteString("SELECT at FROM test_clock")
			}
		}))
		at, err := interlockNow(db.WithContext(ctx))
		require.NoError(t, err)
		require.True(t, now.Equal(at))
	})
}

func TestInterlockAttemptUsesCaptureTime(t *testing.T) {
	j := &Journal{queue: make(chan Row, 1)}
	for _, at := range []time.Time{{}, time.Now().Add(-time.Second)} {
		j.ObserveInterlock(Row{EffectID: "fleet/1", CapturedAt: at})
		row := <-j.queue
		require.False(t, row.CapturedAt.IsZero())
		require.Equal(t, row.CapturedAt.UnixNano(), row.Attempt)
		if !at.IsZero() {
			require.Equal(t, at, row.CapturedAt)
		}
	}
}

func TestInterlockReasonsCounted(t *testing.T) {
	for reason, outcome := range map[control.Reason]control.Outcome{
		control.ReasonPreconditionFailed: control.OutcomeWouldRefuse,
		control.ReasonObservationMissing: control.OutcomeWouldDefer,
		control.ReasonObservationStale:   control.OutcomeWouldDefer,
		control.ReasonEffectBudgetFull:   control.OutcomeWouldDefer,
		control.ReasonBudgetUnavailable:  control.OutcomeWouldDefer,
		control.ReasonInterlockInvalid:   control.OutcomeWouldDefer,
	} {
		require.Contains(t, decisionReasons[outcome], reason)
		require.NotEqual(t, control.ReasonBudgetExhausted, reason)
	}
}

func checkObservedBudget(tx *gorm.DB, observed time.Time, maxAge time.Duration) (Row, *Reservation) {
	row := Row{TenantId: "a", Stage: StageCommandDispatch, EffectID: "start", Device: "pump"}
	active := control.Activation{PolicyStamp: control.PolicyStamp{Tenant: "a", Epoch: 1, Revision: 2}, Mode: control.ModeEnforce, Verified: true}
	_, slot := EvaluateInterlock(tx, &row, active, func(*gorm.DB, string, string) (control.Interlock, *control.Observation, error) {
		rule := control.Interlock{Version: control.InterlockV1, Policy: active.PolicyStamp,
			Require: &control.Precondition{Fact: "ready", Want: true, MaxAge: maxAge},
			Budget:  &control.EffectBudget{Scope: "site", Limit: 1, TTL: time.Minute}}
		return rule, &control.Observation{Policy: active.PolicyStamp, Device: "pump", Fact: "ready", Value: true, At: observed}, nil
	})
	return row, slot
}

func TestBudgetRechecksObservationAfterLock(t *testing.T) {
	db, other, now := budgetFixture(t)
	ctx := core.WithTenant(t.Context(), "a")
	scope := BudgetScope{TenantId: "a", Scope: "site", Leases: "{}"}
	require.NoError(t, db.WithContext(ctx).Create(&scope).Error)
	// Simulate the wait at the row read so the first check always sees fresh evidence.
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:budget_wait", func(tx *gorm.DB) {
		if tx.Statement.Table == scope.TableName() {
			*now = now.Add(time.Second)
		}
	}))
	for _, age := range []time.Duration{time.Second, time.Minute} {
		observed := *now
		var row Row
		var slot *Reservation
		require.NoError(t, db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			row, slot = checkObservedBudget(tx, observed, age)
			return nil
		}))
		require.Equal(t, observed.Add(time.Second), row.CapturedAt)
		leases, err := loadBudget(other.WithContext(ctx), Reservation{tenant: "a", scope: "site"}, false)
		require.NoError(t, err)
		checkBudgetResult(t, age, row, slot, leases)
	}
}

func checkBudgetResult(t *testing.T, age time.Duration, row Row, slot *Reservation, leases map[string]lease) {
	t.Helper()
	if age == time.Second {
		require.Equal(t, control.InterlockDefer(control.ReasonObservationStale), row.Decision)
		require.Nil(t, slot)
		require.Empty(t, leases)
	} else {
		require.Equal(t, control.OutcomeAdmitted, row.Decision.Result)
		require.NotNil(t, slot)
		require.Equal(t, slot.token, leases["start"].Token)
	}
}

func TestInterlockUsesClockAfterSecondRead(t *testing.T) {
	db, other, now := budgetFixture(t)
	ctx := core.WithTenant(t.Context(), "a")
	_, first, err := checkSlot(db, "a", "site", "old", control.ModeEnforce)
	require.NoError(t, err)
	require.NotNil(t, first)

	active := control.Activation{PolicyStamp: control.PolicyStamp{Tenant: "a", Epoch: 1, Revision: 2}, Mode: control.ModeEnforce, Verified: true}
	row := Row{TenantId: "a", Stage: StageCommandDispatch, EffectID: "start", Device: "pump"}
	calls := 0
	source := func(tx *gorm.DB, device, point string) (control.Interlock, *control.Observation, error) {
		calls++
		if calls == 2 {
			// The previous lease expires as the new observation arrives.
			*now = now.Add(time.Minute)
		}
		rule := control.Interlock{Version: 1, Policy: active.PolicyStamp,
			Require: &control.Precondition{Fact: "ready", Want: true, MaxAge: time.Second},
			Budget:  &control.EffectBudget{Scope: "site", Limit: 1, TTL: time.Minute}}
		return rule, &control.Observation{Policy: rule.Policy, Device: device, Fact: "ready", At: *now, Value: true}, nil
	}
	var slot *Reservation
	require.NoError(t, db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, slot = EvaluateInterlock(tx, &row, active, source)
		return nil
	}))
	require.Equal(t, 2, calls)
	require.Equal(t, control.OutcomeAdmitted, row.Decision.Result, "reason: %s", row.Decision.Reason)
	require.Equal(t, *now, row.CapturedAt)
	require.NotNil(t, slot)
	leases, err := loadBudget(other.WithContext(ctx), *slot, false)
	require.NoError(t, err)
	require.Equal(t, map[string]lease{"start": {Token: slot.token, Until: now.Add(time.Minute)}}, leases)
}

func TestInterlockRereadsObservationAfterBudgetWait(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result control.Outcome
		reason control.Reason
	}{
		{"contrary", control.OutcomeWouldRefuse, control.ReasonPreconditionFailed},
		{"replacement", control.OutcomeWouldDefer, control.ReasonInterlockInvalid},
		{"scope", control.OutcomeWouldDefer, control.ReasonInterlockInvalid},
		{"precondition", control.OutcomeWouldDefer, control.ReasonInterlockInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, other, now := budgetFixture(t)
			ctx := core.WithTenant(t.Context(), "a")
			active := control.Activation{PolicyStamp: control.PolicyStamp{Tenant: "a", Epoch: 1, Revision: 2}, Mode: control.ModeEnforce, Verified: true}
			rule := control.Interlock{Version: 1, Policy: active.PolicyStamp,
				Require: &control.Precondition{Fact: "door_closed", Want: true, MaxAge: time.Minute},
				Budget:  &control.EffectBudget{Scope: "site", Limit: 1, TTL: time.Minute}}
			locked := false
			require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:budget_read", func(tx *gorm.DB) {
				if tx.Statement.Table == (BudgetScope{}).TableName() {
					lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
					locked = ok && lock.Strength == "UPDATE" && tx.RowsAffected == 1
				}
			}))
			calls := 0
			source := func(tx *gorm.DB, device, point string) (control.Interlock, *control.Observation, error) {
				calls++
				require.Equal(t, calls == 2, locked, "only the reread should follow the locking query")
				obs := &control.Observation{Policy: rule.Policy, Device: device, Fact: "door_closed", At: *now, Value: true}
				if locked {
					switch tc.name {
					case "contrary":
						obs.Value = false
					case "replacement":
						rule.Budget = &control.EffectBudget{Scope: "site", Limit: 2, TTL: time.Minute}
					case "scope":
						rule.Budget.Scope = "other"
					case "precondition":
						rule.Require.MaxAge *= 2
					}
				}
				return rule, obs, nil
			}
			row := Row{TenantId: "a", Stage: StageCommandDispatch, EffectID: tc.name, Device: "pump"}
			var slot *Reservation
			require.NoError(t, db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				_, slot = EvaluateInterlock(tx, &row, active, source)
				return nil
			}))
			require.Equal(t, 2, calls)
			require.Equal(t, tc.result, row.Decision.Result)
			require.Equal(t, tc.reason, row.Decision.Reason)
			require.Nil(t, slot)
			var saved BudgetScope
			require.NoError(t, other.WithContext(ctx).Take(&saved).Error)
			require.JSONEq(t, "{}", saved.Leases)
		})
	}
}
