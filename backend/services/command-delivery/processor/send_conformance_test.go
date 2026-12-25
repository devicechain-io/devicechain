// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/logger"
)

type mqttBoundarySQL struct {
	logger.Interface
	count int
}

func (s *mqttBoundarySQL) Trace(context.Context, time.Time, func() (string, int64), error) {
	s.count++
}

func TestCommandSendConformance(t *testing.T) {
	type observation struct {
		calls, nonce string
		state        handoff.AttemptState
		sql          int
		failed       bool
	}
	const body = `{"token":"cmd","deviceToken":"pump","name":"stop","dispatchNonce":"%s"}`
	site := handoffqual.MQTT
	legacy := handoffqual.Fingerprint("pump", 0, []byte(fmt.Sprintf(body, "<nonce>")))
	frame := handoffqual.Fingerprint("pump", 0, []byte(fmt.Sprintf(body, "winner")))
	handoffqual.RunBoundary(t, site, []handoffqual.BoundaryCase[observation]{
		// Pinned at 04967d92a: one local CAS, no reservation RPC, then publish.
		{Name: "off", Wire: []handoffqual.Frame{legacy}, Want: observation{state: "SENT", sql: 1}},
		{Name: "open", Wire: []handoffqual.Frame{frame}, Want: observation{"reserve,prepare,begin,publish,save,settle,complete", "winner", handoff.HandedOff, 0, false}},
		{Name: "sealed", Want: observation{"reserve,prepare,begin", "", handoff.Reserved, 0, true}},
		{Name: "stale-proof", Want: observation{"reserve,prepare,begin,save,settle,complete", "winner", handoff.NotSent, 0, true}},
		{Name: "lost-begin", Want: observation{"reserve,prepare,begin", "", handoff.InFlight, 0, true}},
		{Name: "lost-puback-and-recording", Wire: []handoffqual.Frame{frame}, Want: observation{"reserve,prepare,begin,publish,reserve,save,settle,reserve,settle,complete", "winner", handoff.Unknown, 0, true}},
	}, func(t *testing.T, mode string) (handoffqual.WireWindow, observation) {
		proc, cmd, gate, writer := brokerFixture(t)
		wire := handoffqual.WireWindow{Site: site, Complete: true}
		ctx := core.WithTenant(t.Context(), cmd.TenantId)
		if mode == "off" {
			api := realApi(t)
			row, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "cmd", DeviceToken: "pump", Name: "stop"})
			require.NoError(t, err)
			trace := &mqttBoundarySQL{Interface: logger.Discard}
			api.RDB.Database.Logger = trace
			out := &recordingWriter{}
			proc.Api, proc.DeviceCommandsWriter = api, out
			sendErr := proc.deliverCommand(ctx, row, pathSweep, routing{})
			count := trace.count
			rows, err := api.CommandsByToken(ctx, []string{row.Token})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.NotEmpty(t, rows[0].DispatchNonce.String)
			require.Len(t, out.messages, 1)
			require.Equal(t, "cmd", string(out.messages[0].Key))
			require.Nil(t, out.messages[0].Headers)
			body := strings.Replace(string(out.messages[0].Value), rows[0].DispatchNonce.String, "<nonce>", 1)
			wire.Frames = []handoffqual.Frame{handoffqual.Fingerprint(out.devices[0], 0, []byte(body))}
			return wire, observation{calls: strings.Join(gate.calls, ","), state: handoff.AttemptState(rows[0].Status), sql: count, failed: sendErr != nil}
		}
		switch mode {
		case "sealed":
			gate.beginFailure = "sealed"
		case "stale-proof":
			gate.authorization = func(a *handoff.Envelope[handoff.Authorization]) { a.Body.SendHash[0]++ }
		case "lost-begin":
			gate.beginFailure = "lost begin reply"
		case "lost-puback-and-recording":
			writer.publishErr, gate.loseSettlementReply = context.DeadlineExceeded, true
			writer.onPublish = func() { require.Error(t, dispatchWithReservations(t, proc, cmd)) }
		}
		err := dispatchWithReservations(t, proc, cmd)
		if mode == "lost-puback-and-recording" {
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NotNil(t, gate.pending)
			client, newErr := cmddownlink.NewReservationClient(gate, gate, gate)
			require.NoError(t, newErr)
			restarted := procWith(proc.Api, writer)
			restarted.BrokerHandoff = &BrokerHandoff{Client: client, Binding: proc.BrokerHandoff.Binding}
			require.Error(t, dispatchWithReservations(t, restarted, cmd))
			require.NoError(t, client.ReplaySettlement(ctx, *gate.pending))
		}
		for range writer.publishes {
			wire.Frames = append(wire.Frames, handoffqual.Frame{Route: writer.envelope.DeviceToken, Digest: writer.wireHash})
		}
		receipt := gate.settlement.Body
		require.Zero(t, writer.legacyPublishes)
		if receipt.Attempt.WinningNonce != "" {
			require.Equal(t, gate.attempt, receipt.Attempt)
			require.Equal(t, gate.sendHash, receipt.SendHash)
			require.False(t, receipt.Rejected)
			require.True(t, receipt.Valid())
		}
		if mode == "open" {
			require.Equal(t, writer.ackHash, receipt.EvidenceHash)
			require.Equal(t, handoff.Digest(frame.Digest), gate.begun.Body.WireHash)
		}
		return wire, observation{strings.Join(gate.calls, ","), receipt.Attempt.WinningNonce, gate.state, 0, err != nil}
	})
}
