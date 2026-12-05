// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// DefaultHeartbeatLifetime is the evidence validity window for the operator
// and for registrars that participate in the live fence.
const DefaultHeartbeatLifetime = time.Minute

// NewOperatorLedger uses an existing connection pool authenticated as the
// instance's fence operator. The caller owns the pool.
func NewOperatorLedger(db *sql.DB, instance string) (*Ledger, error) {
	if db == nil {
		return nil, errors.New("rollout fence: operator database pool required")
	}
	gormDB, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, err
	}
	return NewLedger(gormDB, instance, DefaultHeartbeatLifetime)
}

var (
	ErrWriterTransaction = errors.New("rollout fence: writer must supply its outermost open transaction")
	ErrWriterBelowFloor  = errors.New("rollout fence: writer generation is missing or below the committed floor")
	ErrWritersBusy       = errors.New("rollout fence: writers busy, retry the raise")
)

// CheckWriter runs before protected writes in the transaction that will commit
// them. Call it in the outermost transaction, before opening any savepoint or
// nested GORM transaction. The database authenticates the generation using the
// session login and locks the area's floor through commit. Return an error from
// the transaction callback to abort the write.
func CheckWriter(ctx context.Context, tx *gorm.DB, area string) error {
	if tx == nil || tx.Statement == nil {
		return ErrWriterTransaction
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return ErrWriterTransaction
	}
	if tx.Dialector.Name() != "postgres" || area == "" {
		return errors.New("rollout fence: a PostgreSQL transaction and area are required")
	}
	// PostgreSQL rejects snapshot export inside a subtransaction. Check this
	// before taking the row lock, even if the outer transaction already holds it.
	err := tx.WithContext(ctx).Exec(checkWriterQuery, area).Error
	if postgresCode(err, "25001") {
		return fmt.Errorf("%w: %w", ErrWriterTransaction, err)
	}
	if postgresCode(err, "P0F01") {
		return fmt.Errorf("%w: %w", ErrWriterBelowFloor, err)
	}
	if postgresCode(err, "P0F05") {
		return fmt.Errorf("%w: %w", ErrWriterPending, err)
	}
	if err != nil {
		return fmt.Errorf("rollout fence: check writer: %w", err)
	}
	return nil
}

const checkWriterQuery = "SELECT dc_rollout_fence.check_writer(?) FROM pg_catalog.pg_export_snapshot()"

func postgresCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

const (
	raiseAttempts = 3
	raiseDeadline = 3 * time.Second
	statusQuery   = "SELECT dc_rollout_fence.inventory_blockers(?, ?::jsonb, ?::jsonb, ?)::text"
	commitQuery   = "SELECT dc_rollout_fence.commit_raise(?, ?, ?::jsonb, ?)::text"
)

func retryRaise(ctx context.Context, attempt func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, raiseDeadline)
	defer cancel()
	var busy error
	for range raiseAttempts {
		if err := ctx.Err(); err != nil {
			if busy != nil && errors.Is(err, context.DeadlineExceeded) {
				break
			}
			return err
		}
		err := attempt(ctx)
		if !postgresCode(err, "55P03") {
			return err
		}
		busy = err
	}
	return fmt.Errorf("%w: %w", ErrWritersBusy, busy)
}

func (l *Ledger) raisePostgres(ctx context.Context, required map[string]int64, areas []string, observe Observe) ([]Blocker, error) {
	epoch, blockers, err := l.preparePostgres(ctx, required, areas, observe)
	if err != nil || len(blockers) != 0 || epoch == 0 {
		return blockers, err
	}
	if err := l.waitForGuards(ctx, epoch); err != nil {
		return nil, err
	}
	processes, err := l.observePostgres(ctx, l.db.WithContext(ctx), slices.Sorted(maps.Keys(required)), observe)
	if err != nil {
		return nil, err
	}
	inventory, err := marshalInventory(processes)
	if err != nil {
		return nil, err
	}
	var result string
	err = retryRaise(ctx, func(ctx context.Context) error {
		return l.db.WithContext(ctx).Raw(commitQuery, l.instance, epoch, inventory, l.lifetime.Milliseconds()).Row().Scan(&result)
	})
	return decodeInventoryResult(result, err)
}

func (l *Ledger) preparePostgres(ctx context.Context, required map[string]int64, areas []string, observe Observe) (int64, []Blocker, error) {
	floors, err := l.floors(l.db.WithContext(ctx), areas)
	if err != nil {
		return 0, nil, err
	}
	removeCommitted(required, floors)
	if len(required) == 0 {
		return 0, nil, nil
	}
	areas = slices.Sorted(maps.Keys(required))
	processes, err := l.observePostgres(ctx, l.db.WithContext(ctx), areas, observe)
	if err != nil {
		return 0, nil, err
	}
	inventory, err := marshalInventory(processes)
	if err != nil {
		return 0, nil, err
	}
	levels, err := json.Marshal(required)
	if err != nil {
		return 0, nil, err
	}
	var epoch int64
	var result string
	err = retryRaise(ctx, func(ctx context.Context) error {
		return l.db.WithContext(ctx).Raw("SELECT epoch, blockers::text FROM dc_rollout_fence.prepare_raise(?, ?::jsonb, ?::jsonb, ?)",
			l.instance, string(levels), inventory, l.lifetime.Milliseconds()).Row().Scan(&epoch, &result)
	})
	blockers, err := decodeInventoryResult(result, err)
	return epoch, blockers, err
}

func removeCommitted(required, floors map[string]int64) {
	for area, level := range required {
		if floors[area] >= level {
			delete(required, area)
		}
	}
}

func (l *Ledger) statusPostgres(ctx context.Context, required map[string]int64, areas []string, observe Observe) (Status, error) {
	var status Status
	err := l.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		status.Blockers, err = l.evaluateInventory(ctx, tx, required, areas, observe, statusQuery)
		if err != nil {
			return err
		}
		status.Floors, status.Pending, err = l.floorState(tx, areas)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return Status{}, err
	}
	return status, nil
}

func (l *Ledger) evaluateInventory(ctx context.Context, tx *gorm.DB, required map[string]int64, areas []string,
	observe Observe, query string,
) ([]Blocker, error) {
	processes, err := l.observePostgres(ctx, tx, areas, observe)
	if err != nil {
		return nil, err
	}
	return l.evaluateProcesses(ctx, tx, required, processes, query)
}

func (l *Ledger) observePostgres(ctx context.Context, db *gorm.DB, areas []string, observe Observe) ([]Process, error) {
	evidence, err := l.readEvidence(db, areas)
	if err != nil {
		return nil, err
	}
	processes, err := observe(ctx, l.instance, areas, evidence)
	if err != nil {
		return nil, fmt.Errorf("rollout fence: observe processes: %w", err)
	}
	return processes, nil
}

func (l *Ledger) evaluateProcesses(ctx context.Context, tx *gorm.DB, required map[string]int64, processes []Process,
	query string,
) ([]Blocker, error) {
	inventory, err := marshalInventory(processes)
	if err != nil {
		return nil, err
	}
	levels, err := json.Marshal(required)
	if err != nil {
		return nil, err
	}
	var result string
	err = tx.WithContext(ctx).Raw(query, l.instance, string(levels), inventory, l.lifetime.Milliseconds()).Row().Scan(&result)
	return decodeInventoryResult(result, err)
}

func marshalInventory(processes []Process) (string, error) {
	if processes == nil {
		processes = []Process{}
	}
	inventory, err := json.Marshal(processes)
	return string(inventory), err
}

func decodeInventoryResult(result string, err error) ([]Blocker, error) {
	if postgresCode(err, "P0F02") {
		return nil, fmt.Errorf("%w: %w", ErrLowerFloor, err)
	}
	if err != nil {
		return nil, fmt.Errorf("rollout fence: evaluate process inventory: %w", epochError(err))
	}
	var blockers []Blocker
	if err := json.Unmarshal([]byte(result), &blockers); err != nil {
		return nil, fmt.Errorf("rollout fence: decode blockers: %w", err)
	}
	return blockers, nil
}
