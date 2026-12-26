// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-command-delivery/presence"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
)

type gatewaySend struct {
	gateway, child string
	fields         map[string]any
}

type fakeGateways struct {
	sends []gatewaySend
	err   error
}

func (f *fakeGateways) PublishGatewayCommand(_ context.Context, _, gateway, child string, body []byte) error {
	fields := map[string]any{}
	if err := json.Unmarshal(body, &fields); err != nil {
		return err
	}
	f.sends = append(f.sends, gatewaySend{gateway, child, fields})
	return f.err
}

// assigned is device-management's answer, which a test changes while the processor may still
// remember the last one.
type assigned struct{ now, remembered map[string]presence.Gateway }

func (a *assigned) DeviceGateways(context.Context, []string) (map[string]presence.Gateway, error) {
	return a.remembered, nil
}

func (a *assigned) CurrentGateway(_ context.Context, device string) (presence.Gateway, error) {
	return a.now[device], nil
}

func behindGateway() map[string]presence.Gateway {
	g := presence.Gateway{Token: "gw", StoreID: "store-1", DeviceID: 5, Enabled: true}
	return map[string]presence.Gateway{"child": g, "child2": g}
}

func gatewayProc(t *testing.T) (*model.Api, *CommandDeliveryProcessor, *fakeGateways, *recordingWriter) {
	t.Helper()
	realApiOnPostgres(t, "dcgatewaycommands")
	api, gateways, writer := realApi(t), &fakeGateways{}, &recordingWriter{}
	api.DefaultCommandTTL = 24 * time.Hour
	dm := &assigned{now: behindGateway(), remembered: behindGateway()}
	return api, &CommandDeliveryProcessor{Api: api, DeviceCommandsWriter: writer, GatewayCommands: gateways,
		Gateways: dm, Presence: presence.WithGateways(nil, dm)}, gateways, writer
}

func gatewayAnswer(proc *CommandDeliveryProcessor, gateway, child, token, nonce string) {
	body, _ := json.Marshal(map[string]any{"commandToken": token, "success": true, "dispatchNonce": nonce})
	proc.HandleGatewayResponse(context.Background(), "inst.acme.gateways."+gateway+".devices."+child+".responses", body)
}

// The whole exchange: the command leaves on the gateway's subject and nowhere else, and the
// answer the gateway sends settles it.
func TestACommandForADeviceBehindAGatewayGoesThroughIt(t *testing.T) {
	api, proc, gateways, writer := gatewayProc(t)
	queueFor(t, api, "c-1", "child")
	queueFor(t, api, "c-2", "direct")
	sweepOnce(t, proc)

	require.Equal(t, []string{"direct"}, writer.devices)
	require.Len(t, gateways.sends, 1)
	sent := gateways.sends[0]
	require.Equal(t, "gw", sent.gateway)
	require.Equal(t, "child", sent.child)
	require.NotEmpty(t, sent.fields["expiresAt"], "a gateway that keeps a command must know when it is too late")
	require.NotContains(t, sent.fields, "repeated", "nothing was sent before")
	require.Equal(t, "store-1", sent.fields["storeId"])
	require.Equal(t, "5", sent.fields["deviceIncarnation"])
	require.Equal(t, model.CommandSent.String(), gateStatusOf(t, api, "c-1"))

	nonce := sent.fields["dispatchNonce"].(string)
	gatewayAnswer(proc, "other", "child", "c-1", nonce)
	gatewayAnswer(proc, "gw", "child2", "c-1", nonce)
	gatewayAnswer(proc, "gw", "child", "c-1", "another-dispatch")
	require.Equal(t, model.CommandSent.String(), gateStatusOf(t, api, "c-1"), "only its gateway answers, for its device and dispatch")
	gatewayAnswer(proc, "gw", "child", "c-1", nonce)
	require.Equal(t, model.CommandSuccessful.String(), gateStatusOf(t, api, "c-1"))
}

// GUARD: kills recording a command as sent when no gateway took it, and spending its attempts.
func TestACommandWaitsWhileItsGatewayIsNotListening(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	api.MaxDispatchFailures = 1
	gateways.err = messaging.ErrGatewayNotListening
	queueFor(t, api, "c-1", "child")
	queueFor(t, api, "c-2", "child2")
	for range 3 {
		sweepOnce(t, proc)
	}
	require.Len(t, gateways.sends, 3, "one refusal speaks for every device behind the gateway")
	require.Equal(t, model.CommandQueued.String(), gateStatusOf(t, api, "c-1"))

	gateways.err = nil
	sweepOnce(t, proc)
	require.Equal(t, model.CommandSent.String(), gateStatusOf(t, api, "c-1"))
	require.Equal(t, model.CommandSent.String(), gateStatusOf(t, api, "c-2"))
	require.NotContains(t, gateways.sends[3].fields, "repeated", "a refused send reached nobody")
}

// GUARD: kills taking back a command whose publish nobody confirmed. The gateway may have it, so it
// is not queued or cancellable again and never reads as not delivered: the same dispatch is
// repeated, and without an answer the command ends with its outcome unknown.
func TestAnUnconfirmedGatewaySendStaysSent(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	api.MaxDispatchFailures = 1
	gateways.err = errors.New("no confirmation")
	queueFor(t, api, "c-1", "child")
	queueFor(t, api, "c-2", "child")
	sweepOnce(t, proc)
	sweepOnce(t, proc)
	require.Len(t, gateways.sends, 2, "one dispatch each")
	for _, token := range []string{"c-1", "c-2"} {
		_, err := api.CancelCommand(gateTenantCtx(), token)
		require.NoError(t, err)
		require.Equal(t, model.CommandSent.String(), gateStatusOf(t, api, token))
	}
	_, _, err := api.ExpireStale(core.WithSystemContext(context.Background()), time.Now().Add(48*time.Hour))
	require.NoError(t, err)
	found, err := api.CommandsByToken(gateTenantCtx(), []string{"c-2"})
	require.NoError(t, err)
	require.Equal(t, model.CommandTimeout.String(), found[0].Status)
	require.Equal(t, model.OutcomeUnknown.String(), found[0].Outcome.String)
}

// changedGateways are the answers under which a command must not go to the gateway first chosen.
func changedGateways() map[string]presence.Gateway {
	return map[string]presence.Gateway{
		"moved":           {Token: "gw-2", StoreID: "store-2", DeviceID: 5, Enabled: true},
		"new store":       {Token: "gw", StoreID: "store-2", DeviceID: 5, Enabled: true},
		"replaced device": {Token: "gw", StoreID: "store-1", DeviceID: 6, Enabled: true},
		"disabled":        {Token: "gw", StoreID: "store-1", DeviceID: 5},
		"commands off":    {Token: "gw", DeviceID: 5, Enabled: true},
		"none":            {},
	}
}

// GUARD: kills sending on a remembered assignment. The device was moved after it was remembered.
func TestAClaimAsksAgainWhichGatewayCarriesTheDevice(t *testing.T) {
	for name, now := range changedGateways() {
		if name == "new store" {
			continue // a first dispatch goes to whatever store is there
		}
		t.Run(name, func(t *testing.T) {
			api, proc, gateways, writer := gatewayProc(t)
			created := queueFor(t, api, "c-1", "child")
			require.NoError(t, api.RDB.DB(gateTenantCtx()).Model(created).Update("device_incarnation", 5).Error)
			proc.Gateways.(*assigned).now["child"] = now
			sweepOnce(t, proc)
			require.Empty(t, gateways.sends)
			require.Empty(t, writer.devices)
			require.Equal(t, model.CommandQueued.String(), gateStatusOf(t, api, "c-1"))
		})
	}
}
