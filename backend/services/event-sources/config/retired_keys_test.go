// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestRemovedIngestKeysNameTheRemedy(t *testing.T) {
	for _, tc := range []struct{ key, value, remedy string }{
		{"inboundEventBatching", `{"maxBatchSize":100}`, "no replacement setting"},
		{"InboundEventBatching", "null", "no replacement setting"},
		{"maxReadingsPerMessage", "5000", "256 readings per event"},
		{"MaxReadingsPerMessage", "null", "256 readings per event"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			err := core.LoadConfiguration([]byte(`{"`+tc.key+`":`+tc.value+`}`), &EventSourcesConfiguration{})
			require.ErrorContains(t, err, tc.key)
			require.ErrorContains(t, err, "v2.0")
			require.ErrorContains(t, err, tc.remedy)
		})
	}
}

func TestAnUnknownKeyIsStillRefused(t *testing.T) {
	err := core.LoadConfiguration([]byte(`{"inboundEventBatchng":{}}`), &EventSourcesConfiguration{})
	require.ErrorContains(t, err, "unknown field")
}
