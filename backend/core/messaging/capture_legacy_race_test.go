// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
)

// legacyRaceJS forces the one order a pod of the earlier build can produce: the new reader's delete
// of the old capture durable is CONFIRMED, then the old pod recreates its filtered durable, and only
// then does the new reader's own create reach the broker. The first `races` deletes are followed by
// that recreate; later ones are not.
type legacyRaceJS struct {
	nats.JetStreamContext
	durable string
	mu      sync.Mutex
	races   int
	deletes int
	addErr  error
}

func (j *legacyRaceJS) DeleteConsumer(stream, durable string, opts ...nats.JSOpt) error {
	err := j.JetStreamContext.DeleteConsumer(stream, durable, opts...)
	j.mu.Lock()
	j.deletes++
	race := j.deletes <= j.races
	j.mu.Unlock()
	if race && durable == j.durable {
		if bindErr := oldBuildBind(j.JetStreamContext, j.durable); bindErr != nil {
			return bindErr
		}
	}
	return err
}

func (j *legacyRaceJS) AddConsumer(stream string, cfg *nats.ConsumerConfig, opts ...nats.JSOpt) (*nats.ConsumerInfo, error) {
	if j.addErr != nil {
		return nil, j.addErr
	}
	return j.JetStreamContext.AddConsumer(stream, cfg, opts...)
}

func stageLegacyCapture(t *testing.T, area string) (srv *natsserver.Server, legacy string, js nats.JetStreamContext) {
	t.Helper()
	srv = startEmbeddedServer(t)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err = nc.JetStream()
	require.NoError(t, err)
	legacy = DurableName("test", area, captureSuffix)
	_, err = js.AddStream(&nats.StreamConfig{
		Name: captureStreamOn("test"), Subjects: oldBuildCaptureSubjects("test"), Retention: nats.WorkQueuePolicy,
	})
	require.NoError(t, err)
	require.NoError(t, oldBuildBind(js, legacy))
	_, err = js.Publish(DeviceEventsSubject("test", "acme", "dev-1"), []byte("stored"))
	require.NoError(t, err)
	return srv, legacy, js
}

// GUARD: an old pod that recreates its filtered durable between the new reader's CONFIRMED delete
// and its own create is the work queue refusing the create, not a fault of the new pod. The start
// succeeds with the reader unbound, and the read loop keeps re-binding (each bind deletes the old
// name again) through a lost retry until it gets in and delivers.
func TestAnOldPodRecreatingItsDurableAfterAConfirmedDeleteDoesNotFailTheStart(t *testing.T) {
	area := uniqueArea("cap-legacy-race")
	srv, legacy, js := stageLegacyCapture(t, area)
	race := &legacyRaceJS{durable: legacy, races: 2} // lose the start, then lose the first retry

	_, readers := recorderRigWith(t, srv, area, recordNothing, func(n *NatsManager) {
		race.JetStreamContext = n.js
		n.js = race
	}, captureSuffix)
	require.Len(t, readers, 1)
	reader := readers[0].(*natsReader)
	require.Nil(t, reader.sub.Load(), "the start was meant to lose the race, so the reader is unbound")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	msg, err := reader.ReadMessage(ctx)
	require.NoError(t, err)
	require.Equal(t, "stored", string(msg.Value))
	require.NoError(t, msg.Ack())

	race.mu.Lock()
	deletes := race.deletes
	race.mu.Unlock()
	require.GreaterOrEqual(t, deletes, 3, "the start and a lost retry must each have deleted the old name before the winning one")
	_, err = js.ConsumerInfo(captureStreamOn("test"), legacy)
	require.ErrorIs(t, err, nats.ErrConsumerNotFound, "the old name is gone once the new reader is in")
}

// GUARD: only the work queue's own refusal is tolerated. A connection or configuration error from
// the broker on the same bind still fails the start.
func TestAFailedBindOtherThanTheWorkQueueRefusalStillFailsTheStart(t *testing.T) {
	for name, addErr := range map[string]error{
		"plain error":          errors.New("boom"),
		"other API error":      nats.ErrBadRequest,
		"refusal by text only": errors.New("nats: multiple non-filtered consumers not allowed on workqueue stream"),
	} {
		t.Run(name, func(t *testing.T) {
			area := uniqueArea("cap-legacy-other")
			srv, legacy, _ := stageLegacyCapture(t, area)
			race := &legacyRaceJS{durable: legacy, addErr: addErr}
			nmgr := NewNatsManager(testMicroservice(t, srv, area), core.NewNoOpLifecycleCallbacks(), func(n *NatsManager) error {
				_, err := n.NewReader(captureSuffix)
				return err
			})
			ctx := context.Background()
			require.NoError(t, nmgr.Initialize(ctx))
			race.JetStreamContext = nmgr.js
			nmgr.js = race
			t.Cleanup(func() {
				stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = nmgr.Stop(stopCtx)
			})
			require.Error(t, nmgr.Start(ctx), "a bind failure that is not the work queue's refusal must fail the start")
		})
	}
}
