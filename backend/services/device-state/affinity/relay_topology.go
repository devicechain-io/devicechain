// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		positions[source.Stream] = relaySourcePosition{Created: info.Created.UTC()}
	}
	return positions, nil
}

// FreshMarker pins the current physical source identities and an empty committed
// prefix. Recording a nonempty prefix belongs to the later cutover.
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
	rows, err := readMarker(db.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("read projection relay topology: %w", err)
	}
	if len(rows) != 1 {
		return ErrMarkerMismatch
	}
	return verifyRelayMarkerRow(rows[0], want)
}

func verifyRelayMarkerRow(row markerRow, want Marker) error {
	topology, err := jsonObject("topology", want.Topology)
	if err != nil {
		return err
	}
	positions, err := jsonObject("source positions", want.SourcePositions)
	if err != nil {
		return err
	}
	if row.mismatch(want.Instance) != "" || !jsonEqual(row.Topology, topology) {
		return fmt.Errorf("%w: physical relay topology differs", ErrMarkerMismatch)
	}
	return verifyRelaySourcePositions(row.SourcePositions, positions)
}

func verifyRelaySourcePositions(stored string, positions json.RawMessage) error {
	var pinned, live map[string]relaySourcePosition
	if json.Unmarshal([]byte(stored), &pinned) != nil || json.Unmarshal(positions, &live) != nil || len(pinned) != len(live) {
		return fmt.Errorf("%w: source identities are missing or invalid", ErrMarkerMismatch)
	}
	for stream, pos := range live {
		old, found := pinned[stream]
		if !found || old.Created.IsZero() || old.Committed != pos.Committed {
			return fmt.Errorf("%w: initial position for %s differs", ErrMarkerMismatch, stream)
		}
		if !old.Created.Equal(pos.Created) {
			return fmt.Errorf("%w: %s (bootstrap %s, broker %s)", ErrRelaySourceRecreated, stream, old.Created, pos.Created)
		}
	}
	return nil
}
