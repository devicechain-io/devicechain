// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"

	dccore "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventidentity/eventid"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
)

// The time window averages, published for the history and the live state.
//
// Each event with averages gives one message: the event itself with only its averages as
// readings, named by the id the event is stored under. The messages wait in memory and are
// delivered before the checkpoint that covers their event is saved, so a crash repeats them (same
// id, same values) and never loses one.
//
// The stream is optional. While it does not exist the averages are counted and dropped, and rules
// go on reading them. A stream that exists and does not take them stops the checkpoint instead.

const (
	// maxWaitingAverages is how many bytes may wait before a checkpoint is made early. At 1,200
	// averages a second and a checkpoint every 10 seconds about 4 MiB wait.
	maxWaitingAverages = 8 << 20
	// averageOverhead is what a waiting message costs beside its body.
	averageOverhead = 256
	averageWindow   = 256
	// missingStreamRetry is how often an absent stream is looked for again. Turning the feature on
	// does not restart this service.
	missingStreamRetry = time.Minute
	// refusedRetry spaces the early checkpoints while the stream refuses.
	refusedRetry = time.Second
)

// AverageStream is the way to the calculated averages stream, shared by a process's partitions.
type AverageStream struct {
	// Exists reports whether the broker has the stream now.
	Exists func(ctx context.Context) (bool, error)
	// Open builds the writer. It is called once, when the stream exists.
	Open func() (messaging.AsyncWriter, error)

	mu     sync.Mutex
	writer messaging.AsyncWriter
}

// NewAverageStream is the calculated averages stream on nmgr's broker.
func NewAverageStream(nmgr *messaging.NatsManager) *AverageStream {
	return &AverageStream{
		Exists: func(ctx context.Context) (bool, error) {
			_, err := nmgr.StreamFirstSequence(ctx, streams.CalculatedAverages)
			if errors.Is(err, nats.ErrStreamNotFound) {
				return false, nil
			}
			return err == nil, err
		},
		Open: func() (messaging.AsyncWriter, error) {
			return nmgr.NewAsyncWriter(streams.CalculatedAverages, messaging.WriterAverages, averageWindow, false)
		},
	}
}

// open returns the writer, or nil when the stream does not exist.
func (s *AverageStream) open(ctx context.Context) (messaging.AsyncWriter, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writer != nil {
		return s.writer, nil
	}
	if ok, err := s.Exists(ctx); err != nil || !ok {
		return nil, err
	}
	w, err := s.Open()
	if err != nil {
		return nil, err
	}
	s.writer = w
	return w, nil
}

type waitingAverage struct {
	tenant string
	msg    messaging.Message
}

// waitingAverages is what one partition has not delivered yet. Loop-owned.
type waitingAverages struct {
	msgs  []waitingAverage
	bytes int
	// refusedAt is when the stream last refused, missingAt when it was last found absent.
	refusedAt, missingAt time.Time
}

func (w *waitingAverages) clear() { w.msgs, w.bytes = nil, 0 }

// keep drops the messages keep says no to, and returns how many.
func (w *waitingAverages) keep(keep func(i int) bool) int {
	kept, bytes := w.msgs[:0], 0
	for i, m := range w.msgs {
		if keep(i) {
			kept, bytes = append(kept, m), bytes+len(m.msg.Value)+averageOverhead
		}
	}
	n := len(w.msgs) - len(kept)
	clear(w.msgs[len(kept):])
	w.msgs, w.bytes = kept, bytes
	return n
}

// bufferAverages queues the averages of one event.
func (rp *ResolvedEventsProcessor) bufferAverages(tenant string, seq uint64, event *resolvedevent.ResolvedEvent,
	derived []resolvedevent.ResolvedMeasurementsEntry) {
	if rp.AverageStream == nil || len(derived) == 0 {
		return
	}
	id, err := eventid.OfResolved(tenant, event)
	var value []byte
	if err == nil {
		out := *event
		out.Averages = nil
		out.AverageOf = &resolvedevent.PAverageOf{EventId: id, StreamSeq: seq}
		out.Payload = &resolvedevent.ResolvedMeasurementsPayload{Entries: derived}
		value, err = resolvedevent.MarshalResolvedEvent(&out)
	}
	if err != nil { // the event itself was read from the stream, so a retry would fail the same way
		log.Error().Err(err).Str("tenant", tenant).Uint64("seq", seq).Msg("Cannot publish the averages of an event.")
		rp.metrics.recordAverages(averagesUnreadable, 1)
		return
	}
	rp.waiting.msgs = append(rp.waiting.msgs, waitingAverage{tenant,
		messaging.Message{Value: value, DedupID: hex.EncodeToString(id)}})
	rp.waiting.bytes += len(value) + averageOverhead
}

// averagesFull is whether so much waits that a checkpoint is due now.
func (rp *ResolvedEventsProcessor) averagesFull() bool {
	return rp.waiting.bytes >= maxWaitingAverages && rp.clock.Now().Sub(rp.waiting.refusedAt) >= refusedRetry
}

// publishAverages delivers what waits. After an error the undelivered rest still waits.
func (rp *ResolvedEventsProcessor) publishAverages(ctx context.Context) error {
	if len(rp.waiting.msgs) == 0 {
		return nil
	}
	if rp.waiting.bytes >= maxWaitingAverages {
		rp.metrics.recordAverageCheckpoint()
	}
	now := rp.clock.Now()
	if !rp.waiting.missingAt.IsZero() && now.Sub(rp.waiting.missingAt) < missingStreamRetry {
		rp.dropAverages()
		return nil
	}
	w, err := rp.AverageStream.open(ctx)
	if err == nil && w != nil {
		if err = rp.sendAverages(ctx, w); err == nil {
			rp.waiting.missingAt = time.Time{}
			return nil
		}
		// The stream may have been deleted since it was opened. The publish error does not say.
		if ok, existsErr := rp.AverageStream.Exists(ctx); existsErr == nil && !ok {
			w, err = nil, nil
		}
	}
	if err != nil {
		rp.waiting.refusedAt = now
		rp.metrics.recordCheckpointFailure(checkpointStagePublish)
		log.Error().Err(err).Int("waiting", len(rp.waiting.msgs)).
			Msg("The calculated averages stream does not take new averages; deferring checkpoint (will retry).")
		return fmt.Errorf("averages: %w", err)
	}
	log.Warn().Int("not_stored", len(rp.waiting.msgs)).
		Msg("The calculated averages stream does not exist, so averages are not stored or shown. Rules still use them.")
	rp.waiting.missingAt = now
	rp.dropAverages()
	return nil
}

func (rp *ResolvedEventsProcessor) dropAverages() {
	rp.metrics.recordAverages(averagesNoStream, len(rp.waiting.msgs))
	rp.waiting.clear()
}

func (rp *ResolvedEventsProcessor) sendAverages(ctx context.Context, w messaging.AsyncWriter) error {
	// The outcomes belong to this pass: one that arrives after ctx ended changes nothing.
	acked := make([]atomic.Bool, len(rp.waiting.msgs))
	var failure atomic.Pointer[error]
	for i := range rp.waiting.msgs {
		if failure.Load() != nil {
			break
		}
		if rp.leadershipEnabled() && !rp.heldNow() {
			lost := errors.New("partition ownership lost")
			failure.CompareAndSwap(nil, &lost)
			break
		}
		m := rp.waiting.msgs[i]
		w.Submit(dccore.WithTenant(ctx, m.tenant), []messaging.Message{m.msg}, func(err error) {
			if err != nil {
				failure.CompareAndSwap(nil, &err)
				return
			}
			acked[i].Store(true)
		})
	}
	err := w.Settle(ctx)
	if failed := failure.Load(); failed != nil {
		err = *failed
	}
	rp.metrics.recordAverages(averagesPublished, rp.waiting.keep(func(i int) bool { return !acked[i].Load() }))
	return err
}
