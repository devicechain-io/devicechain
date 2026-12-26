// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solutionwire

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const good = `{"version":1,"profile":{"token":"p","name":"P"},"deviceType":{"token":"p","name":"P"},` +
	`"metrics":[{"token":"p-t","key":"t","name":"T","dataType":"DOUBLE"}],"rules":[]}`

func TestDecodeRefusesWhatItDoesNotKnow(t *testing.T) {
	b, err := Decode(good)
	require.NoError(t, err)
	require.Equal(t, "p-t", b.Metrics[0].Token)

	metric := `{"token":"p-t","key":"t","name":"T","dataType":"DOUBLE"}`
	for name, text := range map[string]string{
		"unknown field": strings.Replace(good, `"rules":[]`, `"rules":[],"commands":[]`, 1),
		"trailing":      good + good,
		"version":       strings.Replace(good, `"version":1`, `"version":2`, 1),
		"no metrics":    strings.Replace(good, metric, "", 1),
		"many metrics":  strings.Replace(good, metric, strings.Repeat(metric+",", MaxMetrics)+metric, 1),
		"oversized":     good + strings.Repeat(" ", MaxBytes),
	} {
		_, err := Decode(text)
		require.Error(t, err, name)
	}
}
