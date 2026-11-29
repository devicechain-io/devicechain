// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"math"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An absent deviceShare takes the default (so a document written for an earlier release loads
// exactly as before), and the document key is ingestRateLimit.deviceShare.
func TestDeviceShareDefaultsAndLoads(t *testing.T) {
	cfg := &EventSourcesConfiguration{}
	require.NoError(t, core.LoadConfiguration([]byte(``), cfg))
	assert.Nil(t, cfg.IngestRateLimit.DeviceShare)
	assert.Equal(t, DefaultIngestDeviceShare, cfg.IngestRateLimit.DeviceShareFraction())
	assert.NoError(t, cfg.Validate())

	set := &EventSourcesConfiguration{}
	require.NoError(t, core.LoadConfiguration([]byte(`{"ingestRateLimit":{"deviceShare":0.25}}`), set))
	assert.Equal(t, 0.25, set.IngestRateLimit.DeviceShareFraction())
	assert.NoError(t, set.Validate())
}

// The share is a fraction in (0, 1]: 1 is "a device may use the whole ceiling" and is legal;
// anything else names no share and fails the load closed rather than being clamped.
func TestDeviceShareValidation(t *testing.T) {
	for _, ok := range []float64{1, 0.5, 0.01} {
		cfg := NewEventSourcesConfiguration()
		v := ok
		cfg.IngestRateLimit.DeviceShare = &v
		assert.NoErrorf(t, cfg.Validate(), "deviceShare %v must be accepted", ok)
	}
	for _, bad := range []float64{0, -0.5, 1.01, 2, math.NaN(), math.Inf(1)} {
		cfg := NewEventSourcesConfiguration()
		v := bad
		cfg.IngestRateLimit.DeviceShare = &v
		assert.Errorf(t, cfg.Validate(), "deviceShare %v must be refused", bad)
	}
}
