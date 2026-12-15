// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// InterlockSource is installed only in isolated fixtures. A configured source
// must supply an explicit rule for the effect. A failed lookup is uncertainty.
type InterlockSource func(tx *gorm.DB, device, point string) (control.Interlock, *control.Observation, error)

type budgetFixtureKey struct{}

// WithBudgetEnforcementForTest lets an isolated effect-owner test exercise
// reservation writes in its transaction without changing the process-wide gate.
func WithBudgetEnforcementForTest(ctx context.Context) context.Context {
	return context.WithValue(ctx, budgetFixtureKey{}, true)
}

// BudgetScope is the serialization point for all replicas of one owner.
// An effect and its slot commit or roll back in the same transaction. The
// lease set is bounded by the limit and pruned on the next reservation.
type BudgetScope struct {
	TenantId string `gorm:"primaryKey;size:128"`
	Scope    string `gorm:"primaryKey;size:128"`
	Leases   string
}

func (BudgetScope) TableName() string { return "control_budget_scopes" }
func (BudgetScope) AuditExempt() bool { return true }

type lease struct {
	Token string
	Until time.Time
}

// Reservation identifies one acquisition, so a delayed release cannot free a
// later acquisition of the same effect after expiry.
type Reservation struct {
	tenant, scope, effect, token string
}

// Only the service clock and tenant-wide budget use this handle. Preserve
// the transaction and tenant, and leave the source and effect caller-scoped.
func interlockDB(tx *gorm.DB) *gorm.DB {
	return tx.Session(&gorm.Session{NewDB: true, Context: auth.WithClaims(tx.Statement.Context, nil)})
}

func loadBudget(tx *gorm.DB, key Reservation, write bool) (map[string]lease, error) {
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok || tenant == "" || tenant != key.tenant || core.IsSystemContext(tx.Statement.Context) {
		return nil, core.ErrNoTenant
	}
	tx = interlockDB(tx)
	var row BudgetScope
	q := tx.Where("tenant_id = ? AND scope = ?", tenant, key.scope)
	if write {
		if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
			return nil, ErrStoreUnavailable
		}
		seed := BudgetScope{TenantId: tenant, Scope: key.scope, Leases: "{}"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return nil, err
		}
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := q.Take(&row).Error
	if !write && errors.Is(err, gorm.ErrRecordNotFound) {
		return map[string]lease{}, nil
	}
	if err != nil {
		return nil, err
	}
	var leases map[string]lease
	if json.Unmarshal([]byte(row.Leases), &leases) != nil || leases == nil {
		return nil, ErrInvalidEvidence
	}
	for id, l := range leases {
		if id == "" || l.Token == "" || l.Until.IsZero() {
			return nil, ErrInvalidEvidence
		}
	}
	return leases, nil
}

func saveBudget(tx *gorm.DB, key Reservation, leases map[string]lease) error {
	data, err := json.Marshal(leases)
	if err != nil {
		return err
	}
	result := interlockDB(tx).Model(&BudgetScope{}).Where("tenant_id = ? AND scope = ?", key.tenant, key.scope).
		UpdateColumn("leases", string(data))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrStoreUnavailable
	}
	return nil
}

func (r Reservation) Release(tx *gorm.DB) error {
	leases, err := loadBudget(tx, r, true)
	if err != nil {
		return err
	}
	if leases[r.effect].Token != r.token {
		return nil
	}
	delete(leases, r.effect)
	return saveBudget(tx, r, leases)
}

// Read the database clock after any lock wait. A transaction timestamp
// could still admit evidence that expired while another replica held the row.
func interlockNow(tx *gorm.DB) (time.Time, error) {
	if tx.Dialector.Name() == "sqlite" {
		return tx.NowFunc(), nil
	}
	var at time.Time
	err := interlockDB(tx).Raw("SELECT clock_timestamp()").Row().Scan(&at)
	return at, err
}

// EvaluateInterlock runs inside the effect transaction. Enqueue only
// preflights the fact. Dispatch (including re-pull and handoff) and bulk
// posting check capacity against a stable, owner-assigned effect ID.
// A SHADOW verdict may inspect occupancy but cannot acquire or renew a slot.
func EvaluateInterlock(tx *gorm.DB, row *Row, active control.Activation, source InterlockSource) (control.PolicyStamp, *Reservation) {
	rule, obs, err := source(tx, row.Device, row.Point)
	// The source may reuse its storage when we read again after the lock.
	if rule.Require != nil {
		requirement := *rule.Require
		rule.Require = &requirement
	}
	if rule.Budget != nil {
		budget := *rule.Budget
		rule.Budget = &budget
	}
	row.Decision = control.InterlockDefer(control.ReasonInterlockInvalid)
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if err != nil || !ok || tenant != row.TenantId || core.IsSystemContext(tx.Statement.Context) {
		return control.PolicyStamp{}, nil
	}
	row.CapturedAt, err = interlockNow(tx)
	if err != nil {
		return rule.Policy, nil
	}
	row.Decision = rule.Check(tenant, row.Device, obs, row.CapturedAt)
	b := rule.Budget
	if row.Decision.Result != control.OutcomeAdmitted || b == nil || row.Stage == StageCommandEnqueue {
		return rule.Policy, nil
	}
	if row.EffectID == "" {
		row.Decision = control.InterlockDefer(control.ReasonInterlockInvalid)
		return rule.Policy, nil
	}
	resolved := resolveActionAt(active, rule.Policy, row.Decision, row.CapturedAt)
	if resolved.Action != control.ActionContinue {
		return rule.Policy, nil
	}
	write := resolved.Mode == control.ModeEnforce
	if testing.Testing() && tx.Statement.Context.Value(budgetFixtureKey{}) == true {
		write = active.Verified && active.Mode == control.ModeEnforce && active.PolicyStamp == rule.Policy
	}
	key := Reservation{tenant: tenant, scope: b.Scope, effect: row.EffectID}
	leases, err := loadBudget(tx, key, write)
	if err != nil {
		row.Decision = control.InterlockDefer(control.ReasonBudgetUnavailable)
		return rule.Policy, nil
	}
	// The budget row can be waited on. Re-read the rule and the observation
	// after that wait: a contrary fact committed meanwhile must refuse, and
	// a rule that changed is no longer the one this slot was sized for.
	fresh, obs, err := source(tx, row.Device, row.Point)
	if err != nil || !sameInterlock(rule, fresh) {
		row.Decision = control.InterlockDefer(control.ReasonInterlockInvalid)
		return rule.Policy, nil
	}
	at, err := interlockNow(tx)
	if err != nil {
		row.Decision = control.InterlockDefer(control.ReasonBudgetUnavailable)
		return rule.Policy, nil
	}
	row.CapturedAt = at
	row.Decision = rule.Check(tenant, row.Device, obs, at)
	if row.Decision.Result != control.OutcomeAdmitted {
		return rule.Policy, nil
	}
	for id, l := range leases {
		if !at.Before(l.Until) {
			delete(leases, id)
		}
	}
	if current, found := leases[key.effect]; found {
		if !write {
			return rule.Policy, nil
		}
		key.token = current.Token
		return rule.Policy, &key
	}
	if len(leases) >= b.Limit {
		row.Decision = control.InterlockDefer(control.ReasonEffectBudgetFull)
		return rule.Policy, nil
	}
	if !write {
		return rule.Policy, nil
	}
	key.token = uuid.NewString()
	leases[key.effect] = lease{Token: key.token, Until: at.Add(b.TTL)}
	if err := saveBudget(tx, key, leases); err != nil {
		row.Decision = control.InterlockDefer(control.ReasonBudgetUnavailable)
		return rule.Policy, nil
	}
	return rule.Policy, &key
}

func sameInterlock(a, b control.Interlock) bool {
	return a.Version == b.Version && a.Policy == b.Policy &&
		(a.Require == nil) == (b.Require == nil) && (a.Require == nil || *a.Require == *b.Require) &&
		(a.Budget == nil) == (b.Budget == nil) && (a.Budget == nil || *a.Budget == *b.Budget)
}
