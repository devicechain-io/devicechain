// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"context"
	"fmt"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
)

func TestGatewayConfigAreaPermissions(t *testing.T) {
	for area, p := range allAreaPermissions(t) {
		want := area == "device-management"
		require.Equal(t, want, p.publishes("inst1.acme.gateways.g.devices.c.desired"), area)
		require.Equal(t, want, p.subscribes("inst1.acme.gateways.g.devices.c.reports"), area)
		require.False(t, p.publishes("inst1.acme.gateways.g.devices.c.reports"), area)
		require.False(t, p.subscribes("inst1.acme.gateways.g.devices.c.desired"), area)
	}
}

func TestGatewayConfigMQTTIsolation(t *testing.T) {
	accounts, _ := downlinkAccounts(t, false)
	srv, port := mqttPermissionBroker(t, accounts)
	dm := dialAs(t, srv, LoginUser("device-management"), downlinkPassword)
	reports := make(chan string, 4)
	require.NoError(t, messaging.SubscribeGatewayReports(dm.nc, denyInstance, "device-management",
		func(_ context.Context, subject string, _ []byte) { reports <- subject }))

	received := make(chan string, 1)
	client := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(fmt.Sprintf("tcp://127.0.0.1:%d", port)).
		SetUsername(downlinkDeviceUser).SetPassword(downlinkPassword).SetClientID("gateway").
		SetProtocolVersion(4).SetAutoReconnect(false).
		SetDefaultPublishHandler(func(_ mqtt.Client, m mqtt.Message) { received <- m.Topic() }))
	require.NoError(t, mqtt.WaitTokenTimeout(client.Connect(), downlinkWait))
	t.Cleanup(func() { client.Disconnect(250) })

	own := "inst/acme/gateways/dev-1/devices/c/"
	require.NoError(t, messaging.SubscribeMqttConfirmed(client, own+"desired", 0, nil, downlinkWait))
	for _, foreign := range []string{"inst/acme/gateways/other/devices/c/", "inst/other/gateways/dev-1/devices/c/"} {
		require.ErrorIs(t, messaging.SubscribeMqttConfirmed(client, foreign+"desired", 0, nil, downlinkWait),
			messaging.ErrSubscriptionRefused, foreign)
		// MQTT can acknowledge a refused publish. The area must see only the final control.
		require.NoError(t, mqtt.WaitTokenTimeout(client.Publish(foreign+"reports", 0, false, "report"), downlinkWait))
	}
	require.NoError(t, mqtt.WaitTokenTimeout(client.Publish(own+"reports", 0, false, "report"), downlinkWait))
	select {
	case subject := <-reports:
		require.Equal(t, "inst.acme.gateways.dev-1.devices.c.reports", subject)
	case err := <-dm.errs:
		t.Fatal(err)
	case <-time.After(downlinkWait):
		t.Fatal("missing gateway report")
	}
	require.NoError(t, dm.nc.Publish("inst.acme.gateways.dev-1.devices.c.desired", []byte("revision")))
	select {
	case topic := <-received:
		require.Equal(t, own+"desired", topic)
	case err := <-dm.errs:
		t.Fatal(err)
	case <-time.After(downlinkWait):
		t.Fatal("missing gateway revision")
	}
}
