// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

// newWindows builds the empty windows that go with a new engine.
func (rp *ResolvedEventsProcessor) newWindows() {
	rp.windows = runtime.NewWindowStore(rp.registry, rp.cfg.MaxWindowBytesPerTenant,
		rp.metrics.recordWindowedMetric, func() { rp.metrics.recordLateSamples(1) })
}

// installRule gives the engine a rule the registry has just admitted. The windowed metrics of a
// profile version are filed there too and are not the engine's.
func (rp *ResolvedEventsProcessor) installRule(sr runtime.ScopedRule) {
	if sr.Windowed == nil {
		rp.engine.UpsertRule(sr.Compiled.Core)
	}
}

// removeRuleState drops what is kept under an id.
func (rp *ResolvedEventsProcessor) removeRuleState(id string) {
	rp.engine.RemoveRule(id)
	rp.windows.RemoveMatching(func(rule string) bool { return rule == id })
}

const (
	// computedConcurrency is how many computed values are written at once.
	computedConcurrency = 64
	// computedLimit is how many may wait to be written. At it they are written at once, and the loop
	// takes no more readings until some are (computedFull).
	computedLimit = 4096
	// computedRetry is how long the replay waits before it writes again.
	computedRetry = time.Second
)

// Reasons a computed value was not stored (recordComputedDropped).
const (
	computedRefused  = "refused"
	computedNoRights = "denied"
)

// publishComputed writes the values computed since the last call to resolved-events. Like a
// detection a value is written before the snapshot that covers its reading, so an error holds the
// checkpoint: the broker is away, and the same values are written again.
//
// Two failures are not that, and drop the values instead, counted, so that they hold up no alarm:
// the server refuses them for what they are, or this service has no right to publish there, which is so after an
// upgrade that left out the instance infrastructure. The second looks like an outage, so after a
// failure the broker is asked (messaging.NatsManager.PublishDenied), and values are off for good
// once it says so.
func (rp *ResolvedEventsProcessor) publishComputed(ctx context.Context) error {
	for len(rp.computed) > 0 {
		if rp.computedOff || rp.cfg.ResolvedWriter == nil {
			rp.metrics.recordComputedDropped(computedNoRights, len(rp.computed))
			rp.computed = nil
			return nil
		}
		if rp.leadershipEnabled() && !rp.heldNow() {
			return errors.New("partition ownership lost")
		}
		batch := rp.computed[:min(len(rp.computed), computedConcurrency)]
		errs := make([]error, len(batch))
		var wg sync.WaitGroup
		for i, out := range batch {
			wg.Go(func() {
				errs[i] = rp.cfg.ResolvedWriter.WriteMessages(core.WithTenant(ctx, out.Tenant),
					messaging.Message{Value: out.Payload, DedupID: out.DedupID})
			})
		}
		wg.Wait()
		var again []runtime.ComputedOutput
		var failure error
		refused := 0
		for i, err := range errs {
			switch {
			case err == nil:
			case refusedByStream(err):
				refused++
			default:
				again, failure = append(again, batch[i]), err
			}
		}
		if refused > 0 || failure != nil {
			rp.askComputedRight(batch[0].Tenant)
		}
		rp.metrics.recordComputedDropped(computedRefused, refused)
		// In place: what is to be written again goes in front of the rest, and what is done is let go.
		done := len(batch) - len(again)
		copy(rp.computed[done:], again)
		clear(rp.computed[:done])
		rp.computed = rp.computed[done:]
		if failure != nil && !rp.computedOff {
			return fmt.Errorf("write calculated values: %w", failure)
		}
	}
	return nil
}

// computedFull reports whether the loop must wait before it takes another reading. It writes first
// when the limit is reached, so it is only so while writing fails.
func (rp *ResolvedEventsProcessor) computedFull() bool { return len(rp.computed) >= computedLimit }

// awaitComputed is computedFull for the replay, which has no tick to write again on: it writes until
// there is room, once a second, for as long as this term lasts.
func (rp *ResolvedEventsProcessor) awaitComputed() error {
	for rp.computedFull() {
		ctx, cancel := context.WithTimeout(rp.pctx(), rp.checkpointTimeout())
		err := rp.publishComputed(ctx)
		cancel()
		if err == nil || !rp.computedFull() {
			return nil
		}
		if rp.leadershipEnabled() && !rp.heldNow() {
			return err
		}
		log.Warn().Err(err).Msg("The replay waits until calculated values can be stored.")
		select {
		case <-rp.pctx().Done():
			return err
		case <-time.After(computedRetry):
		}
	}
	return nil
}

// refusedByStream reports whether err is the server's final answer to this message: it is too large,
// or a bad request. Everything else passes in time: a server short of resources (5xx, the account's
// limit) or asked too often, an id still in process, a write this process holds back because the
// stream is full, a tenant without a place yet.
func refusedByStream(err error) bool {
	var answer *nats.APIError
	if !errors.As(err, &answer) {
		return errors.Is(err, nats.ErrMaxPayload)
	}
	return answer.Code == 400 && answer.ErrorCode != jsErrCodeAccountLimit && answer.ErrorCode != jsErrCodeDuplicateMsgIdInProcess
}

// jsErrCodeAccountLimit is JetStream's "resource limits exceeded for account", which it sends as a 400.
const jsErrCodeAccountLimit nats.ErrorCode = 10002

func (rp *ResolvedEventsProcessor) askComputedRight(tenant string) {
	if rp.cfg.ResolvedDenied == nil {
		return
	}
	ctx, cancel := context.WithTimeout(core.WithTenant(rp.pctx(), tenant), 2*time.Second)
	defer cancel()
	if denied, err := rp.cfg.ResolvedDenied(ctx); err == nil && denied {
		rp.computedOff = true
		log.Error().Msg("This service has no right to publish to resolved-events, so the values of calculated metrics with a " +
			"time function are NOT STORED until it restarts with that right. Rules and alarms go on, with these values. " +
			"Run the upgrade again with the instance infrastructure included, then restart event-processing.")
	}
}
