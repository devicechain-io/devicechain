// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

// quarantineStatusApi is fakeAuthApi with the token quarantine and control policy reads ServeFrontend
// requires. They are never reached here: ServeFrontend is held on its replay-stream read, before any request.
type quarantineStatusApi struct{ fakeAuthApi }

func (quarantineStatusApi) DeviceTokenQuarantineStatus(context.Context, string) (*model.DeviceTokenTombstone, *model.TokenQuarantinedError, error) {
	return nil, nil, nil
}

func (quarantineStatusApi) CheckMQTT5Session(context.Context) error { return nil }

func (quarantineStatusApi) DownlinkMode(context.Context) (control.Mode, error) {
	return control.ModeShadow, nil
}

// 🔴 A STALLED PREVIEW START MUST NOT STALL DEVICE CONNECTS. ServeFrontend reads the replay stream
// over the broker before it subscribes, and it holds a lock across that round trip. If that lock is
// the one the broker callout's dispatch takes for every device CONNECT (mu), a replay-stream read the
// broker never answers parks every device connect on this replica for the door window. Here the
// read is held unanswered (a subscriber on the stream's STREAM.INFO subject that never replies, on
// a broker with no JetStream to answer it instead), and a device's broker callout request is driven
// meanwhile: it must be admitted and answered within its normal bound.
func TestAStalledPreviewStartDoesNotStallTheBrokerCallout(t *testing.T) {
	broker, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.WaitForShutdown)
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	conn, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)

	creds, err := natsauth.GenerateCredentials()
	require.NoError(t, err)
	r := mustResponder(t, conn, quarantineStatusApi{fakeAuthApi{authFn: func(context.Context, *model.PresentedCredential) (*model.Device, error) {
		return sensorDevice(), nil
	}}}, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, nil)
	require.NoError(t, r.Start())
	t.Cleanup(func() { _ = r.Stop() })

	held := make(chan struct{}, 1)
	hold, err := conn.Subscribe("$JS.API.STREAM.INFO."+messaging.MQTT5ReplayStream("inst-1"), func(*nats.Msg) {
		select {
		case held <- struct{}{}:
		default:
		}
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = hold.Unsubscribe() })
	require.NoError(t, messaging.ConfirmSubscribed(conn))

	seed, _, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	_, listenerPublic, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	served := make(chan error, 1)
	go func() { served <- r.ServeFrontend(seed, listenerPublic) }()
	select {
	case <-held:
	case err := <-served:
		t.Fatalf("premise: ServeFrontend returned (%v) before reading the replay stream", err)
	case <-time.After(5 * time.Second):
		t.Fatal("premise: ServeFrontend never read the replay stream")
	}

	kp, err := nkeys.CreateServer()
	require.NoError(t, err)
	g := &calloutBoundsRig{t: t, conn: conn, r: r, kp: kp}
	admitted := make(chan *nats.Subscription, 1)
	start := time.Now()
	go func() { admitted <- g.send() }()
	var sub *nats.Subscription
	select {
	case sub = <-admitted:
	case <-time.After(time.Second):
		t.Fatal("a device's broker callout request waited on the stalled MQTT 5 Preview start")
	}
	isDenied, answered := denied(t, sub, 2*time.Second)
	require.True(t, answered, "a device's broker callout request was not answered while the Preview start was stalled")
	require.False(t, isDenied, "premise: the device connect is one the callout grants")
	require.Less(t, time.Since(start), messaging.MQTT5DoorWindow/2,
		"the broker callout answered only after the stalled Preview start gave up")

	select {
	case err := <-served:
		require.ErrorContains(t, err, "replay stream", "the unanswered read is what ServeFrontend fails on")
	case <-time.After(messaging.MQTT5DoorWindow + 5*time.Second):
		t.Fatal("ServeFrontend outlived its own replay-stream read deadline")
	}
}
