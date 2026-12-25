// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestDispatchRetriesUnfinishedSiblings(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failures int
	}{
		{"recovers", 2},
		{"exhausts", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, _, ctx := siblingRoutes(t)
			bad := enabledPolicies(t, api, ctx)[0].Rules[0]
			ms := &core.Microservice{InstanceId: "test", FunctionalArea: "notification-management"}
			reg := prometheus.NewRegistry()
			ms.UseMetricsRegistry(reg)
			metrics := NewNotifyMetrics(ms)
			n := NewPolicyNotifier(api, nil, 3, time.Second, nil, nil, metrics)
			var calls []string
			n.store = &fakeSecretStore{}
			n.adapters[model.ChannelTypeSMTP] = adapterFunc(func(context.Context, *RenderedNotification) error {
				calls = append(calls, "smtp")
				if tc.failures > 0 {
					tc.failures--
					return errors.New("endpoint unavailable")
				}
				return nil
			})
			n.adapters[model.ChannelTypeWebhook] = adapterFunc(func(context.Context, *RenderedNotification) error {
				calls = append(calls, "webhook")
				return nil
			})
			dead := &deadRecorder{}
			np := NewNotificationProcessor(ms, nil, core.NewNoOpLifecycleCallbacks(), n, deadletter.NewProducer(ms).NewSink(dead), metrics)
			ack := &recordingAck{}
			np.dispatchOne(ctx, msgWith(testAlarmSubject, validEventBytes(t), 1, ack))
			require.Equal(t, 1, ack.acked)
			states, err := api.OpenNotificationStates(ctx)
			require.NoError(t, err)
			require.Len(t, states, 1)
			require.EqualValues(t, 1, states[0].NotifyCount)
			if tc.name == "recovers" {
				require.Equal(t, []string{"smtp", "webhook", "smtp", "smtp"}, calls)
				require.Len(t, states[0].PagedTargetSet(), 2)
				require.Empty(t, dead.msgs)
				return
			}
			require.Len(t, dead.msgs, 1)
			require.Equal(t, []string{"tenant1"}, dead.tenants)
			letter, err := deadletter.Unmarshal(dead.msgs[0].Value)
			require.NoError(t, err)
			require.Equal(t, fmt.Sprintf("smtp-1 (rule %d)", bad.ID), letter.Detail)
			require.NotContains(t, letter.Summary, "nobody")
			require.Len(t, states[0].PagedTargetSet(), 1)
			const metric = "devicechain_notificationmanagement_unfinished_destinations_total"
			require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(fmt.Sprintf(`
# HELP %[1]s Destinations left undelivered after a partial alarm notification, by tenant and channel.
# TYPE %[1]s counter
%[1]s{channel="smtp-1",tenant="tenant1"} 1
`, metric)), metric))
			require.Len(t, calls, 4)
		})
	}
}

func TestSlowSiblingLeavesRoomForOtherTenant(t *testing.T) {
	api, n, ctx := siblingRoutes(t)
	other := core.WithTenant(context.Background(), "tenant2")
	seedRoute(t, api, other, "p", false, model.SeverityAny, "webhook-1", model.ChannelTypeWebhook)
	n.attempts, n.budget, n.timeout = 3, 2*time.Second, time.Minute
	attemptStarted, served := make(chan context.Context, 3), make(chan struct{}, 1)
	n.adapters[model.ChannelTypeSMTP] = adapterFunc(func(c context.Context, _ *RenderedNotification) error {
		attemptStarted <- c
		<-c.Done()
		return c.Err()
	})
	n.adapters[model.ChannelTypeWebhook] = adapterFunc(func(c context.Context, _ *RenderedNotification) error {
		if tenant, _ := core.TenantFromContext(c); tenant == "tenant1" {
			served <- struct{}{}
		}
		return nil
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = n.dispatch(ctx, raisedEvent("CRITICAL"))
	}()
	t.Cleanup(func() {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("slow dispatch did not finish")
		}
	})
	var firstAttempt context.Context
	select {
	case firstAttempt = <-attemptStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("slow destination did not start")
	}
	require.NoError(t, n.dispatch(other, raisedEvent("CRITICAL")))
	select {
	case <-firstAttempt.Done():
		t.Fatal("healthy tenant waited for the stalled destination")
	default:
	}
	select {
	case <-done:
		require.Len(t, served, 1, "slow destination spent the budget before its sibling got a turn")
	case <-time.After(5 * time.Second):
		t.Fatal("slow tenant's dispatch exceeded its budget")
	}
}

func siblingRoutes(t *testing.T) (*model.Api, *PolicyNotifier, context.Context) {
	t.Helper()
	api, n := fairnessRig(t)
	ctx := core.WithTenant(context.Background(), "tenant1")
	seedRoute(t, api, ctx, "p", false, model.SeverityAny, "smtp-1", model.ChannelTypeSMTP)
	seedRoute(t, api, ctx, "p", false, model.SeverityAny, "webhook-1", model.ChannelTypeWebhook)
	return api, n, ctx
}

// A partial delivery whose dead letter cannot be written is not acknowledged, so the broker
// redelivers it; it is acknowledged once the letter is written. On the final delivery the broker
// will not redeliver, so it is acknowledged and the loss is the sink's to count.
func TestPartialDeliveryNeedsItsDeadLetter(t *testing.T) {
	api, _, ctx := siblingRoutes(t)
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "notification-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	metrics := NewNotifyMetrics(ms)
	n := NewPolicyNotifier(api, nil, 1, time.Second, nil, nil, metrics)
	n.store = &fakeSecretStore{}
	n.adapters[model.ChannelTypeSMTP] = adapterFunc(func(context.Context, *RenderedNotification) error {
		return errors.New("endpoint unavailable")
	})
	n.adapters[model.ChannelTypeWebhook] = adapterFunc(func(context.Context, *RenderedNotification) error { return nil })
	dead := &deadRecorder{err: errors.New("stream unavailable")}
	np := NewNotificationProcessor(ms, nil, core.NewNoOpLifecycleCallbacks(), n, deadletter.NewProducer(ms).NewSink(dead), metrics)

	ack := &recordingAck{}
	np.dispatchOne(ctx, msgWith(testAlarmSubject, validEventBytes(t), 1, ack))
	require.Zero(t, ack.acked, "an unrecorded partial delivery must stay unacknowledged")

	dead.err = nil
	np.dispatchOne(ctx, msgWith(testAlarmSubject, validEventBytes(t), 2, ack))
	require.Equal(t, 1, ack.acked)
	require.Len(t, dead.msgs, 1)

	dead.err = errors.New("stream unavailable")
	last := &recordingAck{}
	np.dispatchOne(ctx, msgWith(testAlarmSubject, validEventBytes(t), messaging.MaxDeliver, last))
	require.Equal(t, 1, last.acked, "the broker will not redeliver the final delivery")
}
