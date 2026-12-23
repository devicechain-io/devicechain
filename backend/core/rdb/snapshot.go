// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

// SnapshotOptions applies only to the outer read. Timeout defaults to five
// seconds. Zero PostgreSQL statement and lock timeouts leave the session's
// settings in effect.
type SnapshotOptions struct {
	Timeout          time.Duration
	StatementTimeout time.Duration
	LockTimeout      time.Duration
}

const defaultSnapshotTimeout = 5 * time.Second

// SnapshotTimeoutForCaller returns the remaining deadline budget, or the
// default snapshot timeout when the caller has no deadline. Use it with the
// same context so cancellation and the original deadline still apply.
func SnapshotTimeoutForCaller(ctx context.Context) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		// Zero selects the default in SnapshotOptions, even for an expired deadline.
		return max(time.Until(deadline), time.Nanosecond)
	}
	return defaultSnapshotTimeout
}

type snapshotKey struct{}

type readSnapshot struct {
	manager    *RdbManager
	base       *gorm.DB
	tx         *gorm.DB
	generation uint64
}

var errSnapshotMismatch = errors.New("rdb: read snapshot manager, placement or authority changed")

func snapshotFrom(ctx context.Context) *readSnapshot {
	s, _ := ctx.Value(snapshotKey{}).(*readSnapshot)
	return s
}

// A routing table refresh may move a tenant away and back to the same
// pool. Pin its generation too when the resolver supplies one.
func snapshotGeneration(ctx context.Context, db *gorm.DB) (uint64, error) {
	p := placementOf(db)
	tenant, ok := core.TenantFromContext(ctx)
	if p == nil || !ok {
		return 0, nil
	}
	var group int
	var generation uint64
	var err error
	if r, ok := p.resolver.(interface {
		ShardPlacement(string) (int, uint64, error)
	}); ok {
		group, generation, err = r.ShardPlacement(tenant)
	} else {
		group, err = p.resolver.ShardGroup(tenant)
	}
	if err != nil {
		return 0, err
	}
	if group != p.group {
		return 0, ErrWrongShard
	}
	return generation, nil
}

// Re-resolve placement on every entry. Tenants may share a pool, and a
// dedicated reader may share a callback registry with a different pool.
func (s *readSnapshot) matches(ctx context.Context, base *gorm.DB) bool {
	outer := s.tx.Statement.Context
	tenant, _ := core.TenantFromContext(ctx)
	want, _ := core.TenantFromContext(outer)
	claims, _ := auth.ClaimsFromContext(ctx)
	verified, _ := auth.ClaimsFromContext(outer)
	generation, err := snapshotGeneration(ctx, base)
	return err == nil && generation == s.generation &&
		tenant == want && core.IsSystemContext(ctx) == core.IsSystemContext(outer) &&
		claims == verified && base.Callback() == s.base.Callback() &&
		(base.Statement.ConnPool == s.base.Statement.ConnPool || base.Statement.ConnPool == s.tx.Statement.ConnPool)
}

// ReadSnapshot runs fn on the tenant's routed database. DB and FindPage
// called with the callback context use the same transaction.
func (m *RdbManager) ReadSnapshot(ctx context.Context, opts SnapshotOptions, fn func(context.Context, *gorm.DB) error) error {
	base := m.DB(ctx)
	if refused, ok := base.Statement.ConnPool.(refusingPool); ok {
		return refused.err
	}
	if snapshotFrom(ctx) != nil {
		return fn(ctx, base) // DB validated the manager, placement and authority.
	}
	return withReadSnapshot(ctx, m, base, opts, func(tx *gorm.DB) error {
		return fn(tx.Statement.Context, tx)
	})
}

// ReadSnapshotDB keeps the supplied pool, including dedicated evidence pools.
// Pass tx.Statement.Context to nested reads. An arbitrary existing transaction
// cannot be upgraded to a read-only repeatable read by a GORM savepoint.
func ReadSnapshotDB(ctx context.Context, base *gorm.DB, opts SnapshotOptions, fn func(*gorm.DB) error) error {
	return withReadSnapshot(ctx, nil, base, opts, fn)
}

func withReadSnapshot(ctx context.Context, m *RdbManager, base *gorm.DB, opts SnapshotOptions, fn func(*gorm.DB) error) error {
	if base.Error != nil {
		return base.Error
	}
	if s := snapshotFrom(ctx); s != nil {
		if !s.matches(ctx, base) {
			return errSnapshotMismatch
		}
		return fn(s.tx.WithContext(ctx))
	}
	if _, ok := base.Statement.ConnPool.(gorm.TxCommitter); ok {
		return errors.New("rdb: read snapshot requires a pool or a snapshot context")
	}
	generation, err := snapshotGeneration(ctx, base)
	if err != nil {
		return err
	}
	if opts.Timeout < 0 || opts.StatementTimeout < 0 || opts.LockTimeout < 0 {
		return errors.New("rdb: negative read snapshot timeout")
	}
	if opts.Timeout == 0 {
		opts.Timeout = defaultSnapshotTimeout
	}
	deadline := time.Now().Add(opts.Timeout)
	if d, ok := base.Statement.Context.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	var options []*sql.TxOptions
	switch base.Dialector.Name() {
	case "postgres":
		options = append(options, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	case "sqlite":
		// The SQLite driver needs its default transaction options.
	default:
		return fmt.Errorf("rdb: unsupported read snapshot dialect %q", base.Dialector.Name())
	}
	return base.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := snapshotTimeout(tx, "statement_timeout", opts.StatementTimeout); err != nil {
				return err
			}
			if err := snapshotTimeout(tx, "lock_timeout", opts.LockTimeout); err != nil {
				return err
			}
		}
		s := &readSnapshot{manager: m, base: base, tx: tx, generation: generation}
		return fn(tx.WithContext(context.WithValue(ctx, snapshotKey{}, s)))
	}, options...)
}

func snapshotTimeout(tx *gorm.DB, setting string, d time.Duration) error {
	if d == 0 {
		return nil
	}
	// The last argument to set_config makes this transaction-local.
	// Round up so a sub-millisecond budget never disables the timeout.
	ms := (d-1)/time.Millisecond + 1
	return tx.Exec("SELECT set_config(?, ?, true)", setting, fmt.Sprintf("%dms", ms)).Error
}

// FindPage finishes COUNT, the ordered page and its preloads in one snapshot.
// Use ListOfDB inside ReadSnapshot to compose a larger read.
func (m *RdbManager) FindPage(ctx context.Context, model Sortable, filters func(*gorm.DB) *gorm.DB, pag Pagination, dest any) (SearchResultsPagination, error) {
	var result SearchResultsPagination
	err := m.ReadSnapshot(ctx, SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
		query, page := m.ListOfDB(tx, model, filters, pag)
		if err := query.Find(dest).Error; err != nil {
			return err
		}
		result = page
		return nil
	})
	if err != nil {
		return SearchResultsPagination{}, err
	}
	return result, nil
}
