// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
)

// A publication that failed after it may have been sent keeps its ticket. Only the connection that
// carried it can say anything more: a round trip on that same socket means the broker has taken the
// message or never will. Either way nothing can follow, so the ticket is settled with the outcome
// unknown. After a reconnect the round trip proves nothing and the ticket is left for an operator, as
// is any ticket whose process ended without a round trip: a successor does not have its connection.

// PublishBarrier is the connection a publication went out on.
type PublishBarrier interface {
	// Clear reports a round trip on the same socket.
	Clear(context.Context) bool
	// Unprovable reports that the socket is gone, so Clear can never succeed.
	Unprovable() bool
}

// PublishFailure is how a DesiredPublisher that knows its connection reports a failed publication.
// notSent says nothing left this process.
func PublishFailure(barrier PublishBarrier, notSent bool, err error) error {
	if notSent {
		return notIssued(err)
	}
	return &uncertainPublish{err, barrier}
}

type uncertainPublish struct {
	error
	barrier PublishBarrier
}

func (e *uncertainPublish) Unwrap() error { return e.error }

type waitingTicket struct {
	work    issuerWork
	barrier PublishBarrier
}

// unsettled holds this process's uncertain publications. It is process-local on purpose: no other
// process has the connection they went out on.
type unsettled struct {
	mu      sync.Mutex
	waiting []waitingTicket
	quit    context.CancelFunc
	done    chan struct{}
}

// settleEvery is how often a waiting publication asks its connection again.
const settleEvery = 5 * time.Second

// lastSettle bounds the settling done during shutdown, so that retiring the boot still has time.
const lastSettle = 3 * time.Second

func (u *unsettled) start(settle func(context.Context)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.quit != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	u.quit, u.done = cancel, done
	go func() {
		defer close(done)
		tick := time.NewTicker(settleEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				settle(ctx)
			}
		}
	}()
}

func (u *unsettled) stop() {
	u.mu.Lock()
	quit, done := u.quit, u.done
	u.quit = nil
	u.mu.Unlock()
	if quit != nil {
		quit()
		<-done
	}
}

func (api *Api) awaitBroker(ctx context.Context, work issuerWork, barrier PublishBarrier) {
	api.unsettled.mu.Lock()
	api.unsettled.waiting = append(api.unsettled.waiting, waitingTicket{work, barrier})
	api.unsettled.mu.Unlock()
	api.SettlePublications(context.WithoutCancel(ctx))
}

// SettlePublications settles each waiting publication whose connection completes a round trip.
func (api *Api) SettlePublications(ctx context.Context) {
	api.unsettled.mu.Lock()
	waiting := slices.Clone(api.unsettled.waiting)
	api.unsettled.mu.Unlock()
	for _, w := range waiting {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		clear := w.barrier.Clear(probe)
		cancel()
		switch {
		case clear:
			tenant := core.WithTenant(ctx, w.work.TenantId)
			if err := api.issuers().finish(tenant, w.work); err != nil {
				log.Error().Err(err).Str("work", w.work.WorkID).Msg("Unable to settle an uncertain OTA publication.")
				continue
			}
			log.Warn().Str("tenant", w.work.TenantId).Str("work", w.work.WorkID).
				Msg("An uncertain OTA publication was settled: outcome unknown, nothing more can arrive.")
		case w.barrier.Unprovable():
			log.Error().Str("tenant", w.work.TenantId).Str("work", w.work.WorkID).
				Msg("An uncertain OTA publication lost its connection. Its ticket stays and blocks the device's replacement.")
		default:
			continue
		}
		api.unsettled.mu.Lock()
		api.unsettled.waiting = slices.DeleteFunc(api.unsettled.waiting, func(o waitingTicket) bool { return o.work.WorkID == w.work.WorkID })
		api.unsettled.mu.Unlock()
	}
}
