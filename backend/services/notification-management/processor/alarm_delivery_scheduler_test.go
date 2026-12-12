// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-notification-management/config"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
)

func configuredScheduler(t *testing.T, n *PolicyNotifier, settings string) *EscalationScheduler {
	t.Helper()
	cfg := &config.NotificationManagementConfiguration{}
	require.NoError(t, core.LoadConfiguration([]byte(settings), cfg))
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "notification-management"}
	s := NewEscalationScheduler(ms, n.api, n, cfg, core.NewNoOpLifecycleCallbacks())
	require.NotNil(t, s, "held pages and pending clears need a scheduler even when escalation is disabled")
	require.NoError(t, s.Initialize(t.Context()))
	return s
}

func TestEscalationDisabledStillReleasesHeldInitialPages(t *testing.T) {
	for _, tc := range []struct {
		name       string
		settings   string
		suppressed bool
		wantCalls  int
	}{
		{"quiet hours", `{"escalationSweepSeconds":-1}`, false, 1},
		{"suppression", `{"escalationSweepSeconds":-1}`, true, 1},
		{"enabled control", `{}`, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := insideQuiet
			n, api, fa, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
			after := int32(60)
			_, err := api.UpdateNotificationPolicy(ctx, "p1", &model.NotificationPolicyUpdateRequest{
				EscalateAfterSeconds: dcgraphql.OptionalInt32{Set: true, Value: &after},
			}, nil)
			require.NoError(t, err)
			event := eventAt(dmcontract.AlarmEventRaised, "MAJOR", clock)
			if tc.suppressed {
				clock = outsideQuiet
				event = suppressedEvent(clock, clock.Add(time.Minute))
				n.SuppressionLookup = suppressionFunc(func(context.Context, []string) (map[string]SuppressionStatus, error) {
					return nil, nil // the window has ended by the first pass
				})
			}
			require.NoError(t, n.Notify(ctx, event))
			require.Zero(t, fa.calls)
			held := heldRows(t, api, ctx)
			require.Len(t, held, 1)
			require.Equal(t, tc.suppressed, held[0].HeldByWindow.Valid)

			s := configuredScheduler(t, n, tc.settings)
			clock = held[0].ReleaseAt.Add(time.Second)
			require.NoError(t, s.runOnce(t.Context()))
			require.Equal(t, 1, fa.calls)
			require.Empty(t, heldRows(t, api, ctx))

			// A policy escalation is now due. Only the enabled control may re-page.
			clock = clock.Add(2 * time.Minute)
			require.NoError(t, s.runOnce(t.Context()))
			require.Equal(t, tc.wantCalls, fa.calls)
			states, err := api.OpenNotificationStates(ctx)
			require.NoError(t, err)
			require.Len(t, states, 1)
			require.Equal(t, tc.wantCalls-1, states[0].EscalationLevel)
		})
	}
}

func TestEscalationDisabledStillPicksUpPendingClearOnce(t *testing.T) {
	n, rec, ctx := clearHarness(t, true)
	raised := time.Now().UTC().Add(time.Second)
	require.NoError(t, n.Notify(ctx, cycleEvent(dmcontract.AlarmEventRaised, raised, raised)))
	require.NoError(t, n.api.MarkCleared(ctx, "a1", "k", "CRITICAL", raised, raised.Add(time.Second)))

	s := configuredScheduler(t, n, `{"escalationSweepSeconds":-1}`)
	n.now = func() time.Time { return raised.Add(10 * time.Minute) }
	require.NoError(t, s.runOnce(t.Context()))
	require.NoError(t, s.runOnce(t.Context()))
	require.Equal(t, []string{"RAISED", "CLEARED"}, rec.types())
}
