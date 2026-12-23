// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
)

const majorCatchUpBound, majorCatchUpPoll = 15 * time.Minute, 3 * time.Second

type majorCatchUpTopology struct {
	instance                   string
	capture, inbound, resolved int  // live shard counts, including shard zero
	state, detect, mqtt        bool // the optional readers that are live
}

type catchUpReader struct {
	durable string
	created time.Time
	quiet   int
	passed  bool
}

type catchUpShard struct {
	stream    string
	shard     int
	readers   []catchUpReader
	created   time.Time
	cut, last uint64
	replaced  error
}

type catchUpBlocker struct {
	Stream, Durable string
	Shard           int
	Cut, AckFloor   uint64
	Pending         uint64
	AwaitingAck     int
	LastError       error
}

type catchUpIncomplete struct{ Blockers []catchUpBlocker }

func (e *catchUpIncomplete) Error() string {
	var report strings.Builder
	report.WriteString("v2.0 is serving. Catch-up is incomplete. Rerun the same dcctl upgrade command to continue.")
	for _, b := range e.Blockers {
		fmt.Fprintf(&report, "\nstream=%s shard=%d durable=%s cut=%d ack floor=%d pending=%d awaiting ack=%d last error=%q",
			b.Stream, b.Shard, b.Durable, b.Cut, b.AckFloor, b.Pending, b.AwaitingAck, fmt.Sprint(b.LastError))
	}
	return report.String()
}

// waitMajorCatchUp fixes each stage's cuts after the preceding stage clears its cuts.
// It measures work on the broker, not stored rows. All broker calls are read-only.
func waitMajorCatchUp(ctx context.Context, js nats.JetStreamContext, topology majorCatchUpTopology,
	now func() time.Time, bound, interval time.Duration) error {
	if min(topology.capture, topology.inbound, topology.resolved) < 1 {
		return errors.New("catch-up requires a positive shard count for each stage")
	}
	var stages [3][]catchUpShard
	for stage, suffix := range []string{streams.DeviceEventsCapture, streams.InboundEvents, streams.ResolvedEvents} {
		for group := range [3]int{topology.capture, topology.inbound, topology.resolved}[stage] {
			physical := messaging.GroupSuffix(suffix, group)
			shard := catchUpShard{stream: messaging.StreamName(topology.instance, physical), shard: group}
			for _, reader := range streams.ReadersOf(suffix) {
				if !reader.Mode.Consumes() || reader.Area == "device-state" && !topology.state ||
					reader.Area == "event-processing" && !topology.detect {
					continue
				}
				name := messaging.ReaderDurableName(topology.instance, reader.Area, physical)
				if reader.Mode == streams.ReadAckFloor {
					name = messaging.AckFloorDurableName(topology.instance, reader.Area, physical)
				}
				shard.readers = append(shard.readers, catchUpReader{durable: name})
			}
			stages[stage] = append(stages[stage], shard)
		}
	}
	if topology.mqtt {
		shard := catchUpShard{stream: messaging.MqttMessageStore}
		for _, d := range messaging.MqttFailClosedDurables(topology.instance) {
			shard.readers = append(shard.readers, catchUpReader{durable: d.Name})
		}
		stages[0] = append(stages[0], shard)
	}
	deadline := now().Add(bound)
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	var blockers []catchUpBlocker
	lastStage := 0
	_, err := pollUntil(ctx, bound, interval, 1, func() (bool, string, error) {
		if len(blockers) > 0 && (ctx.Err() != nil || !now().Before(deadline)) {
			cancel()
			return false, "", nil
		}
		blockers = blockers[:0]
		for stage, shards := range stages {
			if stage > lastStage && len(blockers) > 0 {
				break
			}
			lastStage = max(lastStage, stage)
			for i := range shards {
				blockers = shards[i].observe(ctx, js, blockers)
			}
		}
		return len(blockers) == 0, "", nil
	})
	if err != nil {
		return &catchUpIncomplete{Blockers: blockers}
	}
	return nil
}

func (s *catchUpShard) observe(ctx context.Context, js nats.JetStreamContext, blockers []catchUpBlocker) []catchUpBlocker {
	ctx, cancel := context.WithTimeout(ctx, majorCatchUpPoll)
	defer cancel()
	info, streamErr := s.streamInfo(ctx, js)
	start := len(blockers)
	for i := range s.readers {
		r := &s.readers[i]
		b := catchUpBlocker{Stream: s.stream, Shard: s.shard, Durable: r.durable, Cut: s.cut, LastError: streamErr}
		if streamErr == nil {
			ci, err := js.ConsumerInfo(s.stream, r.durable, nats.Context(ctx))
			b.LastError = err
			if err == nil {
				b.AckFloor, b.Pending, b.AwaitingAck = ci.AckFloor.Stream, ci.NumPending, ci.NumAckPending
				replicas := cmp.Or(ci.Config.Replicas, info.Config.Replicas)
				if !r.created.Equal(ci.Created) {
					r.created, r.quiet, r.passed = ci.Created, 0, false
				}
				if b.Pending == 0 && b.AwaitingAck == 0 {
					r.quiet = min(r.quiet+1, 2)
				} else {
					r.quiet = 0
				}
				filtered := ci.Config.FilterSubject != "" || len(ci.Config.FilterSubjects) > 0
				r.passed = r.passed || b.AckFloor >= s.cut || filtered && r.quiet == 2
				if !catchUpLeaderReadable(ci.Cluster, replicas) {
					b.LastError = errors.New("consumer leader is unreadable")
				}
			}
		}
		blockers = append(blockers, b)
	}
	if streamErr == nil {
		// Bracket the consumer reads with the stream incarnation to catch a replacement during the poll.
		_, streamErr = s.streamInfo(ctx, js)
	}
	end := start
	for i, b := range blockers[start:] {
		r := &s.readers[i]
		if streamErr != nil {
			b.LastError = streamErr
		}
		if b.LastError != nil {
			r.quiet, r.passed = 0, false
		}
		if !r.passed {
			blockers[end] = b
			end++
		}
	}
	return blockers[:end]
}

func (s *catchUpShard) streamInfo(ctx context.Context, js nats.JetStreamContext) (*nats.StreamInfo, error) {
	if s.replaced != nil {
		return nil, s.replaced
	}
	si, err := js.StreamInfo(s.stream, nats.Context(ctx))
	if err != nil {
		return nil, err
	}
	if !catchUpLeaderReadable(si.Cluster, si.Config.Replicas) || si.Created.IsZero() {
		return nil, errors.New("stream leader or incarnation is unreadable")
	}
	if s.created.IsZero() {
		s.created, s.cut = si.Created, si.State.LastSeq
	}
	if !s.created.Equal(si.Created) || si.State.LastSeq < s.last {
		s.replaced = errors.New("stream was replaced or its last sequence went backwards")
		return nil, s.replaced
	}
	s.last = si.State.LastSeq
	return si, nil
}

func catchUpLeaderReadable(cluster *nats.ClusterInfo, replicas int) bool {
	return cluster == nil && replicas <= 1 || cluster != nil && cluster.Leader != ""
}
