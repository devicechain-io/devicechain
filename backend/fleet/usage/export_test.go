// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/usagereport"
)

func TestExportKeepsMissingDaysVisible(t *testing.T) {
	f := newFixture(t)
	export := func(daily bool) (lines []string) {
		require.NoError(t, f.Export(t.Context(), "p", "2026-12", daily, func(line []string) error {
			lines = append(lines, strings.Join(line, ","))
			return nil
		}))
		return lines
	}
	f.cluster.err = errors.New("dial timeout")
	f.collect()
	require.Equal(t, "2026-12,east,acme,,,,4,,4,,4,4,", export(false)[1], "an instance that never answered still has its missing days")
	f.cluster.err = nil
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(10)}, usagereport.Tenant{Token: "b", EventsIngested: count(0)})
	f.publish(t, "2026-12-02", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(5), RegisteredDevices: count(4)})
	f.collect()
	require.Equal(t, []string{
		"month,clusterId,instanceName,tenant,tenantEpoch,eventsIngested,eventsMissingDays,registeredDeviceDays,registeredDevicesMissingDays,commandsAccepted,commandsMissingDays,closedDays,collectedAt",
		"2026-12,east,acme,a,,15,2,4,3,,4,4,2026-12-05T06:00:00Z",
		"2026-12,east,acme,b,,0,2,,3,,3,4,2026-12-05T06:00:00Z",
	}, export(false))
	daily := export(true)
	require.Len(t, daily, 9)
	require.Equal(t, "2026-12-02,east,acme,b,,absent,,,,2026-12-05T06:00:00Z", daily[6])
	require.Equal(t, "2026-12-03,east,acme,b,,missing,,,,2026-12-05T06:00:00Z", daily[7])
	require.ErrorIs(t, f.Export(t.Context(), "p", "12", false, nil), ErrMonth)
}
