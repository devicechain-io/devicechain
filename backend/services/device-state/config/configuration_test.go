// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/assert"
)

func TestDeviceAffinityRequiresExactSpelling(t *testing.T) {
	for _, raw := range []string{`"OFF"`, `"ON"`, `" off "`, `"on\n"`, `"   "`} {
		cfg := &DeviceStateConfiguration{}
		err := core.LoadConfiguration([]byte(`{"projection":{"deviceAffinity":`+raw+`}}`), cfg)
		assert.ErrorContains(t, err, "projection.deviceAffinity", raw)
	}
}

// Loading an empty document succeeds through the ADR-022 decision-1 defaulting
// and validation hooks (no constraints today).
func TestLoadEmptyConfiguration(t *testing.T) {
	cfg := &DeviceStateConfiguration{}
	err := core.LoadConfiguration([]byte(``), cfg)

	assert.NoError(t, err)
}

func TestNewDeviceStateConfigurationDefaultsToFourProjectionWriters(t *testing.T) {
	// GKE performance round 38 sustained 20,000 events/s with four writers,
	// while ten writers collapsed under row-lock contention.
	assert.Equal(t, 4, NewDeviceStateConfiguration().Projection.Writers)
}

// The projection writer count is part of the configuration document.
func TestProjectionWritersSettingIsAccepted(t *testing.T) {
	cfg := &DeviceStateConfiguration{}
	err := core.LoadConfiguration([]byte(`{"projection":{"writers":8}}`), cfg)
	assert.NoError(t, err)
}
