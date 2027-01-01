// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var (
	ErrYield = errors.New("Parquet turn unavailable")
	ErrPaced = errors.New("Parquet request paced")
)

// Pod is shared by all export workers in one process. Each callback must
// finish a single checkout (including closing rows) before it returns.
type Pod struct {
	metrics     *Metrics
	pressure    func() bool
	read, state sync.Mutex
}

func NewPod(pressure func() bool) *Pod { return &Pod{pressure: pressure} }

// Next requires a system handle with a cancellable worker context. Each call
// takes one fresh candidate in Due order. Join all work before returning.
// Start the local deadline before Claim so lock waits consume the turn.
func (p *Pod) Next(db *gorm.DB, owner string, work func(*Turn, model.ParquetRun) error) error {
	if !core.IsSystemContext(db.Statement.Context) {
		return core.ErrNoTenant
	}
	if p.pressure == nil || p.pressure() || !p.state.TryLock() {
		return ErrYield
	}
	ctx, cancel := turnContext(db.Statement.Context)
	defer cancel()
	run, err := p.claim(ctx, db, owner)
	if err != nil || run == nil {
		return err
	}
	ctx = core.WithTenant(core.WithoutSystemContext(ctx), run.TenantId)
	turn := p.turn(ctx, run.TenantId)
	if err := turn.ready(); err != nil {
		return err
	}
	return work(turn, *run)
}

func (p *Pod) claim(ctx context.Context, db *gorm.DB, owner string) (*model.ParquetRun, error) {
	defer p.state.Unlock()
	sys := db.WithContext(ctx)
	now, err := rdb.WallNow(sys, time.Now)
	if err != nil {
		return nil, err
	}
	due, err := (model.ParquetClaims{DB: sys}).Due(now, 1)
	if err != nil || len(due) == 0 {
		return nil, err
	}
	tenant := core.WithTenant(core.WithoutSystemContext(ctx), due[0])
	return (model.ParquetClaims{DB: db.WithContext(tenant)}).Claim(owner)
}

// Leave time to close the encoder, freeze the part and verify delivery.
const partReserve = 35 * time.Second

func turnContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, model.ParquetTurn)
}

type Turn struct {
	probe     bool
	pod       *Pod
	ctx       context.Context
	tenant    string
	limiter   *core.TenantRateLimiter
	send      sync.Mutex
	requests  int
	remaining int64
}

func (p *Pod) turn(ctx context.Context, tenant string) *Turn {
	turn := &Turn{
		pod:       p,
		ctx:       ctx,
		tenant:    tenant,
		limiter:   core.NewTenantRateLimiter(core.StaticCeiling(4, 1)),
		remaining: 64 << 20,
	}
	// Leave one pacing interval across a handoff, even to another replica.
	turn.limiter.Allow(tenant)
	return turn
}

func (t *Turn) ready() error {
	// A timer may be due before the cancellation goroutine runs.
	deadline, bounded := t.ctx.Deadline()
	if !bounded || t.ctx.Err() != nil || t.pod.pressure() || !time.Now().Before(deadline) {
		return ErrYield
	}
	return nil
}

func (t *Turn) Read(fn func(context.Context) error) error {
	return t.checkout(&t.pod.read, fn)
}

func (t *Turn) State(fn func(context.Context) error) error {
	return t.checkout(&t.pod.state, fn)
}

func (t *Turn) checkout(slot *sync.Mutex, fn func(context.Context) error) error {
	if !slot.TryLock() {
		return ErrYield
	}
	defer slot.Unlock()
	if err := t.ready(); err != nil {
		return err
	}
	return fn(t.ctx)
}

// Caller holds send. This check never consumes a reservation.
func (t *Turn) fits(requests int, sendBytes, receiveBytes int64) bool {
	return t.requests <= 60-requests && sendBytes >= 0 && receiveBytes >= 0 &&
		sendBytes <= t.remaining && receiveBytes <= t.remaining-sendBytes
}

// Attempt reserves both payload bounds before a single transport attempt.
// Include probes, retries and verification. Disable transparent retries and
// redirects, enforce the response cap and consume/close it inside send.
// Failed or short transfers never refund the reservation.
func (t *Turn) Attempt(sendBytes, receiveBytes int64, send func(context.Context) error) error {
	if !t.send.TryLock() {
		return ErrYield
	}
	defer t.send.Unlock()
	if err := t.ready(); err != nil {
		return err
	}
	if !t.fits(1, sendBytes, receiveBytes) {
		return ErrYield
	}
	if t.probe {
		if err := t.limiter.Wait(t.ctx, t.tenant); err != nil {
			return ErrYield
		}
	} else if !t.limiter.Allow(t.tenant) {
		return ErrPaced
	}
	t.requests++
	t.remaining -= sendBytes + receiveBytes
	return send(t.ctx)
}

// RetryDelay takes the zero-based failure step and an independent sample
// in [0,1]. Persist the resulting next retry through Transition.
func RetryDelay(step int, sample float64) time.Duration {
	base := min(time.Hour, (30*time.Second)<<min(max(step, 0), 7))
	return min(time.Hour, base+time.Duration(float64(base/4)*min(max(sample, 0), 1)))
}
