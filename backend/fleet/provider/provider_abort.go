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
// longer works, or cannot be verified. The rotation finishes forward.
var ErrSwitchUnexcluded = errors.New("provider credential switch not excluded")

// ErrSwitchLocked refuses an abort decision: another session holds the lock
// a dcctl credential switch holds until it commits. It may be a switch whose
// COMMIT is in flight, or any session holding that lock. Retry. If it
// persists, find the session holding the lock and end it.
var ErrSwitchLocked = errors.New("provider credential switch lock held by another session")

// ErrHoldLost reports that the hold's database session or transaction ended
// with an error before the hold did. The lock may have been released while
// fn ran, so fn's decision was not excluded to the end.
var ErrHoldLost = errors.New("provider credential hold lost before it ended")

// holdLocking runs between a hold's first login and its lock. Tests only.
var holdLocking func(context.Context)

// HoldRuntimePassword runs fn while no cooperating dcctl writer can change
// this area's runtime password. It logs in with the current password, then
// takes, in an open transaction, the advisory lock RotateRuntimePassword
// holds through its ALTER ROLE and COMMIT, and keeps it until fn returns. A
// change already committed fails the login, or the second login taken under
// the lock. A dcctl change whose COMMIT is in flight holds the lock, and the
// hold refuses with ErrSwitchLocked. A dcctl change attempted during the hold
// does not get the lock (it only tries) and refuses; retried after the hold,
// it checks its receipt and lease under the lock before it commits.
//
// The lock does not bind a session that changes the password without it:
// the runtime role can ALTER its own password, and an administrator can.
// Nor does it outlive this session: if the session dies, PostgreSQL
// releases it. A caller that acts on fn's decision proves the credential
// again before anything it cannot take back. A session or transaction that
// ends in error returns ErrHoldLost.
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
	if err = tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", rdb.AdvisoryLockKey("fleet.provider.password."+area)).Scan(&held); err != nil {
		return ErrSwitchUnexcluded
	}
	if !held {
		return ErrSwitchLocked
	}
	// A change may have committed between the first login and the lock. A
	// fresh login under the lock sees it.
	again, err := d.connect(ctx, roots, rdb.AreaRoleName(d.Database, area), d.RuntimePassword)
	if err != nil {
		return ErrSwitchUnexcluded
	}
	again.Close(context.WithoutCancel(ctx))
	err = fn(ctx)
	// The lock held only if the session did, to the end.
	var one int
	if tx.QueryRow(ctx, "SELECT 1").Scan(&one) != nil || tx.Rollback(context.WithoutCancel(ctx)) != nil {
		return errors.Join(err, ErrHoldLost)
	}
	return err
}

// HoldAdoption runs fn while no cooperating dcctl writer can change the
// project's adoption key. It takes the project row lock RotateAdoption holds
// through COMMIT, without waiting (ErrSwitchLocked when another session
// holds it), and requires the current verifier under it. The transaction
// writes nothing. As with HoldRuntimePassword, a lost session returns
// ErrHoldLost, and a caller proves the key again before anything it cannot
// take back.
func (g GrantOperator) HoldAdoption(ctx context.Context, current []byte, fn func(context.Context) error) error {
	if g.Project == "" || g.Binding == "" || len(current) != 32 || fn == nil {
		return ErrSwitchUnexcluded
	}
	decided, lost := false, false
	var fnErr error
	err := g.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row providerProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id = ?", g.Project).Take(&row).Error; err != nil || row.ID != g.Project {
			if rdb.IsLockNotAvailable(err) {
				return ErrSwitchLocked
			}
			return ErrSwitchUnexcluded
		}
		if ok, err := g.receipt(tx); err != nil || !ok || !g.matchesVerifier(tx, current) {
			return ErrSwitchUnexcluded
		}
		decided = true
		fnErr = fn(ctx)
		// The lock held only if the session did, to the end, whatever fn
		// returned: a failed fn on a lost session reports both.
		if tx.Exec("SELECT 1").Error != nil {
			lost = true
			return ErrHoldLost
		}
		return fnErr
	})
	switch {
	case lost:
		return errors.Join(fnErr, ErrHoldLost)
	case decided && fnErr == nil && err != nil:
		// The commit itself failed.
		return errors.Join(err, ErrHoldLost)
	}
	return err
}
