// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth_test

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/streams"
)

// An event-processing upgraded without the instance infrastructure has a login that may not publish
// to resolved-events. Its writer sees a timeout, as it does with the broker away; PublishDenied
// tells the two apart, and stores nothing where the publish is allowed.
func TestPublishDeniedIsToldFromAnOutage(t *testing.T) {
	const instance = "den"
	subject := instance + ".acme." + streams.ResolvedEvents
	subjects := instance + ".*." + streams.ResolvedEvents
	stream := instance + "_" + streams.ResolvedEvents
	ctx := func() context.Context {
		c, cancel := context.WithTimeout(core.WithTenant(context.Background(), "acme"), 2*time.Second)
		t.Cleanup(cancel)
		return c
	}
	for name, opts := range map[string][]permtest.Option{
		"allowed": nil,
		// The publish alone: its writer waits out the publish, as in an outage.
		"publish denied": {permtest.Without(subjects)},
		// Every right a v2.0 broker does not give: the publish, and what a writer watches its readers by.
		"writer denied": {permtest.Without(subjects),
			permtest.Without("$JS.API.CONSUMER.INFO." + stream + "." + instance + "_event-management_" + streams.ResolvedEvents),
			permtest.WithoutSubscribe("$JS.EVENT.ADVISORY.STREAM.LEADER_ELECTED." + stream)},
	} {
		t.Run(name, func(t *testing.T) {
			b := permtest.Start(t, instance, append(opts, permtest.WithOpenUser())...)
			nmgr := deployedOver(t, b, instance, "event-processing")
			writer, err := nmgr.NewWriter(streams.ResolvedEvents)
			require.NoError(t, err)

			denied, err := nmgr.PublishDenied(ctx(), streams.ResolvedEvents)
			require.NoError(t, err)
			require.Equal(t, name != "allowed", denied)

			js, err := b.ConnectOpen(t).JetStream()
			require.NoError(t, err)
			_, err = js.GetLastMsg(stream, subject)
			require.ErrorIs(t, err, nats.ErrMsgNotFound, "the check stored something")

			err = writer.WriteMessages(ctx(), messaging.Message{Value: []byte("x")})
			switch name {
			case "allowed":
				require.NoError(t, err)
			case "publish denied":
				require.ErrorIs(t, err, context.DeadlineExceeded)
			default: // it cannot measure the stream either, and so holds back
				require.ErrorIs(t, err, messaging.ErrStreamBackpressure)
			}

			nmgr.Conn().Close()
			_, err = nmgr.PublishDenied(ctx(), streams.ResolvedEvents)
			require.Error(t, err, "with no broker the check gives no answer")
		})
	}
}
