// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// ArmGuardV118 installs one frozen owner snapshot. The migration marker may
// be lost after commit, so an exact ARMED catalog is already a success.
// Never repair an unexpected body, disabled companion or weakened constraint.
func ArmGuardV118(db *gorm.DB, id string, guard GuardContract, lock, install string) error {
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	ctx, cancel := context.WithTimeout(db.Statement.Context, 30*time.Second)
	defer cancel()
	// Wait briefly rather than NOWAIT: on a busy table some short writer
	// almost always holds ROW EXCLUSIVE, so NOWAIT would rarely acquire.
	// The short lock_timeout bounds how long the queued request can stall
	// the hot path behind it, and a long writer makes the attempt retry.
	err := retryGuardLock(ctx, func() error {
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, ddl := range []string{"SET LOCAL lock_timeout = '200ms'", "SET LOCAL statement_timeout = '10s'", lock} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			state, err := guard.Inspect(tx)
			if err != nil || state == GuardArmed {
				return err
			}
			if state != GuardDormant {
				return fmt.Errorf("unexpected guard before arm (%s)", state)
			}
			if err := tx.Exec(install).Error; err != nil {
				return err
			}
			state, err = guard.Inspect(tx)
			if err != nil {
				return err
			}
			if state != GuardArmed {
				return fmt.Errorf("unexpected guard after arm (%s)", state)
			}
			return nil
		})
	})
	if err != nil {
		return fmt.Errorf("%s migration %s (%s): %w", guard.Schema, id, lock, err)
	}
	return nil
}

func retryGuardLock(ctx context.Context, attempt func() error) error {
	for n := 1; ; n++ {
		err := attempt()
		if n == 3 || (!rdb.IsLockNotAvailable(err) && !rdb.IsDeadlock(err)) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100*time.Millisecond + rand.N(200*time.Millisecond)):
		}
	}
}
