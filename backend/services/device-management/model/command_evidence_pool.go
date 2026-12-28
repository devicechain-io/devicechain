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
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const commandEvidenceSlots = 2

// commandEvidenceSlotWait is the longest an enqueue-time read waits for a slot, whatever its context allows.
// A slot is held for one transaction, so this is a turn or two of the line, and it is a small part of the
// campaign allowance a write spends on evidence (500ms for all its reads).
const commandEvidenceSlotWait = 100 * time.Millisecond

// commandEvidenceMaxQueued bounds the enqueue-time reads queued for the turn and a slot, so a burst
// beyond it is refused at once.
const commandEvidenceMaxQueued = 8

var errCommandEvidenceBusy = errors.New("command evidence reader is at capacity")

// commandEvidenceSlotTotal counts the reads that may wait (enqueue-time coverage, and the bulk
// configuration lines of a tenant with claims) by how they got a slot: immediate,
// waited, or busy (refused, none came free in time or the queue was full). Both busy and a broken store end
// as CLAIM_STORE_UNAVAILABLE in the journal; only this counter says which. The readiness probe, the relay
// and the other attribute writers are not counted here: they never wait.
var commandEvidenceSlotTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "dc_command_evidence_slot_total",
	Help: "Enqueue-time command evidence reads by how they got a slot: immediate, waited, or busy.",
}, []string{"outcome"})

type commandEvidenceStore struct {
	db   *gorm.DB
	pool *sql.DB
}

type commandEvidencePools struct {
	once   sync.Once
	slots  chan struct{}
	turn   chan struct{} // one waiting read at a time may take a slot by waiting; the other slot stays free for readers that never wait
	queued atomic.Int32
	mu     sync.Mutex
	stores map[int]commandEvidenceStore
	closed bool
}

func (p *commandEvidencePools) line() chan struct{} {
	p.once.Do(func() {
		p.slots = make(chan struct{}, commandEvidenceSlots)
		p.turn = make(chan struct{}, 1)
	})
	return p.slots
}

// withSlot refuses at once when both slots are taken: the readiness probe, the relay and the direct
// writers use it, and none may wait.
func (p *commandEvidencePools) withSlot(run func() error) error {
	if !p.trySlot() {
		return errCommandEvidenceBusy
	}
	defer p.releaseSlot()
	return run()
}

// withSlotWithin is for the enqueue-time read and for the bulk configuration lines of a tenant with
// claims. Such reads hold at most one of the slots between them (the "turn"), so a slot always remains for the readers that never wait. A read takes the turn and then a slot,
// waiting for each as long as ctx lives and no longer than commandEvidenceSlotWait in all, and at most
// commandEvidenceMaxQueued reads may be queued: the rest are refused at once. A refusal is
// errCommandEvidenceBusy alone, never the context's error: it is capacity, not time. A context that ended is
// refused before run, and both the slot and the turn are returned however run ends, a panic included.
func (p *commandEvidencePools) withSlotWithin(ctx context.Context, run func() error) error {
	p.line()
	if p.queued.Add(1) > commandEvidenceMaxQueued {
		p.queued.Add(-1)
		return p.busy()
	}
	defer p.queued.Add(-1)
	timer := time.NewTimer(commandEvidenceSlotWait)
	defer timer.Stop()
	deadline := commandEvidenceNow().Add(commandEvidenceSlotWait)
	waitedTurn, ok := acquire(ctx, p.turn, timer)
	if !ok {
		return p.busy()
	}
	defer func() { <-p.turn }()
	waitedSlot, ok := acquire(ctx, p.slots, timer)
	if !ok {
		return p.busy()
	}
	defer p.releaseSlot()
	// One absolute cutoff, read after the slot is in hand: a slot that came free after it, or a reader
	// that was descheduled past it, is refused here rather than starting SQL late.
	if !commandEvidenceNow().Before(deadline) {
		return p.busy()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if waitedTurn || waitedSlot {
		commandEvidenceSlotTotal.WithLabelValues("waited").Inc()
	} else {
		commandEvidenceSlotTotal.WithLabelValues("immediate").Inc()
	}
	return run()
}

// acquire takes a place in ch at once if one is free, and otherwise waits for one until ctx ends or the
// timer fires. waited says it had to wait.
func acquire(ctx context.Context, ch chan struct{}, timer *time.Timer) (waited, ok bool) {
	select {
	case ch <- struct{}{}:
		return false, true
	default:
	}
	select {
	case ch <- struct{}{}:
		return true, true
	case <-ctx.Done():
	case <-timer.C:
	}
	return true, false
}

// commandEvidenceNow is the clock the queue cutoff is read from; tests replace it.
var commandEvidenceNow = time.Now

func (p *commandEvidencePools) busy() error {
	commandEvidenceSlotTotal.WithLabelValues("busy").Inc()
	return errCommandEvidenceBusy
}

func (p *commandEvidencePools) trySlot() bool {
	select {
	case p.line() <- struct{}{}:
		return true
	default:
		return false
	}
}

func (p *commandEvidencePools) releaseSlot() { <-p.line() }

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

// commandControlWaitTx is commandControlReadTx for the enqueue-time evidence read, which a campaign tick
// shares with every other tenant's: it takes its turn for a slot within its own deadline instead of being
// refused at once. The readiness probe and the relay keep the immediate refusal.
func (api *Api) commandControlWaitTx(ctx context.Context, read func(*gorm.DB) error) error {
	return api.commandEvidence.withSlotWithin(ctx, func() error { return api.commandControlReadOnStore(ctx, read) })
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
	// Connecting comes before the budget: the 250 ms is for the read.
	return rdb.ReadOnConnection(controlFactContext(ctx), db, rdb.AuxiliaryConnectLimit, 250*time.Millisecond, func(conn *gorm.DB) error {
		return conn.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL lock_timeout = '40ms'").Error; err != nil {
				return err
			}
			if err := tx.Exec("SET LOCAL statement_timeout = '100ms'").Error; err != nil {
				return err
			}
			return read(tx)
		}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	})
}

// OpenCommandEvidence opens the evidence pools at startup and starts their first connections,
// without waiting for them.
func (api *Api) OpenCommandEvidence() {
	for group, base := range api.RDB.EvidenceStores() {
		if base.Dialector.Name() != "postgres" {
			continue
		}
		db, err := api.commandEvidence.store(group, base)
		if err != nil {
			log.Warn().Err(err).Int("group", group).Msg("Opening a command evidence pool")
			continue
		}
		rdb.ConnectInBackground(db)
	}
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
