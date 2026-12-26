// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package unitswap coordinates physical replacement across private area stores.
// Each owner migrates and locks its own gate. No database handle crosses an area.
//
// Pattern-exempt: internal device replacement protocol, not a general admission lock.
package unitswap

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	Commands = "command-delivery"
	Updates  = "update-management"
)

var (
	ErrBlocked     = errors.New("physical replacement or unit admission blocked")
	ErrUnavailable = errors.New("physical replacement requires compatible services, owner closure and verified drainage")
)

// Binding identifies one transition. Expected is the last journal ID, zero
// only for the original unit. DeviceID survives replacement but not recreation.
type Binding struct {
	Tenant      string
	Incarnation rdb.TenantIncarnation
	DeviceID    uint
	Expected    uint
	Next        uint
	Operation   string
}

func (b Binding) Validate(ctx context.Context) error {
	tenant, ok := core.TenantFromContext(ctx)
	id, err := uuid.Parse(b.Operation)
	if !ok || b.Tenant != tenant || !b.Incarnation.Known || deviceidentity.ValidateID(uint64(b.DeviceID)) != nil ||
		b.Next <= b.Expected || deviceidentity.ValidateID(uint64(b.Next)) != nil || err != nil || id == uuid.Nil || id.String() != b.Operation {
		return ErrBlocked
	}
	return nil
}

// Gate is the current admission record and the owner's durable reply. Retain
// the previous operation across release so a lost release reply is replayable.
// Generation is the reserved incoming ID while the gate is closed.
type Gate struct {
	TenantId   string `gorm:"primaryKey;size:128"`
	DeviceID   uint   `gorm:"primaryKey;autoIncrement:false"`
	Generation uint
	Operation  string
	ClosedAt   *time.Time
	ReleasedAt *time.Time
	Expected   uint
}

func (Gate) TableName() string { return "unit_admission_gates" }

// Seed zero-generation gates before locking them so first admission and first
// close contend even when no row exists. Multi-device callers serialize with
// their caller fence before entering, and all gates precede any work row.
func lockGates(tx *gorm.DB, devices []uint) (map[uint]Gate, error) {
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return nil, gorm.ErrInvalidTransaction
	}
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok {
		return nil, ErrBlocked
	}
	for _, device := range devices {
		if deviceidentity.ValidateID(uint64(device)) != nil {
			return nil, ErrBlocked
		}
	}
	if len(devices) == 0 {
		return nil, nil
	}
	// Five seed columns fit under the bind limit even at the full command batch ceiling.
	seedColumns := []string{"tenant_id", "device_id", "generation", "operation", "expected"}
	maxGateKeys := rdb.MaxBindParameters / len(seedColumns)
	if len(devices) > maxGateKeys {
		return nil, ErrUnavailable
	}
	ids := slices.Clone(devices)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	seeds := make([]Gate, 0, len(ids))
	for _, id := range ids {
		seeds = append(seeds, Gate{TenantId: tenant, DeviceID: id})
	}
	if err := tx.Select(seedColumns).Clauses(clause.OnConflict{DoNothing: true}).Create(&seeds).Error; err != nil {
		return nil, err
	}
	var gates []Gate
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tenant_id = ? AND device_id IN ?", tenant, ids).Order("device_id").Find(&gates).Error; err != nil {
		return nil, err
	}
	if len(gates) != len(ids) {
		return nil, ErrUnavailable
	}
	locked := make(map[uint]Gate, len(ids))
	for _, gate := range gates {
		locked[gate.DeviceID] = gate
	}
	return locked, nil
}

func lock(tx *gorm.DB, device uint) (Gate, error) {
	gates, err := lockGates(tx, []uint{device})
	return gates[device], err
}

func (g Gate) admits(expected uint) bool {
	return g.Generation == expected && (g.ClosedAt == nil || g.ReleasedAt != nil)
}

// Admit holds the gate until the transaction writing the work finishes.
// Supply the generation captured when the work was authorized.
func Admit(tx *gorm.DB, device, expected uint) error {
	g, err := lock(tx, device)
	if err != nil {
		return err
	}
	if !g.admits(expected) {
		return ErrBlocked
	}
	return nil
}

// ResolvedUnit must come from the owner's authoritative device resolution,
// never from request fields. Anchors belong to this same device and tenant.
type ResolvedUnit struct {
	Tenant               string
	DeviceID, Generation uint
	Anchors              []string
	// Since is the earliest trigger time a detection with no source unit may have to be bound to
	// the unit at Generation: a margin past when its swap released command delivery. Zero means
	// unknown, and always is for the original unit.
	Since time.Time
}

// AdmitResolved holds one authorized unit's gate through the caller's write.
func AdmitResolved(tx *gorm.DB, unit ResolvedUnit) error {
	admitted, err := AdmitResolvedSet(tx, []ResolvedUnit{unit})
	if err == nil && !admitted[0] {
		return ErrBlocked
	}
	return err
}

// AdmitResolvedSet locks gates in ID order and returns verdicts in input order.
// Invalid bindings and infrastructure errors fail the whole check. The derived
// handle keeps tenant, shard, transaction and actor for the gate statements.
func AdmitResolvedSet(tx *gorm.DB, units []ResolvedUnit) ([]bool, error) {
	ctx := tx.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	claims, authenticated := auth.ClaimsFromContext(ctx)
	// A service token names no tenant. The data plane has authenticated the one its request names.
	service := authenticated && claims.TokenType == auth.TokenTypeService && claims.Tenant == ""
	if !ok || core.IsSystemContext(ctx) || authenticated && !service && claims.Tenant != tenant {
		return nil, ErrBlocked
	}
	scope, scoped := auth.ScopeFromContext(ctx)
	anchors := scope.Anchors()
	devices := make([]uint, 0, len(units))
	for _, unit := range units {
		if unit.Tenant != tenant ||
			(unit.Generation != 0 && deviceidentity.ValidateID(uint64(unit.Generation)) != nil) ||
			scoped && !slices.ContainsFunc(anchors, func(anchor string) bool { return slices.Contains(unit.Anchors, anchor) }) {
			return nil, ErrBlocked
		}
		devices = append(devices, unit.DeviceID)
	}
	if scoped {
		gateClaims := *claims
		gateClaims.ScopeAnchors = nil
		tx = tx.WithContext(auth.WithClaims(ctx, &gateClaims))
	}
	gates, err := lockGates(tx, devices)
	if err != nil {
		return nil, err
	}
	admitted := make([]bool, len(units))
	for i, unit := range units {
		admitted[i] = gates[unit.DeviceID].admits(unit.Generation)
	}
	return admitted, nil
}

// Owner runs against the local area's store. CloseWork is the area's
// transaction-local terminalization, supplied by its implementation slice.
type Owner struct {
	Store     *rdb.RdbManager
	CloseWork func(*gorm.DB, Binding) error
}

func (o Owner) Close(ctx context.Context, b Binding) (Receipt, error) {
	return o.apply(ctx, b, 0)
}

// Release is called only with the committed journal ID from DM's outbox.
func (o Owner) Release(ctx context.Context, b Binding, generation uint) (Receipt, error) {
	if generation != b.Next {
		return Receipt{}, ErrBlocked
	}
	return o.apply(ctx, b, generation)
}

func (o Owner) apply(ctx context.Context, b Binding, generation uint) (Receipt, error) {
	if o.Store == nil || o.Store.Microservice == nil {
		return Receipt{}, ErrUnavailable
	}
	area := o.Store.Microservice.FunctionalArea
	ack := NewReceipt(b, area, generation)
	if err := VerifyReceipt(ctx, ack, b, area, generation); err != nil {
		return Receipt{}, err
	}
	db := o.Store.DB(ctx)
	// A nested GORM transaction only releases a savepoint. Its reply would
	// let DM act on closure the outer caller could still roll back.
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return Receipt{}, gorm.ErrInvalidTransaction
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := CheckIncarnation(tx, b); err != nil {
			return err
		}
		g, err := lock(tx, b.DeviceID)
		if err != nil {
			return err
		}
		write := func(values map[string]any) error {
			result := tx.Model(&g).Updates(values)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrBlocked
			}
			return nil
		}
		same := g.Operation == b.Operation && g.Expected == b.Expected && g.Generation == b.Next && g.ClosedAt != nil
		if generation != 0 {
			if !same {
				return ErrBlocked
			}
			if g.ReleasedAt != nil {
				return nil
			}
			return write(map[string]any{"released_at": rdb.WallNowExpr(tx, time.Now)})
		}
		if g.ClosedAt != nil && g.ReleasedAt == nil {
			if !same {
				return ErrBlocked
			}
			return nil
		}
		if g.Operation == b.Operation || g.Generation != b.Expected {
			return ErrBlocked
		}
		if o.CloseWork == nil {
			return ErrUnavailable
		}
		if err := write(map[string]any{
			"operation": b.Operation, "expected": b.Expected, "generation": b.Next,
			"closed_at": rdb.WallNowExpr(tx, time.Now), "released_at": nil,
		}); err != nil {
			return err
		}
		return o.CloseWork(tx, b)
	})
	if err != nil {
		return Receipt{}, err
	}
	return ack, nil
}
