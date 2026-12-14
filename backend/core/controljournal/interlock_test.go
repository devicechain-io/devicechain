// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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
