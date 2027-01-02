// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSMSPreviewSetting(t *testing.T) {
	for _, empty := range []string{"", "{}"} {
		policy, err := smsPolicy(empty)
		require.NoError(t, err)
		require.Nil(t, policy)
	}
	const good = `{"acme":{"origin":"https://sms.example.com","dailyLimit":4}}`
	policy, err := smsPolicy(good)
	require.NoError(t, err)
	require.EqualValues(t, 4, policy.Tenants["acme"].DailyLimit)
	for _, bad := range []string{
		strings.Replace(good, "https:", "http:", 1),
		strings.Replace(good, "acme", "bad token", 1),
		strings.Replace(good, "4", "0", 1),
		strings.Replace(good, "4", `4,"extra":true`, 1),
		good + "{}",
	} {
		_, err := smsPolicy(bad)
		require.Error(t, err)
	}
}
