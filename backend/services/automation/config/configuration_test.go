// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config_test

import (
	"testing"

	"github.com/devicechain-io/dc-automation/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The chart renders "{}" for an area with no configuration override, which is what every install
// of this area gets. It must load.
func TestEmptyConfigurationLoads(t *testing.T) {
	cfg := &config.AutomationConfiguration{}
	require.NoError(t, core.LoadConfiguration([]byte("{}"), cfg))
}

// Typed configuration fails closed: a key this area does not define is refused at startup rather
// than silently ignored. The control is the datastore key, which the area does define.
func TestUnknownConfigurationKeyIsRefused(t *testing.T) {
	require.NoError(t, core.LoadConfiguration([]byte(`{"rdbConfiguration": {}}`), &config.AutomationConfiguration{}),
		"premise: a key the area defines loads")
	require.Error(t, core.LoadConfiguration([]byte(`{"intents": {}}`), &config.AutomationConfiguration{}))
}
