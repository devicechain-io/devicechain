// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"gorm.io/gorm"
)

// RelayTopology describes one relay durable per physical resolved stream and
// one writer durable per bucket. Source indices are the pinned shard groups.
type RelayTopology struct {
	Sources []messaging.ProjectionFeed `json:"sources"`
	Buckets []messaging.ProjectionFeed `json:"buckets"`
}

func NewRelayTopology(instance string, shards *config.NatsShardGroupsConfiguration) RelayTopology {
	sources, buckets := messaging.ProjectionFeeds(instance, shards)
	return RelayTopology{Sources: sources, Buckets: buckets}
}

type relaySourcePosition struct {
	Created   time.Time `json:"created"`
	Committed uint64    `json:"committed"`
}

func (t RelayTopology) captureSources(ctx context.Context, js nats.JetStreamContext) (map[string]relaySourcePosition, error) {
	if js == nil || len(t.Sources) == 0 {
		return nil, errors.New("projection relay requires broker source identities")
	}
	positions := make(map[string]relaySourcePosition, len(t.Sources))
	for _, source := range t.Sources {
		info, err := js.StreamInfo(source.Stream, nats.Context(ctx))
		if err != nil {
			return nil, fmt.Errorf("read projection source %s: %w", source.Stream, err)
		}
		if info.Created.IsZero() {
			return nil, fmt.Errorf("projection source %s has no creation timestamp", source.Stream)
		}
		var committed uint64
		if info.State.Msgs == 0 {
			committed = info.State.LastSeq
		} else if info.State.FirstSeq > 0 {
			committed = info.State.FirstSeq - 1
		}
		if committed > info.State.LastSeq || committed >= uint64(math.MaxInt64) {
			return nil, fmt.Errorf("projection source %s has invalid initial position %d", source.Stream, committed)
		}
		positions[source.Stream] = relaySourcePosition{Created: info.Created.UTC(), Committed: committed}
	}
	return positions, nil
}

// FreshMarker pins each physical source and the prefix already absent at
// bootstrap. Every sequence still retained at bootstrap needs ordinary relay
// processing or erasure evidence, even if it expires before the first Step.
func (t RelayTopology) FreshMarker(ctx context.Context, instance string, js nats.JetStreamContext) (Marker, error) {
	positions, err := t.captureSources(ctx, js)
	if err != nil {
		return Marker{}, err
	}
	return t.marker(instance, positions), nil
}

func (t RelayTopology) marker(instance string, positions map[string]relaySourcePosition) Marker {
	topology, _ := json.Marshal(t)
	start, _ := json.Marshal(positions)
	return Marker{Instance: instance, Topology: topology, SourcePositions: start}
}

// VerifyRelayMarker checks the operation-specific marker fields after the
// database boundary has been verified.
func VerifyRelayMarker(ctx context.Context, db *gorm.DB, want Marker) error {
	_, err := readRelayMarker(ctx, db, want)
	return err
}

func readRelayMarker(ctx context.Context, db *gorm.DB, want Marker) (map[string]relaySourcePosition, error) {
	rows, err := readMarker(db.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("read projection relay topology: %w", err)
	}
	if len(rows) != 1 {
		return nil, ErrMarkerMismatch
	}
	return relayMarkerPositions(rows[0], want)
}

func relayMarkerPositions(row markerRow, want Marker) (map[string]relaySourcePosition, error) {
	topology, err := jsonObject("topology", want.Topology)
	if err != nil {
		return nil, err
	}
	positions, err := jsonObject("source positions", want.SourcePositions)
	if err != nil {
		return nil, err
	}
	if row.mismatch(want.Instance) != "" || !jsonEqual(row.Topology, topology) {
		return nil, fmt.Errorf("%w: physical relay topology differs", ErrMarkerMismatch)
	}
	return pinnedRelaySourcePositions(row.SourcePositions, positions)
}

func verifyRelaySourcePositions(stored string, positions json.RawMessage) error {
	_, err := pinnedRelaySourcePositions(stored, positions)
	return err
}

func pinnedRelaySourcePositions(stored string, positions json.RawMessage) (map[string]relaySourcePosition, error) {
	var pinned, live map[string]relaySourcePosition
	if json.Unmarshal([]byte(stored), &pinned) != nil || json.Unmarshal(positions, &live) != nil ||
		len(pinned) == 0 || len(pinned) != len(live) {
		return nil, fmt.Errorf("%w: source identities are missing or invalid", ErrMarkerMismatch)
	}
	for stream, pos := range live {
		old, found := pinned[stream]
		if !found || old.Created.IsZero() {
			return nil, fmt.Errorf("%w: initial position for %s is missing", ErrMarkerMismatch, stream)
		}
		if !old.Created.Equal(pos.Created) {
			return nil, fmt.Errorf("%w: %s (bootstrap %s, broker %s)", ErrRelaySourceRecreated, stream, old.Created, pos.Created)
		}
		if old.Committed > pos.Committed {
			return nil, fmt.Errorf("%w: initial position for %s exceeds the unavailable prefix", ErrMarkerMismatch, stream)
		}
	}
	return pinned, nil
}
