// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/usagefeed"
)

func TestRefreshReportsAPeerThatDidNotAnswer(t *testing.T) {
	day := usageDayStart(time.Now()).AddDate(0, 0, -2)
	answers := func(_ context.Context, tenant string, _, _ time.Time) (usagefeed.Report, error) {
		return usagefeed.Report{Tenant: tenant, Epoch: new(time.Time)}, nil
	}
	fails := func(context.Context, string, time.Time, time.Time) (usagefeed.Report, error) {
		return usagefeed.Report{}, errors.New("timeout")
	}
	api := &Api{UsageInventory: answers, UsageCommands: fails}
	require.False(t, api.RefreshUsageDimensions(t.Context(), "acme", day, day, true, true))
	require.True(t, api.RefreshUsageDimensions(t.Context(), "acme", day, day, true, false))
	api.UsageCommands = answers
	require.True(t, api.RefreshUsageDimensions(t.Context(), "acme", day, day, true, true))
}
