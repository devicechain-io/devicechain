// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const commandEvidenceSlots = 2

var errCommandEvidenceBusy = errors.New("command evidence reader is at capacity")

type commandEvidenceStore struct {
	db   *gorm.DB
	pool *sql.DB
}

type commandEvidencePools struct {
	active atomic.Int32
	mu     sync.Mutex
	stores map[int]commandEvidenceStore
	closed bool
}

func (p *commandEvidencePools) withSlot(run func() error) error {
	if !p.trySlot() {
		return errCommandEvidenceBusy
	}
	defer p.releaseSlot()
	return run()
}

func (p *commandEvidencePools) trySlot() bool {
	if p.active.Add(1) <= commandEvidenceSlots {
		return true
	}
	p.releaseSlot()
	return false
}

func (p *commandEvidencePools) releaseSlot() { p.active.Add(-1) }

func (p *commandEvidencePools) store(group int, base *gorm.DB) (*gorm.DB, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errors.New("command evidence reader is closed")
	}
	if s, ok := p.stores[group]; ok {
		return s.db, nil
	}
	db, pool, err := rdb.OpenAuxiliaryPostgres(base, commandEvidenceSlots)
	if err != nil {
		return nil, err
	}
	if p.stores == nil {
		p.stores = make(map[int]commandEvidenceStore)
	}
	p.stores[group] = commandEvidenceStore{db: db, pool: pool}
	return db, nil
}

func (api *Api) commandControlReadTx(ctx context.Context, read func(*gorm.DB) error) error {
	return api.commandEvidence.withSlot(func() error { return api.commandControlReadOnStore(ctx, read) })
}

func (api *Api) commandControlReadOnStore(ctx context.Context, read func(*gorm.DB) error) error {
	return api.controlReadOnPlacement(ctx, api.RDB.EvidencePlacementOf(ctx), read)
}

func (api *Api) controlReadOnPlacement(ctx context.Context, placement rdb.EvidencePlacement, read func(*gorm.DB) error) error {
	base := api.RDB.EvidenceStores()[placement.Group]
	if base == nil {
		return errors.New("command evidence tenant placement is unavailable")
	}
	if base.Dialector.Name() != "postgres" {
		return api.controlReadTx(ctx, read)
	}
	db, err := api.commandEvidence.store(placement.Group, base)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(controlFactContext(ctx), 250*time.Millisecond)
	defer cancel()
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout = '40ms'").Error; err != nil {
			return err
		}
		if err := tx.Exec("SET LOCAL statement_timeout = '100ms'").Error; err != nil {
			return err
		}
		return read(tx)
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
}

// CloseCommandEvidence closes the replica's dedicated command evidence pools.
func (api *Api) CloseCommandEvidence() error {
	p := &api.commandEvidence
	p.mu.Lock()
	p.closed = true
	stores := p.stores
	p.stores = nil
	p.mu.Unlock()
	var err error
	for _, store := range stores {
		err = errors.Join(err, store.pool.Close())
	}
	return err
}
