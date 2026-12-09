// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package brokerstreams reads stream identities for the replay coverage ledger from JetStream
// (replaycoverage.Streams). It is apart from package replaycoverage so that the ledger's model,
// which only needs the interface, does not depend on the broker client.
package brokerstreams

import (
	"context"
	"errors"
	"fmt"

	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	nats "github.com/nats-io/nats.go"
)

// Streams is replaycoverage.Streams over a JetStream context.
type Streams struct{ js nats.JetStreamContext }

// New reads identities through js.
func New(js nats.JetStreamContext) (*Streams, error) {
	if js == nil {
		return nil, errors.New("replay coverage: stream identities need a JetStream context")
	}
	return &Streams{js: js}, nil
}

// StreamIdentity asks the broker for stream's current identity. Any answer but a stream with a
// creation time is an error; rc.ErrStreamGone when the broker holds no such stream.
func (s *Streams) StreamIdentity(ctx context.Context, stream string) (rc.StreamIdentity, error) {
	if err := rc.ValidateKey(stream); err != nil {
		return rc.StreamIdentity{}, err
	}
	info, err := s.js.StreamInfo(stream, nats.Context(ctx))
	switch {
	case errors.Is(err, nats.ErrStreamNotFound):
		return rc.StreamIdentity{}, fmt.Errorf("%w: %s", rc.ErrStreamGone, stream)
	case err != nil:
		return rc.StreamIdentity{}, err
	case info == nil:
		return rc.StreamIdentity{}, fmt.Errorf("replay coverage: the broker described stream %s as nothing", stream)
	}
	generation := rc.GenerationOf(info.Created)
	if generation <= 0 {
		return rc.StreamIdentity{}, fmt.Errorf("replay coverage: the broker reports no creation time for stream %s", stream)
	}
	return rc.StreamIdentity{Generation: generation, LastSequence: info.State.LastSeq}, nil
}
