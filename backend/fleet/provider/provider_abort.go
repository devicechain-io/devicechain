// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/x509"
	"errors"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrSwitchUnexcluded refuses an abort decision: the current credential no
// longer works, or a switch transaction may still be open and could commit
// after any read. Both leave the rotation to finish forward.
var ErrSwitchUnexcluded = errors.New("provider credential switch not excluded")

// holdLocking runs between a hold's first login and its lock. Tests only.
var holdLocking func(context.Context)

// HoldRuntimePassword runs fn while no runtime password change of this area
// can commit. It logs in with the current password, then takes, in an open
// transaction, the same advisory lock RotateRuntimePassword takes before its
// ALTER ROLE and keeps it until fn returns. A change already committed fails
// the login, or the second login taken under the lock. A change whose
// transaction is still open, its COMMIT in flight, holds the lock. A later
// change cannot take it until fn has returned, and then checks its own
// authorization under it.
func (d InstallDatabase) HoldRuntimePassword(ctx context.Context, ca []byte, area string, fn func(context.Context) error) error {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) || fn == nil || (area != "fleet" && area != "user-management") {
		return ErrSwitchUnexcluded
	}
	conn, err := d.connect(ctx, roots, rdb.AreaRoleName(d.Database, area), d.RuntimePassword)
	if err != nil {
		return ErrSwitchUnexcluded
	}
	defer conn.Close(context.WithoutCancel(ctx))
	tx, err := conn.Begin(ctx)
	if err != nil {
		return ErrSwitchUnexcluded
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if holdLocking != nil {
		holdLocking(ctx)
	}
	var held bool
	if tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", rdb.AdvisoryLockKey("fleet.provider.password."+area)).Scan(&held) != nil || !held {
		return ErrSwitchUnexcluded
	}
	// A change may have committed between the first login and the lock. A
	// fresh login under the lock sees it.
	again, err := d.connect(ctx, roots, rdb.AreaRoleName(d.Database, area), d.RuntimePassword)
	if err != nil {
		return ErrSwitchUnexcluded
	}
	again.Close(context.WithoutCancel(ctx))
	return fn(ctx)
}

// HoldAdoption runs fn while no adoption key change of the project can
// commit. It takes the project row lock RotateAdoption takes, without
// waiting, and requires the current verifier under it. The transaction
// writes nothing.
func (g GrantOperator) HoldAdoption(ctx context.Context, current []byte, fn func(context.Context) error) error {
	if g.Project == "" || g.Binding == "" || len(current) != 32 || fn == nil {
		return ErrSwitchUnexcluded
	}
	return g.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row providerProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id = ?", g.Project).Take(&row).Error; err != nil || row.ID != g.Project {
			return ErrSwitchUnexcluded
		}
		if ok, err := g.receipt(tx); err != nil || !ok || !g.matchesVerifier(tx, current) {
			return ErrSwitchUnexcluded
		}
		return fn(ctx)
	})
}
