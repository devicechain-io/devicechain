// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/eventenvelope"
	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type deliveryReportWriter struct {
	recordingWriter
	js       nats.JetStreamContext
	refuse   int
	attempts []messaging.Message
}

func (w *deliveryReportWriter) WriteMessages(ctx context.Context, msgs ...messaging.Message) error {
	w.attempts = append(w.attempts, msgs...)
	if len(w.attempts) <= w.refuse {
		return errors.New("injected failed-events publish refusal")
	}
	for _, msg := range msgs {
		if _, err := w.js.Publish("failed", msg.Value, nats.MsgId(msg.DedupID)); err != nil {
			return err
		}
	}
	return w.recordingWriter.WriteMessages(ctx, msgs...)
}

func TestFailedReportPublicationPrecedesAck(t *testing.T) {
	for _, kind := range []string{"poison member", "unreadable envelope", "invalid message", "exhausted"} {
		t.Run(kind, func(t *testing.T) {
			r := newBatchRig(t, 16)
			eproc, _ := newFailedEventProcessor(t)
			r.ep.Invalid, r.ep.Failed = eproc.OnInvalidEvent, eproc.OnFailedEvent
			r.api.failAnchorsFor = "dev-1"
			refuse, deliveries := 1, 2
			if kind == "exhausted" {
				refuse, deliveries = messaging.MaxDeliver, messaging.MaxDeliver
			}

			source := envelopeOf(t, r.acks, 0, fenceCostTenant, 1, 1, envelopeEvents(2)...)
			wire := nats.NewMsg(source.Subject)
			wire.Data = source.Value
			headers := map[string]string{eventenvelope.HeaderName: eventenvelope.HeaderValue}
			if kind != "poison member" {
				wire.Data = []byte{0xff}
			}
			if kind == "invalid message" || kind == "exhausted" {
				headers = nil
			}
			for key, value := range headers {
				wire.Header.Set(key, value)
			}

			nc, err := nats.Connect(dctest.StartJetStream(t).ClientURL())
			require.NoError(t, err)
			t.Cleanup(nc.Close)
			js, err := nc.JetStream()
			require.NoError(t, err)
			writer := &deliveryReportWriter{js: js, refuse: refuse}
			eproc.FailedEventsWriter = writer
			_, err = js.AddStream(&nats.StreamConfig{Name: "failed", Subjects: []string{"failed"}})
			require.NoError(t, err)
			_, err = js.AddStream(&nats.StreamConfig{Name: "resolved", Subjects: []string{source.Subject}})
			require.NoError(t, err)
			sub, err := js.PullSubscribe(source.Subject, "persist", nats.AckWait(300*time.Millisecond), nats.MaxDeliver(messaging.MaxDeliver))
			require.NoError(t, err)
			_, err = js.PublishMsg(wire)
			require.NoError(t, err)

			for delivery := 1; delivery <= deliveries; delivery++ {
				fetched, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
				require.NoError(t, err)
				raw := fetched[0]
				meta, err := raw.Metadata()
				require.NoError(t, err)
				require.EqualValues(t, delivery, meta.NumDelivered)
				acked := false
				msg := messaging.NewConsumedMessage(raw.Subject, raw.Data, delivery, headers, restartAck(func() error {
					acked = true
					return raw.AckSync()
				}))
				msg.StreamSeq = meta.Sequence.Stream
				r.run([]messaging.Message{msg})
				require.False(t, eproc.ProcessFailedEvent(t.Context()))
				info, err := sub.ConsumerInfo()
				require.NoError(t, err)
				if delivery <= refuse {
					require.False(t, acked, "acknowledged despite failed publication")
					require.Empty(t, writer.messages)
				} else {
					require.Equal(t, msg.StreamSeq, info.AckFloor.Stream)
				}
			}
			failed, err := js.StreamInfo("failed")
			require.NoError(t, err)
			require.Len(t, writer.attempts, deliveries)
			if kind == "exhausted" {
				_, err := sub.Fetch(1, nats.MaxWait(time.Second))
				require.ErrorIs(t, err, nats.ErrTimeout, "poison source redelivered past its cap")
				require.Zero(t, failed.State.Msgs)
				return
			}
			require.EqualValues(t, 1, failed.State.Msgs, "exactly one durable failed report")
			require.Len(t, writer.messages, 1)
			require.NotEmpty(t, writer.attempts[0].DedupID)
			require.Equal(t, writer.attempts[0].DedupID, writer.attempts[1].DedupID)
			if kind == "poison member" {
				require.Equal(t, "fe:"+fenceCostTenant+":1:1", writer.messages[0].DedupID)
				require.EqualValues(t, 1, tenantEvents(t, r.db, fenceCostTenant))
			} else {
				require.Zero(t, tenantEvents(t, r.db, fenceCostTenant))
			}
		})
	}
}
