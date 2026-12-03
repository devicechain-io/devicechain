// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/model"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestCaptureTimeComesFromStreamMetadata(t *testing.T) {
	at := time.Now().Add(-time.Second).UTC()
	claimed := at.Add(time.Hour)
	body := fmt.Sprintf(`{"capturedAt":%q,"eventType":"Measurement","payload":{"entries":[{"measurements":{"temp":"21"}}]}}`,
		claimed.Format(time.RFC3339Nano))
	for _, subject := range []string{captureSubject, gatewayCaptureSubject, uplinkSubject} {
		t.Run(subject, func(t *testing.T) {
			ack := &recordingAck{}
			msg := capturedMsgAt(subject, body, 1, at, ack)
			msg.Headers = map[string]string{"Captured-At": claimed.Format(time.RFC3339Nano)}
			var event *model.UnresolvedEvent
			if subject == uplinkSubject {
				h := newUplinkHarness(t, uplinkFramePlan())
				msg.Value = []byte{1, 2, 3}
				h.source.handle(msg)
				require.True(t, ack.settled(t))
				out := h.published()
				require.Len(t, out, 1)
				event = out[0].event
				event.Payload = out[0].payload
			} else {
				h := newCaptureHarness(t)
				h.source.handle(msg)
				require.True(t, ack.settled(t))
				events := h.publishedEvents()
				require.Len(t, events, 1)
				event = events[0]
			}
			encoded, err := esproto.MarshalUnresolvedEvent(event)
			require.NoError(t, err)
			tag := protowire.AppendTag(nil, 23, protowire.Fixed64Type)
			require.Contains(t, string(encoded), string(protowire.AppendFixed64(tag, uint64(at.UnixNano()))))
		})
	}
}
