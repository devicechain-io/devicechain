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
	Tenant    string
	DeviceID  uint
	Expected  uint
	Operation string
}

func (b Binding) Validate(ctx context.Context) error {
	tenant, ok := core.TenantFromContext(ctx)
	id, err := uuid.Parse(b.Operation)
	if !ok || b.Tenant != tenant || deviceidentity.ValidateID(uint64(b.DeviceID)) != nil || err != nil || id == uuid.Nil || id.String() != b.Operation {
		return ErrBlocked
	}
	return nil
}

// Receipt is returned only after the owner's transaction commits. Generation
// zero acknowledges closure. A release acknowledges the exact new journal ID.
type Receipt struct {
	Binding
	Owner      string
	Generation uint
}

// Gate is the current admission record and the owner's durable reply. Retain
// the previous operation across release so a lost release reply is replayable.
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

// Take every device in ascending ID order BEFORE any work row, including
// INSERTs. A concurrent first admission and first close must contend even
// when no row exists. Never initialize a missing gate to a caller's guess.
func lock(tx *gorm.DB, device uint) (Gate, error) {
	var g Gate
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return g, gorm.ErrInvalidTransaction
	}
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok || deviceidentity.ValidateID(uint64(device)) != nil {
		return g, ErrBlocked
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Gate{TenantId: tenant, DeviceID: device}).Error; err != nil {
		return g, err
	}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND device_id = ?", tenant, device).Take(&g).Error
	return g, err
}

// Admit holds the gate until the transaction writing the work finishes.
// Supply the generation captured when the work was authorized.
func Admit(tx *gorm.DB, device, expected uint) error {
	g, err := lock(tx, device)
	if err != nil {
		return err
	}
	if g.Generation != expected || g.ClosedAt != nil && g.ReleasedAt == nil {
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
}

// AdmitResolved is for an already authorized writer. Recheck the binding
// before removing the customer scope from just the two internal gate
// statements. WithContext retains the transaction, tenant and shard fence.
// The caller keeps tx (and its audit identity) for all work rows.
func AdmitResolved(tx *gorm.DB, unit ResolvedUnit) error {
	ctx := tx.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || unit.Tenant != tenant || core.IsSystemContext(ctx) ||
		deviceidentity.ValidateID(uint64(unit.DeviceID)) != nil ||
		(unit.Generation != 0 && deviceidentity.ValidateID(uint64(unit.Generation)) != nil) {
		return ErrBlocked
	}
	claims, authenticated := auth.ClaimsFromContext(ctx)
	if authenticated && claims.Tenant != tenant {
		return ErrBlocked
	}
	if scope, scoped := auth.ScopeFromContext(ctx); scoped {
		owned := false
		for _, anchor := range scope.Anchors() {
			if slices.Contains(unit.Anchors, anchor) {
				owned = true
				break
			}
		}
		if !owned {
			return ErrBlocked
		}
		// Keep the actor and grant identifiers for the gate audit. Never
		// mutate the caller's claims or return the derived handle.
		gateClaims := *claims
		gateClaims.ScopeAnchors = nil
		tx = tx.WithContext(auth.WithClaims(ctx, &gateClaims))
	}
	return Admit(tx, unit.DeviceID, unit.Generation)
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
	if generation <= b.Expected || deviceidentity.ValidateID(uint64(generation)) != nil {
		return Receipt{}, ErrBlocked
	}
	return o.apply(ctx, b, generation)
}

func (o Owner) apply(ctx context.Context, b Binding, generation uint) (Receipt, error) {
	if err := b.Validate(ctx); err != nil {
		return Receipt{}, err
	}
	if o.Store == nil || o.Store.Microservice == nil {
		return Receipt{}, ErrUnavailable
	}
	area := o.Store.Microservice.FunctionalArea
	if area != Commands && area != Updates {
		return Receipt{}, ErrUnavailable
	}
	db := o.Store.DB(ctx)
	// A nested GORM transaction only releases a savepoint. Its reply would
	// let DM act on closure the outer caller could still roll back.
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return Receipt{}, gorm.ErrInvalidTransaction
	}
	err := db.Transaction(func(tx *gorm.DB) error {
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
		same := g.Operation == b.Operation && g.Expected == b.Expected && g.ClosedAt != nil
		if generation != 0 {
			if !same {
				return ErrBlocked
			}
			if g.ReleasedAt != nil {
				if g.Generation != generation {
					return ErrBlocked
				}
				return nil
			}
			if g.Generation != b.Expected {
				return ErrBlocked
			}
			return write(map[string]any{"generation": generation, "released_at": rdb.WallNowExpr(tx, time.Now)})
		}
		if g.Generation != b.Expected {
			return ErrBlocked
		}
		if g.ClosedAt != nil && g.ReleasedAt == nil {
			if !same {
				return ErrBlocked
			}
			return nil
		}
		if g.Operation == b.Operation {
			return ErrBlocked
		}
		if o.CloseWork == nil {
			return ErrUnavailable
		}
		if err := write(map[string]any{
			"operation": b.Operation, "expected": b.Expected,
			"closed_at": rdb.WallNowExpr(tx, time.Now), "released_at": nil,
		}); err != nil {
			return err
		}
		return o.CloseWork(tx, b)
	})
	if err != nil {
		return Receipt{}, err
	}
	return Receipt{Binding: b, Owner: area, Generation: generation}, nil
}
