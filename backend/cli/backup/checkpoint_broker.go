// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
)

// Observe the broker before recording the SQL cut. Export verifies that the
// broker inventory and native snapshots still agree with this observation.
func checkpointInventory(ctx context.Context, nc *nats.Conn, instance string, shards *config.NatsShardGroupsConfiguration) (map[string]CheckpointStream, error) {
	layout, err := recordShards(shards)
	if err != nil {
		return nil, err
	}
	js, err := nc.JetStream()
	if err != nil {
		return nil, err
	}
	streams := make(map[string]CheckpointStream)
	for _, target := range inventory(layout) {
		kind, name := target.resource(instance)
		if kind != "stream" || !preserved(target.item) {
			continue
		}
		info, err := js.StreamInfo(name, nats.Context(ctx))
		if errors.Is(err, nats.ErrStreamNotFound) {
			continue // The export checks which absences are allowed.
		}
		if err != nil {
			return nil, err
		}
		streams[name], err = captureCheckpointStream(ctx, js, info)
		if err != nil {
			return nil, err
		}
	}
	return streams, nil
}

func captureCheckpointStream(ctx context.Context, js nats.JetStreamContext, info *nats.StreamInfo) (CheckpointStream, error) {
	state := info.State
	evidence := CheckpointStream{
		First: state.FirstSeq, Last: state.LastSeq, Messages: state.Msgs,
		Durables: make(map[string]CheckpointDurable),
	}
	for c := range js.Consumers(info.Config.Name, nats.Context(ctx)) {
		if c.NumAckPending != 0 {
			return CheckpointStream{}, fmt.Errorf("stream %q durable %q has %d outstanding acknowledgments",
				info.Config.Name, c.Name, c.NumAckPending)
		}
		evidence.Durables[c.Name] = CheckpointDurable{c.AckFloor.Consumer, c.AckFloor.Stream, c.NumAckPending}
	}
	if len(evidence.Durables) != state.Consumers {
		return CheckpointStream{}, fmt.Errorf("incomplete checkpoint consumer inventory for %q", info.Config.Name)
	}
	if info.Config.Name != messaging.MqttMessageStore {
		return evidence, nil
	}
	if info.Created.IsZero() {
		return CheckpointStream{}, fmt.Errorf("MQTT store has no incarnation")
	}
	evidence.Incarnation = &info.Created
	epochs, err := messaging.MqttRestoredEpochs(info)
	if err != nil {
		return CheckpointStream{}, err
	}
	first := state.FirstSeq
	if len(epochs) != 0 {
		first = max(first, epochs[len(epochs)-1].Last+1)
	}
	if state.Msgs != 0 && first <= state.LastSeq && !state.LastTime.Before(info.Created) {
		epochs = append(epochs, messaging.MqttRestoredEpoch{Created: info.Created, LastTime: state.LastTime,
			First: first, Last: state.LastSeq})
	}
	evidence.Epochs = epochs
	return evidence, messaging.ValidateMqttRestoredEpochs(epochs, state.LastSeq)
}

func verifyCheckpointStreams(ctx context.Context, root *os.Root, js nats.JetStreamContext, m Manifest, checkpoint *Checkpoint) error {
	for _, e := range m.Entries {
		if e.Kind != "stream" {
			continue
		}
		before := checkpoint.Streams[e.Name]
		info, err := js.StreamInfo(e.Name, nats.Context(ctx))
		if err != nil {
			return err
		}
		after, err := captureCheckpointStream(ctx, js, info)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(before, after) {
			return fmt.Errorf("stream %q changed during the checkpoint", e.Name)
		}
		f, err := root.Open(e.Snapshot)
		if err != nil {
			return err
		}
		bundle, err := prepareStreamBundle(ctx, e.Name, f, *e.SizeBytes)
		if err == nil {
			err = bundle.bindCheckpoint(ctx, e.Name, before)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (b *preparedStreamBundle) bindCheckpoint(ctx context.Context, name string, stream CheckpointStream) error {
	if err := b.checkCheckpointStream(name, stream); err != nil {
		return err
	}
	if name != messaging.MqttMessageStore {
		return nil
	}
	if stream.Incarnation == nil || stream.Incarnation.IsZero() {
		return fmt.Errorf("checkpoint lacks the original MQTT incarnation")
	}
	if err := messaging.ValidateMqttRestoredEpochs(stream.Epochs, stream.Last); err != nil {
		return err
	}
	f, err := b.native.Open()
	if err != nil {
		return err
	}
	defer f.Close()
	archive, err := openStreamArchive(ctx, f)
	if err != nil {
		return err
	}
	for {
		msg, err := archive.next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		found := false
		for _, epoch := range stream.Epochs {
			if epoch.Contains(time.Unix(0, msg.timestamp), msg.sequence) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("checkpoint has no original MQTT epoch for sequence %d", msg.sequence)
		}
	}
	if len(stream.Epochs) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b.request.Config, &fields); err != nil {
		return err
	}
	var meta struct {
		Metadata map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal(b.request.Config, &meta); err != nil {
		return err
	}
	if meta.Metadata == nil {
		meta.Metadata = make(map[string]string)
	}
	epochs, err := json.Marshal(stream.Epochs)
	if err != nil {
		return err
	}
	meta.Metadata[messaging.MqttRestoredEpochKey] = string(epochs)
	fields["metadata"], err = json.Marshal(meta.Metadata)
	if err != nil {
		return err
	}
	b.request.Config, err = json.Marshal(fields)
	return err
}
