// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestParquetDefaultsOff(t *testing.T) {
	var cfg EventManagementConfiguration
	require.NoError(t, core.LoadConfiguration(nil, &cfg))
	require.False(t, cfg.ParquetExportEnabled)
	require.NoError(t, core.LoadConfiguration([]byte(`{"parquetExportEnabled":true,"lifecycle":{"retentionDays":30}}`), &cfg))
	require.True(t, cfg.ParquetExportEnabled)
	require.Equal(t, 30, cfg.Lifecycle.RetentionDays)
}
