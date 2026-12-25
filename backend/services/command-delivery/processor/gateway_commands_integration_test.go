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
	"github.com/devicechain-io/dc-microservice/ota"
)

type gatewaySend struct {
	gateway, child string
	fields         map[string]any
}

type fakeGateways struct {
	sends []gatewaySend
	err   error
	// during runs once, while the first publish is still on its way.
	during func()
}

func (f *fakeGateways) PublishGatewayCommand(_ context.Context, _, gateway, child string, body []byte) error {
	fields := map[string]any{}
	if err := json.Unmarshal(body, &fields); err != nil {
		return err
	}
	f.sends = append(f.sends, gatewaySend{gateway, child, fields})
	err := f.err
	if during := f.during; during != nil {
		f.during = nil
		during()
	}
	return err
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
	gateways.err = nil
	at := time.Now().Add(model.GatewayRepeatAfter + time.Second)
	proc.repeatGatewayCommands(context.Background(), at)
	require.Len(t, gateways.sends, 4)
	require.Equal(t, gateways.sends[0].fields["dispatchNonce"], gateways.sends[2].fields["dispatchNonce"])
	gatewayAnswer(proc, "gw", "child", "c-1", gateways.sends[0].fields["dispatchNonce"].(string))
	require.Equal(t, model.CommandSuccessful.String(), gateStatusOf(t, api, "c-1"))

	_, _, err := api.ExpireStale(core.WithSystemContext(context.Background()), time.Now().Add(48*time.Hour))
	require.NoError(t, err)
	found, err := api.CommandsByToken(gateTenantCtx(), []string{"c-2"})
	require.NoError(t, err)
	require.Equal(t, model.CommandTimeout.String(), found[0].Status)
	require.Equal(t, model.OutcomeUnknown.String(), found[0].Outcome.String)
}

// GUARD: kills taking a command back after a repeat of it was sent. The first publish was slow and
// reached nobody, but by then the gateway had connected and another replica had repeated it.
func TestALateRefusalDoesNotTakeBackARepeatedCommand(t *testing.T) {
	for name, repeat := range map[string]error{"delivered": nil, "reached nobody": messaging.ErrGatewayNotListening} {
		t.Run(name, func(t *testing.T) {
			api, proc, gateways, _ := gatewayProc(t)
			queueFor(t, api, "c-1", "child")
			gateways.err = messaging.ErrGatewayNotListening
			gateways.during = func() {
				gateways.err = repeat
				require.NoError(t, api.GatewayConnected(gateTenantCtx(), "gw", time.Now()))
				proc.repeatGatewayCommands(context.Background(), time.Now())
			}
			sweepOnce(t, proc)
			require.Len(t, gateways.sends, 2)
			require.Equal(t, model.CommandSent.String(), gateStatusOf(t, api, "c-1"))
			require.Equal(t, gateways.sends[0].fields["dispatchNonce"], gateways.sends[1].fields["dispatchNonce"])

			gateways.err = nil
			proc.repeatGatewayCommands(context.Background(), time.Now().Add(2*time.Hour))
			require.Len(t, gateways.sends, 3, "it is still repeated")
		})
	}
}

// GUARD: kills one tenant keeping the sweep for as long as its gateways are slow, and the commands
// it did not get to waiting behind the ones it did.
func TestATenantsRepeatsStopWhenItsTimeIsUp(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	queueFor(t, api, "c-1", "child")
	queueFor(t, api, "c-2", "child2")
	sweepOnce(t, proc)
	require.Len(t, gateways.sends, 2)
	defer func(was time.Duration) { gatewayTenantBudget = was }(gatewayTenantBudget)
	gatewayTenantBudget = 0
	at := time.Now().Add(model.GatewayRepeatAfter + time.Second)
	proc.repeatGatewayCommands(context.Background(), at)
	require.Len(t, gateways.sends, 3)
	proc.repeatGatewayCommands(context.Background(), at)
	require.Len(t, gateways.sends, 4)
	require.NotEqual(t, gateways.sends[2].child, gateways.sends[3].child)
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
	require.Equal(t, true, gateways.sends[1].fields["repeated"])
	proc.repeatGatewayCommands(context.Background(), at)
	require.Len(t, gateways.sends, 2, "one repeat per interval")

	at = at.Add(model.GatewayRepeatAfter + time.Second)
	gatewayAnswer(proc, "gw", "child", "c-1", first["dispatchNonce"].(string))
	proc.repeatGatewayCommands(context.Background(), at)
	require.Len(t, gateways.sends, 2, "an answered command is not sent again")
	left, err := api.GatewayRepeatTenants(context.Background(), at.Add(24*time.Hour))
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

// GUARD: kills a repeat to a gateway the device has left, to another agent store, or for another
// device under the same token.
func TestARepeatGoesOnlyWhereTheDispatchWent(t *testing.T) {
	for name, now := range changedGateways() {
		t.Run(name, func(t *testing.T) {
			api, proc, gateways, _ := gatewayProc(t)
			dm := proc.Gateways.(*assigned)
			queueFor(t, api, "c-1", "child")
			sweepOnce(t, proc)
			require.Len(t, gateways.sends, 1)
			was := dm.now["child"]
			dm.now["child"] = now
			at := time.Now().Add(model.GatewayRepeatAfter + time.Second)
			proc.repeatGatewayCommands(context.Background(), at)
			require.Len(t, gateways.sends, 1)
			dm.now["child"] = was
			proc.repeatGatewayCommands(context.Background(), at.Add(model.GatewayRepeatAfter+time.Second))
			require.Len(t, gateways.sends, 2, "it waited, and was not given up")
		})
	}
}

// GUARD: kills claiming a repeat on what an earlier read said of the command.
func TestARepeatIsDecidedAgainWhenItIsClaimed(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	queueFor(t, api, "c-1", "child")
	sweepOnce(t, proc)
	at := time.Now().Add(model.GatewayRepeatAfter + time.Second)
	due, err := api.DueGatewayRepeats(gateTenantCtx(), at, 10)
	require.NoError(t, err)
	ready, err := api.ReadyGatewayRepeats(gateTenantCtx(), due, at)
	require.NoError(t, err)
	require.Len(t, ready, 1)
	gatewayAnswer(proc, "gw", "child", "c-1", gateways.sends[0].fields["dispatchNonce"].(string))
	claimed, err := api.ClaimGatewayRepeat(gateTenantCtx(), ready[0].Dispatch, at)
	require.NoError(t, err)
	require.False(t, claimed, "the answer came after the read")
}

// GUARD: kills repeating for longer than an agent remembers a command.
func TestARepeatStopsLongBeforeTheAgentForgets(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	created := queueFor(t, api, "c-1", "child")
	require.NoError(t, api.RDB.DB(gateTenantCtx()).Model(created).Update("expires_at", time.Now().Add(60*24*time.Hour)).Error)
	sweepOnce(t, proc)
	proc.repeatGatewayCommands(context.Background(), time.Now().Add(7*24*time.Hour-time.Minute))
	require.Len(t, gateways.sends, 2)
	proc.repeatGatewayCommands(context.Background(), time.Now().Add(7*24*time.Hour+2*time.Hour))
	require.Len(t, gateways.sends, 2)
	require.Equal(t, model.CommandSent.String(), gateStatusOf(t, api, "c-1"), "it ends at its own deadline")
}

// GUARD: kills a restarted agent waiting for the hourly repeat, and a report of one gateway, or one
// that is not the first after a connect, making other commands due.
func TestAConnectedAgentsOpenCommandsAreDueAtOnce(t *testing.T) {
	api, proc, gateways, _ := gatewayProc(t)
	queueFor(t, api, "c-1", "child")
	sweepOnce(t, proc)
	report := func(gateway string, connected bool) {
		status := &ota.EdgeAgentStatus{Version: "2.1.0", OS: "linux", Arch: "arm64", StartedAt: time.Now(), EverySeconds: 60,
			CommandsEnabled: true, StoreID: "5f0c2a52-9a53-4a0e-8d0c-3a4f4b1f2c11", Connected: connected}
		body, err := json.Marshal(ota.EdgeStatusReport{V: ota.ReportVersion, Kind: ota.KindEdgeStatus, Agent: status})
		require.NoError(t, err)
		proc.HandleGatewayReport(context.Background(), "inst.acme.device-reports."+gateway, body)
		proc.repeatGatewayCommands(context.Background(), time.Now())
	}
	report("gw", false)
	report("another", true)
	require.Len(t, gateways.sends, 1)
	report("gw", true)
	require.Len(t, gateways.sends, 2)
}

// GUARD: kills one tenant's backlog taking the places of another, and an unlimited pass.
func TestOneTenantsBacklogLeavesTheOthersTheirRepeats(t *testing.T) {
	api, _, _, _ := gatewayProc(t)
	now := time.Now()
	for i, tenant := range []string{"busy", "busy", "busy", "quiet"} {
		at := now.Add(time.Duration(i-10) * time.Minute)
		require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), tenant)).Create(&model.CommandGatewayDispatch{
			TenantId: tenant, CommandID: uint(i + 1), DispatchNonce: "n", Gateway: "gw", StoreId: "s", FirstSentAt: now, RepeatAt: &at}).Error)
	}
	tenants, err := api.GatewayRepeatTenants(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, []string{"busy", "quiet"}, tenants)
	due, err := api.DueGatewayRepeats(core.WithTenant(context.Background(), "busy"), now, 2)
	require.NoError(t, err)
	require.Len(t, due, 2)
	require.EqualValues(t, 1, due[0].CommandID)
}
