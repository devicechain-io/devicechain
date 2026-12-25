// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

// computedConcurrency is how many computed values are written at once.
const computedConcurrency = 64

// computedRight is what is known of this service's right to publish to resolved-events.
type computedRight uint8

const (
	computedUnknown computedRight = iota // nothing has failed yet, or the broker did not answer
	computedAllowed
	computedDenied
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
// the stream refuses them, or this service has no right to publish there, which is so after an
// upgrade that left out the instance infrastructure. The second is asked of the broker once, at
// the first failure, because it looks like an outage (messaging.NatsManager.PublishDenied).
func (rp *ResolvedEventsProcessor) publishComputed(ctx context.Context) error {
	for len(rp.computed) > 0 {
		if rp.computedTo == computedDenied || rp.cfg.ResolvedWriter == nil {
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
		rp.computed = slices.Concat(again, rp.computed[len(batch):])
		if failure != nil && rp.computedTo != computedDenied {
			return fmt.Errorf("write calculated values: %w", failure)
		}
	}
	return nil
}

// refusedByStream reports whether err is an answer: the stream would not take the message.
func refusedByStream(err error) bool {
	var answer *nats.APIError
	return messaging.IsRefusal(err) || errors.Is(err, nats.ErrMaxPayload) || errors.As(err, &answer)
}

func (rp *ResolvedEventsProcessor) askComputedRight(tenant string) {
	if rp.computedTo != computedUnknown || rp.cfg.ResolvedDenied == nil {
		return
	}
	ctx, cancel := context.WithTimeout(core.WithTenant(rp.pctx(), tenant), 2*time.Second)
	defer cancel()
	denied, err := rp.cfg.ResolvedDenied(ctx)
	switch {
	case err != nil:
	case !denied:
		rp.computedTo = computedAllowed
	default:
		rp.computedTo = computedDenied
		log.Error().Msg("This service has no right to publish to resolved-events, so the values of calculated metrics with a " +
			"time function are NOT STORED until it restarts with that right. Rules and alarms go on, with these values. " +
			"Run the upgrade again with the instance infrastructure included, then restart event-processing.")
	}
}
