// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

// Worker A's lease expires while its send is still running, and worker B takes the held row over.
// A's late result, a page or a failure, must leave B's row as it is.
func TestIntegrationHeldLeaseExpiresDuringTheSend(t *testing.T) {
	api, replica, base := escalationPostgres(t)
	for _, outcome := range []string{"sent", "failed"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, cancel := context.WithCancel(core.WithTenant(base, fmt.Sprintf("held-%s-%d", outcome, time.Now().UnixNano())))
			defer cancel()
			_, err := api.CreateNotificationChannel(ctx, &model.NotificationChannelCreateRequest{Token: "smtp-1", ChannelType: model.ChannelTypeSMTP, Enabled: true,
				Config: strPointer(`{"host":"smtp.example.com","from":"alarms@example.com"}`)})
			require.NoError(t, err)
			_, err = api.CreateNotificationPolicy(ctx, &model.NotificationPolicyCreateRequest{Token: "p1", Enabled: true,
				Rules: []*model.NotificationRuleCreateRequest{{Severity: model.SeverityAny, ChannelToken: "smtp-1", Recipients: strPointer(`["ops@x.com"]`)}}})
			require.NoError(t, err)
			policies := enabledPolicies(t, api, ctx)
			at := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
			event := eventAt("RAISED", "MAJOR", at)
			require.NoError(t, api.DeferNotifications(ctx, []*model.NotificationDeferral{{AlarmToken: "a1", AlarmKey: "k", PolicyId: policies[0].ID,
				Severity: "MAJOR", OccurredTime: at, ReleaseAt: at, Event: datatypes.JSON(mustJSON(event))}}))

			worker := func(api *model.Api, send func(int) error) (*PolicyNotifier, *funcAdapter) {
				fa := &funcAdapter{fn: send}
				n := testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMTP: fa})
				n.api, n.store, n.attempts, n.budget = api, &fakeSecretStore{}, 1, time.Second
				return n, fa
			}
			aSending, aMayFinish, aDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			a, sendA := worker(api, func(int) error {
				close(aSending)
				<-aMayFinish
				if outcome == "failed" {
					return context.DeadlineExceeded
				}
				return nil
			})
			b, sendB := worker(replica, func(int) error {
				before := heldRows(t, api, ctx)
				require.Len(t, before, 1)
				close(aMayFinish)
				<-aDone
				require.Equal(t, before, heldRows(t, api, ctx), "A changed B's row")
				return nil
			})
			go func() { aDone <- a.ReleaseHeld(ctx, policies, time.Now()) }()
			<-aSending
			require.NoError(t, b.ReleaseHeld(ctx, policies, time.Now()))
			require.Zero(t, sendB.calls, "B sent while A held the lease")
			for sendB.calls == 0 {
				require.NoError(t, ctx.Err(), "B never took the expired lease over")
				time.Sleep(250 * time.Millisecond)
				require.NoError(t, b.ReleaseHeld(ctx, policies, time.Now()))
			}
			require.Equal(t, 1, sendA.calls)
			require.Equal(t, 1, sendB.calls)
			require.Empty(t, heldRows(t, api, ctx))
		})
	}
}
