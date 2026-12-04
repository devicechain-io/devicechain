// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFailedEventReplaySwitchRunsOnlyWhereDocumentAndChartAgree(t *testing.T) {
	for _, tc := range []struct {
		stated   string
		set      bool
		document bool
		on       bool
		mismatch bool
	}{
		{set: false, document: true, on: true},
		{set: false, document: false, on: false},
		{set: true, stated: "true", document: true, on: true},
		{set: true, stated: "false", document: false, on: false},
		{set: true, stated: "false", document: true, on: false, mismatch: true},
		{set: true, stated: "true", document: false, on: false, mismatch: true},
		{set: true, stated: "yes", document: true, on: false, mismatch: true},
	} {
		if tc.set {
			t.Setenv(EnvFailedEventReplay, tc.stated)
		}
		on, err := FailedEventReplaySwitch(tc.document)
		require.Equal(t, tc.on, on, "%+v", tc)
		require.Equal(t, tc.mismatch, err != nil, "%+v", tc)
	}
}
