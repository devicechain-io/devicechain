// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaycoverage

import (
	"context"
	"errors"
	"time"
)

// A proof names the broker stream its route's readings travel on, and the stream's GENERATION:
// which incarnation of that stream it is. The generation is the broker's, never the ledger's or a
// route owner's. It is the JetStream stream's creation time, which the broker assigns when the
// stream is created and assigns again when the stream is deleted and created anew, whoever does
// that: a route owner's retention migration, the broker administrator's hook Job, an operator with
// the nats CLI. The ledger re-reads it from the broker for every proof it counts, so a recreate it
// was never told about still withdraws every proof made against the stream it replaced.
//
// InvalidateStream stays: an owner that knows it is about to recreate a stream withdraws the
// proofs before it does, so the inventory revision moves at the change. But the hook is an early
// warning, not the guarantee; the guarantee is that a proof is only ever compared with the broker.

// ErrStreamGone is returned by Streams.StreamIdentity for a stream the broker does not hold.
var ErrStreamGone = errors.New("replay coverage: the broker holds no such stream")

// StreamIdentity is what the broker says a stream is now.
type StreamIdentity struct {
	// Generation is the stream's creation time in Unix nanoseconds (GenerationOf).
	Generation int64
	// LastSequence is the last sequence the stream assigned; a proof whose first sequence lies
	// beyond the next one describes a stream that has gone backwards past it. That catches a
	// restore only to a point before the proof's first sequence: a restore keeps the stream's
	// creation time (its generation), so one to a later point is not seen here.
	LastSequence uint64
}

// Streams reads stream identities from the broker.
type Streams interface {
	StreamIdentity(ctx context.Context, stream string) (StreamIdentity, error)
}

// The JetStream implementation is in package brokerstreams, so the ledger's model, which only
// needs this interface, does not depend on the broker client.

// GenerationOf is a stream's generation from its broker-assigned creation time. A zero or
// pre-1970 time has none (0), which no proof can name.
func GenerationOf(created time.Time) int64 {
	if created.IsZero() || created.UnixNano() <= 0 {
		return 0
	}
	return created.UnixNano()
}
