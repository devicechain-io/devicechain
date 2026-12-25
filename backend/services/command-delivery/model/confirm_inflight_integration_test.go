// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The transport can consume the envelope and confirm before the publisher's stream write has
// returned, or after it timed out. The publisher's own open attempt must not refuse it.
func TestConfirmBeforeTheShadowPublisherSettlesPG(t *testing.T) {
	for _, c := range []struct {
		name, change string
		wins         bool
	}{
		{"answered", "", true},
		{"timed out", "", true},
		{"another holder", "UPDATE command_dispatch_reservations SET attempt = jsonb_set(attempt::jsonb, '{Holder,Workload}', '\"another\"')::text", false},
		{"unknown", "UPDATE command_dispatch_reservations SET state = 'UNKNOWN'", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			api := newPostgresApiOn(t, "dcconfirm_inflight")
			sys := api.RDB.DB(core.WithSystemContext(t.Context()))
			require.NoError(t, sys.Exec("TRUNCATE commands, command_dispatch_reservations, command_shadow_boots CASCADE").Error)
			t.Setenv("DC_POD_NAME", "cd-0")
			t.Setenv("DC_POD_UID", "cd-0-uid")
			ms := api.RDB.Microservice
			require.NoError(t, api.RegisterShadowBoot(t.Context(), ms, cj.NewOwner(ms, cj.CommandDelivery)))
			// Claims checks run, for an ordinary tenant, whatever the build constant says.
			api.commandBoundary = func(*cj.Row, control.Activation, control.PolicyStamp) control.Action { return control.ActionDefer }
			ctx := core.WithTenant(t.Context(), "acme")
			cmd := pgCommand(t, api, ctx, "send", "pump", CommandQueued, time.Time{}, time.Time{}, "")
			claim, leave, err := api.enterShadowSend(ctx, true)
			require.NoError(t, err)
			defer leave()
			nonce, won, err := api.MarkSent(claim, cmd.ID)
			require.NoError(t, err)
			require.True(t, won)
			if c.change != "" {
				require.NoError(t, sys.Exec(c.change).Error)
			}

			next, won, err := api.ConfirmDispatch(ctx, cmd.Token, nonce)
			require.NoError(t, err)
			require.Equal(t, c.wins, won)
			if !c.wins {
				require.Equal(t, nonce, loadOrFail(t, api, ctx, cmd.ID).DispatchNonce.String)
				return
			}
			require.NotEqual(t, nonce, next)

			// The publisher's write returns: its attempt still closes, and it cannot take the
			// command back from the transport.
			var sendErr error
			if c.name == "timed out" {
				sendErr = context.DeadlineExceeded
			}
			open, err := SettleShadowPublish(claim, cmd.ID, nonce, sendErr, sendErr == nil)
			require.NoError(t, err)
			require.False(t, open)
			require.NoError(t, checkShadowDispatches(sys, api.shadow.boot.BootID))
			_, released, err := api.ReleaseClaim(ctx, cmd.ID, nonce)
			require.NoError(t, err)
			require.False(t, released)
			row := loadOrFail(t, api, ctx, cmd.ID)
			require.Equal(t, CommandSent.String(), row.Status)
			require.Equal(t, next, row.DispatchNonce.String)
		})
	}
}
