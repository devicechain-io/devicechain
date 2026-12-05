// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
)

const mqtt5ForwardDecision = "forward"

type mqtt5Disposition string

func (d mqtt5Disposition) Error() string { return string(d) }

// MQTT5Decisions stores one route choice per source record across the two downstream streams.
type MQTT5Decisions struct {
	js       nats.JetStreamContext
	instance string
	replicas int
}

func NewMQTT5Decisions(js nats.JetStreamContext, instance string, replicas int) *MQTT5Decisions {
	return &MQTT5Decisions{js: js, instance: instance, replicas: replicas}
}

func (d *MQTT5Decisions) ensure(ctx context.Context) error {
	return messaging.EnsureMQTT5DecisionStream(ctx, d.js, d.instance, d.replicas)
}

func (d *MQTT5Decisions) subject(id string) string {
	return fmt.Sprintf("%s%x", messaging.MQTT5DecisionRoot(d.instance), sha256.Sum256([]byte(id)))
}

func (d *MQTT5Decisions) read(ctx context.Context, id string) (*nats.RawStreamMsg, error) {
	stored, err := d.js.GetLastMsg(messaging.MQTT5DecisionStream(d.instance), d.subject(id), nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return nil, nil
	}
	return stored, err
}

func (d *MQTT5Decisions) choice(ctx context.Context, id string) (string, error) {
	if d == nil {
		return "", nil
	}
	stored, err := d.read(ctx, id)
	if err != nil || stored == nil {
		return "", err
	}
	return string(stored.Data), nil
}

func (d *MQTT5Decisions) choose(ctx context.Context, record messaging.Message, want string) (string, error) {
	if d == nil {
		return want, nil
	}
	if record.DedupID == "" || record.StreamSeq == 0 || record.AppendTime.IsZero() {
		return "", errHandoffMetadata
	}
	stream := messaging.MQTT5DecisionStream(d.instance)
	_, err := d.js.Publish(d.subject(record.DedupID), []byte(want), nats.Context(ctx),
		nats.ExpectStream(stream), nats.ExpectLastSequencePerSubject(0))
	if err != nil {
		choice, readErr := d.choice(ctx, record.DedupID)
		if readErr != nil || choice == "" {
			return "", errors.Join(err, readErr)
		}
		want = choice
	}
	// A writer that resumed after the ACK and ledger cleanup may have created a new choice.
	// Verify the original source still exists after claiming before acting on that choice.
	source, err := d.js.GetMsg(messaging.MQTT5QueueStream(d.instance, messaging.MQTT5LaneEvents), record.StreamSeq, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) || errors.Is(err, nats.ErrStreamNotFound) || (err == nil && !source.Time.Equal(record.AppendTime)) {
		return "", errHandoffRecreated
	}
	if err != nil {
		return "", err
	}
	return want, nil
}

// Complete discards a choice after the source ACK has been confirmed. A successful downstream
// write followed by a failed ACK retains the choice for the next reader.
func (d *MQTT5Decisions) Complete(ctx context.Context, id string, sourceSequence uint64) error {
	_, err := d.js.GetMsg(messaging.MQTT5QueueStream(d.instance, messaging.MQTT5LaneEvents), sourceSequence, nats.Context(ctx))
	if !errors.Is(err, nats.ErrMsgNotFound) {
		return err
	}
	stored, err := d.read(ctx, id)
	if err != nil || stored == nil {
		return err
	}
	return d.js.DeleteMsg(messaging.MQTT5DecisionStream(d.instance), stored.Sequence, nats.Context(ctx))
}

func (d *MQTT5Decisions) reclaimIdle(ctx context.Context) error {
	stream := messaging.MQTT5DecisionStream(d.instance)
	before, err := d.js.StreamInfo(stream, nats.Context(ctx))
	if err != nil || before.State.Msgs == 0 {
		return err
	}
	queue, err := d.js.StreamInfo(messaging.MQTT5QueueStream(d.instance, messaging.MQTT5LaneEvents), nats.Context(ctx))
	if err != nil || queue.State.Msgs != 0 {
		return err
	}
	// The queue was empty after sampling the ledger. Decisions added for later appends fall
	// above this bound, even when another replica starts draining while the purge is in flight.
	return d.js.PurgeStream(stream, &nats.StreamPurgeRequest{Sequence: before.State.LastSeq + 1}, nats.Context(ctx))
}

func (d *MQTT5Decisions) RecordTerminal(ctx context.Context, tenant string, msg messaging.Message, reason error,
	record func(context.Context, string, messaging.Message, error) error,
) error {
	chosen, err := d.choose(ctx, msg, MQTT5DispositionReason(reason))
	if err != nil {
		return err
	}
	if chosen == mqtt5ForwardDecision {
		return errors.New("MQTT 5 event already has a forward decision")
	}
	return record(ctx, tenant, msg, mqtt5Disposition(chosen))
}
