// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"errors"
	"time"

	"github.com/nats-io/nats.go"
)

// A direct read has the same immutable identity as a pull, but no ack
// subject. Settle that exact sequence only on the usual retirement paths.
type spoolMessage struct {
	*nats.Msg
	direct uint64
	stored time.Time
}

func (m *spoolMessage) Metadata() (*nats.MsgMetadata, error) {
	if m.direct == 0 {
		return m.Msg.Metadata()
	}
	return &nats.MsgMetadata{Sequence: nats.SequencePair{Stream: m.direct}, Timestamp: m.stored}, nil
}

type spillCursor struct {
	next  uint64
	retry time.Time
}

// A full durable cannot pull a new sibling. Read through the same tenant
// filter beyond its high-water mark without allocating more delivery slots.
// Keep only a cursor. A lost reply, a paced skip or a crash leaves the
// original in the WorkQueue for another pass or normal durable delivery.
func (a *Agent) offerOverflow(ctx context.Context, cursor *spillCursor) {
	// Yield to the durable for its own redeliveries even if new work
	// arrives faster than we can reach the end of the file.
	for start := time.Now(); ctx.Err() == nil && a.uplink.Connected() && time.Since(start) < fetchWait; {
		ci, err := a.js.ConsumerInfo(captureStream, forwarderDurable)
		if err != nil {
			a.log.Warn("check blocked forwarder", "err", err)
			return
		}
		if ci.NumAckPending < acceptWindow || ci.NumPending == 0 {
			return
		}
		first := ci.Delivered.Stream + 1
		if cursor.retry.IsZero() {
			cursor.retry = time.Now().Add(a.ackWait())
		}
		cursor.next = max(first, cursor.next)
		var batch []*spoolMessage
		for range uplinkWindow {
			raw, err := a.js.GetMsg(captureStream, cursor.next, nats.DirectGetNext(a.captureSubject()))
			if errors.Is(err, nats.ErrMsgNotFound) {
				break
			}
			if err != nil {
				a.log.Warn("read past pending window", "err", err)
				return
			}
			batch = append(batch, &spoolMessage{
				Msg:    &nats.Msg{Subject: raw.Subject, Data: raw.Data},
				direct: raw.Sequence,
				stored: raw.Time,
			})
			cursor.next = raw.Sequence + 1
		}
		a.forwardBatch(ctx, batch)
		if len(batch) < uplinkWindow {
			if time.Now().After(cursor.retry) {
				*cursor = spillCursor{}
			}
			return
		}
	}
}
