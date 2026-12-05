// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"gorm.io/gorm"
)

// RelayTopology describes one relay durable per physical resolved stream and
// one writer durable per bucket. Source indices are the pinned shard groups.
type RelayTopology struct {
	Sources []messaging.ProjectionFeed `json:"sources"`
	Buckets []messaging.ProjectionFeed `json:"buckets"`
}

func NewRelayTopology(instance string, shards *config.NatsShardGroupsConfiguration) RelayTopology {
	count := 1
	if shards != nil && slices.Contains(shards.Suffixes, streams.ResolvedEvents) {
		count = shards.Count
	}
	topology := RelayTopology{
		Sources: make([]messaging.ProjectionFeed, count),
		Buckets: make([]messaging.ProjectionFeed, BucketCount),
	}
	for group := range topology.Sources {
		suffix := messaging.GroupSuffix(streams.ResolvedEvents, group)
		topology.Sources[group] = projectionFeed(instance, suffix, "state-projection-relay-v1-"+suffix)
	}
	for bucket := range topology.Buckets {
		suffix := fmt.Sprintf("state-projection-v1-b%02d", bucket)
		topology.Buckets[bucket] = projectionFeed(instance, suffix, suffix)
	}
	return topology
}

func projectionFeed(instance, suffix, durable string) messaging.ProjectionFeed {
	return messaging.ProjectionFeed{
		Stream: messaging.StreamName(instance, suffix), Filter: messaging.WildcardSubject(instance, suffix), Durable: durable,
	}
}

// FreshMarker binds the physical topology and an empty committed prefix on
// every source. Recording a nonempty prefix belongs to the later cutover.
func (t RelayTopology) FreshMarker(instance string) Marker {
	positions := make(map[string]uint64, len(t.Sources))
	for _, source := range t.Sources {
		positions[source.Stream] = 0
	}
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
	topology, err := jsonObject("topology", want.Topology)
	if err != nil {
		return err
	}
	positions, err := jsonObject("source positions", want.SourcePositions)
	if err != nil {
		return err
	}
	if len(rows) != 1 || rows[0].mismatch(want.Instance) != "" ||
		!jsonEqual(rows[0].Topology, topology) || !jsonEqual(rows[0].SourcePositions, positions) {
		return fmt.Errorf("%w: physical relay topology or initial source positions differ", ErrMarkerMismatch)
	}
	return nil
}
