// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagereceipt

import (
	"context"
	"database/sql"
	"errors"
	"sync"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// PoolConnections is the size of each receipt pool. One is enough: a Batcher runs one write at
// a time, so a second connection would only ever sit idle.
const PoolConnections = 1

// Pools are the receipt writes' OWN database connections, one small pool per shard group,
// against the same database and role as the service's live pool.
//
// 🔴 THIS IS WHAT KEEPS A STALLED RECEIPT WRITE OFF THE ACTION PATH. Writing through the live
// pool would let a receipt insert waiting on a lock hold one of its connections until its
// timeout, and with a small pool (one connection is a legal setting) the action path's own
// reads — a connector resolution, a provider resolution — would wait behind it or fail. A
// receipt write here can only ever wait for this pool.
//
// Each pool carries the tenant scope and the erasure fence, so a receipt for a tenant being
// erased is refused exactly as it would be on the live pool. On a database that is not
// PostgreSQL (the unit tests' SQLite) there is no second pool to open and the live handle is
// used.
type Pools struct {
	live *rdb.RdbManager

	mu     sync.Mutex
	closed bool
	stores map[int]*gorm.DB
	pools  []*sql.DB
}

// NewPools builds the receipt pools over the service's live database manager. Pools open
// lazily, on the first receipt written to each shard group.
func NewPools(live *rdb.RdbManager) *Pools {
	return &Pools{live: live, stores: map[int]*gorm.DB{}}
}

// ErrUnavailable is returned when no receipt store can be reached for the context's tenant.
var ErrUnavailable = errors.New("usage receipt store is unavailable")

// DB returns a handle on the receipt pool of ctx's tenant's shard group, bound to ctx.
func (p *Pools) DB(ctx context.Context) (*gorm.DB, error) {
	if p == nil || p.live == nil {
		return nil, ErrUnavailable
	}
	placement := p.live.EvidencePlacementOf(ctx)
	base := p.live.EvidenceStores()[placement.Group]
	if base == nil || !placement.Known {
		return nil, ErrUnavailable
	}
	if base.Dialector.Name() != "postgres" {
		return p.live.DB(ctx), nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, ErrUnavailable
	}
	if db := p.stores[placement.Group]; db != nil {
		return db.WithContext(ctx), nil
	}
	db, pool, err := rdb.OpenAuxiliaryPostgres(base, PoolConnections)
	if err == nil {
		err = rdb.RegisterTenantFence(db)
	}
	if err != nil {
		if pool != nil {
			_ = pool.Close()
		}
		return nil, err
	}
	p.stores[placement.Group] = db
	p.pools = append(p.pools, pool)
	return db.WithContext(ctx), nil
}

// Close closes every receipt pool. Call it after the Batcher has been flushed.
func (p *Pools) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	var errs []error
	for _, pool := range p.pools {
		errs = append(errs, pool.Close())
	}
	p.pools, p.stores = nil, map[int]*gorm.DB{}
	return errors.Join(errs...)
}
