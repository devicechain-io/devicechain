// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

var (
	ErrWriterTransaction = errors.New("rollout fence: writer must supply its open transaction")
	ErrWriterBelowFloor  = errors.New("rollout fence: writer generation is missing or below the committed floor")
)

// CheckWriter runs before protected writes in the transaction that will commit
// them. The database authenticates the generation using the login that opened
// the session and locks the floor through the end of the transaction. Return
// this error from the transaction callback to abort the write.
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
	err := tx.WithContext(ctx).Exec("SELECT dc_rollout_fence.check_writer(?)", area).Error
	if postgresCode(err, "P0F01") {
		return fmt.Errorf("%w: %w", ErrWriterBelowFloor, err)
	}
	if err != nil {
		return fmt.Errorf("rollout fence: check writer: %w", err)
	}
	return nil
}

func postgresCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func (l *Ledger) evaluateInventory(ctx context.Context, tx *gorm.DB, required map[string]int64, areas []string,
	observe Observe, raise bool,
) ([]Blocker, error) {
	processes, err := observe(ctx, l.instance, areas)
	if err != nil {
		return nil, fmt.Errorf("rollout fence: observe processes: %w", err)
	}
	if processes == nil {
		processes = []Process{}
	}
	inventory, err := json.Marshal(processes)
	if err != nil {
		return nil, err
	}
	levels, err := json.Marshal(required)
	if err != nil {
		return nil, err
	}
	var result string
	err = tx.WithContext(ctx).Raw(
		"SELECT dc_rollout_fence.evaluate_inventory(?, ?::jsonb, ?::jsonb, ?, ?)::text",
		l.instance, string(levels), string(inventory), l.lifetime.Milliseconds(), raise,
	).Row().Scan(&result)
	if postgresCode(err, "P0F02") {
		return nil, fmt.Errorf("%w: %w", ErrLowerFloor, err)
	}
	if err != nil {
		return nil, fmt.Errorf("rollout fence: evaluate process inventory: %w", err)
	}
	var blockers []Blocker
	if err := json.Unmarshal([]byte(result), &blockers); err != nil {
		return nil, fmt.Errorf("rollout fence: decode blockers: %w", err)
	}
	return blockers, nil
}
