// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// PendingRaise is the durable operation and target for one affected area.
type PendingRaise struct {
	Epoch  int64 `json:"epoch"`
	Target int64 `json:"target"`
}

var (
	ErrRaiseEpoch            = errors.New("rollout fence: conflicting or stale raise epoch")
	ErrGuardsNotAcknowledged = errors.New("rollout fence: guards not acknowledged")
	ErrWriterPending         = errors.New("rollout fence: writer must wait for the pending raise")
)

type guardGap struct {
	Area  string
	Guard string
}

type guardAcknowledgementsError struct {
	epoch   int64
	missing []guardGap
}

func (e *guardAcknowledgementsError) Error() string {
	missing := make([]string, 0, len(e.missing))
	for _, gap := range e.missing {
		if gap.Guard == "" {
			missing = append(missing, gap.Area+" (no guards registered)")
		} else {
			missing = append(missing, gap.Area+"/"+gap.Guard)
		}
	}
	if len(missing) == 0 {
		return fmt.Sprintf("%s for epoch %d", ErrGuardsNotAcknowledged, e.epoch)
	}
	return fmt.Sprintf("%s for epoch %d: %s", ErrGuardsNotAcknowledged, e.epoch, strings.Join(missing, ", "))
}

func (e *guardAcknowledgementsError) Unwrap() error { return ErrGuardsNotAcknowledged }

// RegisterWriteGuard installs a named, always-enabled CheckWriter trigger on
// a permanent standalone table, in a transaction run by the fence owner.
// Only the owner may alter the protected table or acknowledge its guard.
func RegisterWriteGuard(ctx context.Context, tx pgx.Tx, area, name string, table pgx.Identifier) error {
	_, err := tx.Exec(ctx, "SELECT dc_rollout_fence.register_guard($1, $2, $3::text::regclass)",
		area, name, table.Sanitize())
	return epochError(err)
}

// AcknowledgeWriteGuard verifies the installed trigger against the pending
// epoch. Prepare already drained admitted writers under the area's lock.
func AcknowledgeWriteGuard(ctx context.Context, tx pgx.Tx, epoch int64, area, name string) error {
	_, err := tx.Exec(ctx, "SELECT dc_rollout_fence.acknowledge_guard($1, $2, $3)", epoch, area, name)
	return epochError(err)
}

// AbortRaise clears a pending operation without lowering any committed floor.
// The caller must hold the instance operation lease.
func (l *Ledger) AbortRaise(ctx context.Context, epoch int64) error {
	if l.db.Dialector.Name() != "postgres" || epoch <= 0 {
		return errors.New("rollout fence: PostgreSQL and a positive epoch required")
	}
	return retryRaise(ctx, func(ctx context.Context) error {
		return epochError(l.db.WithContext(ctx).Exec("SELECT dc_rollout_fence.abort_raise(?)", epoch).Error)
	})
}

func epochError(err error) error {
	switch {
	case postgresCode(err, "P0F03"):
		return fmt.Errorf("%w: %w", ErrRaiseEpoch, err)
	case postgresCode(err, "P0F04"):
		return fmt.Errorf("%w: %w", ErrGuardsNotAcknowledged, err)
	default:
		return err
	}
}

func (l *Ledger) floorState(db *gorm.DB, areas []string) (map[string]int64, map[string]PendingRaise, error) {
	if db.Dialector.Name() != "postgres" {
		floors, err := l.floors(db, areas)
		return floors, nil, err
	}
	var rows []struct {
		Area  string
		Level int64
		PendingRaise
	}
	if err := db.Raw("SELECT * FROM dc_rollout_fence.read_floor_state(?)", l.instance).Scan(&rows).Error; err != nil {
		return nil, nil, fmt.Errorf("rollout fence: read floor state: %w", err)
	}
	floors := make(map[string]int64, len(rows))
	pending := make(map[string]PendingRaise)
	for _, row := range rows {
		if len(areas) == 0 || slices.Contains(areas, row.Area) {
			floors[row.Area] = row.Level
			if row.Epoch != 0 {
				pending[row.Area] = row.PendingRaise
			}
		}
	}
	return floors, pending, nil
}

const guardWait = 3 * time.Second

func (l *Ledger) waitForGuards(ctx context.Context, epoch int64) error {
	return waitForGuardAcks(ctx, epoch, guardWait, 100*time.Millisecond, func(ctx context.Context) ([]guardGap, error) {
		var gaps []guardGap
		err := l.db.WithContext(ctx).Raw("SELECT * FROM dc_rollout_fence.guard_gaps(?)", epoch).Scan(&gaps).Error
		return gaps, err
	})
}

func waitForGuardAcks(ctx context.Context, epoch int64, wait, interval time.Duration, gaps func(context.Context) ([]guardGap, error)) error {
	bounded, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var missing []guardGap
	for {
		next, err := gaps(bounded)
		if err == nil {
			missing = next
			if len(missing) == 0 {
				return nil
			}
		} else if bounded.Err() == nil {
			return err
		}
		select {
		case <-bounded.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return &guardAcknowledgementsError{epoch: epoch, missing: missing}
		case <-ticker.C:
		}
	}
}
