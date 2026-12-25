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

type behind map[string]string

func (b behind) DeviceGateways(_ context.Context, tokens []string) (map[string]presence.Gateway, error) {
	out := map[string]presence.Gateway{}
	for _, t := range tokens {
		if g := b[t]; g != "" {
			out[t] = presence.Gateway{Token: g, ID: 7, Enabled: true}
		}
	}
	return out, nil
}

func gatewayProc(t *testing.T) (*model.Api, *CommandDeliveryProcessor, *fakeGateways, *recordingWriter) {
	t.Helper()
	realApiOnPostgres(t, "dcgatewaycommands")
	api, gateways, writer := realApi(t), &fakeGateways{}, &recordingWriter{}
	api.DefaultCommandTTL = 24 * time.Hour
	return api, &CommandDeliveryProcessor{Api: api, DeviceCommandsWriter: writer, GatewayCommands: gateways,
		Presence: presence.WithGateways(nil, behind{"child": "gw", "child2": "gw"})}, gateways, writer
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
	require.NotContains(t, sent.fields, "firstSentAt", "nothing was sent before")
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
	require.NotContains(t, gateways.sends[3].fields, "firstSentAt", "a refused send reached nobody")
}

// A publish nobody confirmed may have arrived: the next dispatch says since when.
func TestAnUnconfirmedGatewaySendIsNamedInTheNextOne(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	gateways.err = errors.New("no confirmation")
	queueFor(t, api, "c-1", "child")
	sweepOnce(t, proc)
	require.Equal(t, model.CommandQueued.String(), gateStatusOf(t, api, "c-1"))
	gateways.err = nil
	sweepOnce(t, proc)
	require.Len(t, gateways.sends, 2)
	require.NotEmpty(t, gateways.sends[1].fields["firstSentAt"])
	require.NotEqual(t, gateways.sends[0].fields["dispatchNonce"], gateways.sends[1].fields["dispatchNonce"])
}

// GUARD: kills a repeat under a new nonce (the first answer would be refused) and a repeat after
// the command ended.
func TestAnUnansweredGatewayCommandIsRepeatedUntilItEnds(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	queueFor(t, api, "c-1", "child")
	sweepOnce(t, proc)
	first := gateways.sends[0].fields

	proc.repeatGatewayCommands(context.Background(), time.Now())
	require.Len(t, gateways.sends, 1, "not due yet")

	at := time.Now().Add(model.GatewayRepeatAfter + time.Second)
	proc.repeatGatewayCommands(context.Background(), at)
	require.Len(t, gateways.sends, 2)
	require.Equal(t, first["dispatchNonce"], gateways.sends[1].fields["dispatchNonce"])
	require.NotEmpty(t, gateways.sends[1].fields["firstSentAt"])
	proc.repeatGatewayCommands(context.Background(), at)
	require.Len(t, gateways.sends, 2, "one repeat per interval")

	at = at.Add(model.GatewayRepeatAfter + time.Second)
	gatewayAnswer(proc, "gw", "child", "c-1", first["dispatchNonce"].(string))
	proc.repeatGatewayCommands(context.Background(), at)
	require.Len(t, gateways.sends, 2, "an answered command is not sent again")
	left, err := api.DueGatewayRepeats(core.WithSystemContext(context.Background()), at.Add(24*time.Hour), 10, 10)
	require.NoError(t, err)
	require.Empty(t, left)
}

// A gateway that is away costs one try per interval and pass, not one of the command's repeats.
func TestARepeatWaitsForAnAbsentGateway(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	queueFor(t, api, "c-1", "child")
	queueFor(t, api, "c-2", "child2")
	sweepOnce(t, proc)
	require.Len(t, gateways.sends, 2)
	gateways.err = messaging.ErrGatewayNotListening
	at := time.Now()
	for range 12 {
		at = at.Add(model.GatewayRepeatAfter + time.Second)
		proc.repeatGatewayCommands(context.Background(), at)
	}
	require.Len(t, gateways.sends, 2+12)
	gateways.err = nil
	proc.repeatGatewayCommands(context.Background(), at.Add(model.GatewayRepeatAfter+time.Second))
	require.Len(t, gateways.sends, 2+12+2)
}

// GUARD: kills a repeat to a gateway the device has left, or to another gateway that was created
// under the same token.
func TestARepeatGoesOnlyToTheGatewayTheDeviceIsBehindNow(t *testing.T) {
	for name, now := range map[string]presence.Gateway{
		"moved":     {Token: "gw-2", ID: 8, Enabled: true},
		"recreated": {Token: "gw", ID: 8, Enabled: true},
		"disabled":  {Token: "gw", ID: 7},
		"none":      {},
	} {
		t.Run(name, func(t *testing.T) {
			api, proc, gateways, _ := gatewayProc(t)
			queueFor(t, api, "c-1", "child")
			sweepOnce(t, proc)
			require.Len(t, gateways.sends, 1)
			stays := proc.Presence
			proc.Presence = presence.WithGateways(nil, oneGateway(now))
			at := time.Now().Add(model.GatewayRepeatAfter + time.Second)
			proc.repeatGatewayCommands(context.Background(), at)
			require.Len(t, gateways.sends, 1)
			proc.Presence = stays
			proc.repeatGatewayCommands(context.Background(), at.Add(model.GatewayRepeatAfter+time.Second))
			require.Len(t, gateways.sends, 2, "it waited, and was not given up")
		})
	}
}

type oneGateway presence.Gateway

func (g oneGateway) DeviceGateways(_ context.Context, tokens []string) (map[string]presence.Gateway, error) {
	out := map[string]presence.Gateway{}
	for _, t := range tokens {
		out[t] = presence.Gateway(g)
	}
	return out, nil
}

// GUARD: kills claiming a repeat on what an earlier read said of the command.
func TestARepeatIsDecidedAgainWhenItIsClaimed(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	queueFor(t, api, "c-1", "child")
	sweepOnce(t, proc)
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().Add(model.GatewayRepeatAfter + time.Second)
	due, err := api.DueGatewayRepeats(ctx, at, 10, 10)
	require.NoError(t, err)
	ready, err := api.ReadyGatewayRepeats(ctx, due, at)
	require.NoError(t, err)
	require.Len(t, ready, 1)
	gatewayAnswer(proc, "gw", "child", "c-1", gateways.sends[0].fields["dispatchNonce"].(string))
	claimed, err := api.ClaimGatewayRepeat(ctx, ready[0].Dispatch, at)
	require.NoError(t, err)
	require.False(t, claimed, "the answer came after the read")
}

// GUARD: kills one tenant's older backlog taking every place of a sweep.
func TestTenantsTakeTurnsWithOverdueRepeats(t *testing.T) {
	api, _, _, _ := gatewayProc(t)
	now := time.Now()
	system := core.WithSystemContext(context.Background())
	for i, tenant := range []string{"busy", "busy", "busy", "busy", "quiet"} {
		at := now.Add(time.Duration(i-10) * time.Minute)
		require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), tenant)).Create(&model.CommandGatewayDispatch{
			TenantId: tenant, CommandID: uint(i + 1), DispatchNonce: "n", Gateway: "gw", RepeatAt: &at}).Error)
	}
	tenants := func(perTenant, limit int) (out []string) {
		due, err := api.DueGatewayRepeats(system, now, perTenant, limit)
		require.NoError(t, err)
		for _, d := range due {
			out = append(out, d.TenantId)
		}
		return out
	}
	require.Equal(t, []string{"busy", "quiet"}, tenants(10, 2))
	require.Equal(t, []string{"busy", "quiet", "busy"}, tenants(2, 10))
}
