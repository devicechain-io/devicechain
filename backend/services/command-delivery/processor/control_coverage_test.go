// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestDispatchEntryPointCoverage(t *testing.T) {
	for _, name := range []string{"sweep", "startup-reconnect", "resume", "nudge"} {
		t.Run(name, func(t *testing.T) {
			api := realApi(t)
			pool, err := api.RDB.Database.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			ctx := core.WithTenant(context.Background(), "acme")
			cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: name, DeviceToken: "dev-one", Name: "reboot"})
			require.NoError(t, err)
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
			journal := controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
			t.Cleanup(func() { _ = journal.Close(context.Background()) })
			api.ControlJournal = journal

			// Only the advisory lock is simulated. Candidate listing, the SENT
			// write, and the journal all run against the real command store.
			store := ao4SweepAPI{api}
			writer := &recordingWriter{}
			route := "sweep"
			switch name {
			case "sweep":
				require.NoError(t, procWith(store, writer).sweepLocked(ctx))
			case "startup-reconnect":
				runCtx, cancel := context.WithCancel(ctx)
				t.Cleanup(cancel)
				proc := procWith(store, writer)
				proc.CommandResponsesReader = eofReader{}
				require.NoError(t, proc.ExecuteInitialize(runCtx))
				require.NoError(t, proc.ExecuteStart(runCtx))
				t.Cleanup(func() {
					cancel()
					require.NoError(t, proc.ExecuteStop(ctx))
				})
				require.Eventually(t, func() bool { return writer.count() == 1 }, 2*time.Second, 10*time.Millisecond)
			case "nudge":
				route = "nudge"
				procWith(store, writer).DrainDevice(ctx, "acme", cmd.DeviceToken)
			case "resume":
				route = "nudge"
				held, err := api.HoldCommand(ctx, cmd.ID)
				require.NoError(t, err)
				require.True(t, held)
				require.NoError(t, procWith(store, writer).ResumeDevice(ctx, "acme", cmd.DeviceToken))
			}
			require.Equal(t, 1, writer.count())
			writer.mu.Lock()
			messages := writer.messages
			writer.mu.Unlock()
			nonce := dispatchNonceOf(t, messages)
			require.NoError(t, journal.Close(ctx))

			var rows []controljournal.Row
			require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
			require.Len(t, rows, 1, "the delivered command must have a stage decision")
			row := rows[0]
			require.Equal(t, controljournal.StageCommandDispatch, row.Stage)
			require.Equal(t, cmd.Token+"/"+nonce, row.EffectID)
			require.Equal(t, cmd.Token, row.RelatedEffectID)
			require.Equal(t, route, row.BaselineReason)
			require.Equal(t, control.OutcomeWouldDefer, row.Decision.Result)
			require.Equal(t, control.ModeShadow, row.Mode)
			require.Equal(t, control.ActionContinue, row.Action)
		})
	}
}

type fencedHandoff struct{ *model.Api }

func (f fencedHandoff) CheckDispatchHandoff(context.Context, *model.Command, string) error {
	return context.DeadlineExceeded
}

func TestTransportHandoffIsRecheckedAfterClaim(t *testing.T) {
	for _, source := range []string{"mqtt1", "lwm2m", "sparkplug:host", "integration:lpwan"} {
		t.Run(source, func(t *testing.T) {
			api := realApi(t)
			ctx := core.WithTenant(context.Background(), "acme")
			cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "grant", DeviceToken: "dev-one", Name: "reboot"})
			require.NoError(t, err)
			writer := &recordingWriter{}
			proc := procWith(fencedHandoff{api}, writer)
			proc.SparkplugCommands, proc.LpwanDownlink = true, true
			err = proc.deliverCommand(ctx, cmd, pathSweep, routingOf(true, source))
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.Zero(t, writer.count())
			var stored model.Command
			require.NoError(t, api.RDB.DB(ctx).First(&stored, cmd.ID).Error)
			require.Equal(t, model.CommandQueued.String(), stored.Status)
			require.False(t, stored.SentTime.Valid)
			require.Zero(t, stored.DispatchFailures)
			require.NoError(t, procWith(api, writer).deliverCommand(ctx, &stored, pathSweep, routingOf(true, source)))
			require.Equal(t, 1, writer.count())
		})
	}
}
