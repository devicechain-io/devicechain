// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGatewayDesiredSubjectBindsChildAndTenant(t *testing.T) {
	const own = "i.t.gateways.g.devices.c.desired"
	require.Equal(t, own, GatewayDesiredSubject("i", "t", "g", "c"))
	require.True(t, MatchesGatewayDesiredSubject(own, "i", "t", "g", "c"))
	for _, subject := range []string{
		"i.t.gateways.g.devices.sibling.desired",
		"i.other.gateways.g.devices.c.desired",
		"i.t.gateways.other.devices.c.desired",
		"other.t.gateways.g.devices.c.desired",
		"i.t.gateways.g.devices.c.reports",
		own + ".extra",
	} {
		require.False(t, MatchesGatewayDesiredSubject(subject, "i", "t", "g", "c"), subject)
	}
	require.False(t, MatchesGatewayDesiredSubject("i.t.gateways.g.devices.*.desired", "i", "t", "g", "*"))
}

func TestGatewayReportSubject(t *testing.T) {
	const own = "i.t.gateways.g.devices.c.reports"
	require.Equal(t, own, GatewayReportsSubject("i", "t", "g", "c"))
	tenant, gateway, child, ok := ParseGatewayReportSubject("i", own)
	require.True(t, ok)
	require.Equal(t, []string{"t", "g", "c"}, []string{tenant, gateway, child})
	for _, subject := range []string{
		"other.t.gateways.g.devices.c.reports", "i.t.gateways.g.devices.c.desired",
		"i.*.gateways.g.devices.c.reports", "i.t.gateways..devices.c.reports",
		"i.t.gateways.g.devices.+.reports", "i.t.gateways.g.devices.g.reports",
		"i.t.device-reports.c", own + ".extra",
	} {
		_, _, _, ok := ParseGatewayReportSubject("i", subject)
		require.False(t, ok, subject)
	}
}

func TestGatewayReportsQueue(t *testing.T) {
	url := evictRig(t)
	pub := evictConn(t, url)
	got := make(chan string, 4)
	for range 2 {
		require.NoError(t, SubscribeGatewayReports(evictConn(t, url), "i", "device-management",
			func(_ context.Context, subject string, _ []byte) { got <- subject }))
	}
	require.NoError(t, pub.Publish("i.t.device-reports.c", nil))
	require.NoError(t, pub.Publish("i.t.gateways.g.devices.c.desired", nil))
	for _, tenant := range []string{"t", "other"} {
		subject := GatewayReportsSubject("i", tenant, "g", "c")
		require.NoError(t, pub.Publish(subject, nil))
		require.NoError(t, pub.Flush())
		select {
		case s := <-got:
			require.Equal(t, subject, s)
		case <-time.After(time.Second):
			t.Fatal("missing child report")
		}
	}
}
