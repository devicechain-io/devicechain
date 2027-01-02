// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestParquetDefaultsOff(t *testing.T) {
	t.Setenv("DC_PARQUET_EXPORT", "false")
	require.NoError(t, os.Unsetenv("DC_PARQUET_EXPORT"))
	var cfg EventManagementConfiguration
	require.NoError(t, core.LoadConfiguration(nil, &cfg))
	require.False(t, cfg.ParquetExport.Enabled)
	require.Error(t, core.LoadConfiguration([]byte(`{"parquetExportEnabled":true}`), &cfg))
	require.Error(t, core.LoadConfiguration([]byte(`{"parquetExport":{"enabled":true}}`), &cfg))
}

func TestParquetExactHosts(t *testing.T) {
	t.Setenv("DC_PARQUET_EXPORT_HOSTS", "storage.example,storage.example:9443")
	var cfg EventManagementConfiguration
	t.Setenv("DC_PARQUET_EXPORT", "true")
	require.NoError(t, core.LoadConfiguration(nil, &cfg))
	require.True(t, cfg.ParquetExport.Enabled)
	require.Equal(t, []string{"storage.example", "storage.example:9443"}, cfg.ParquetExport.Hosts)

	t.Setenv("DC_PARQUET_EXPORT", "false")
	require.NoError(t, core.LoadConfiguration(nil, &cfg))
	require.False(t, cfg.ParquetExport.Enabled)
	require.Empty(t, cfg.ParquetExport.Hosts)
}

func TestParquetRequiresLiteralBoolean(t *testing.T) {
	t.Setenv("DC_PARQUET_EXPORT_HOSTS", "storage.example")
	for _, value := range []string{"yes", "", "1", "TRUE", " false"} {
		t.Setenv("DC_PARQUET_EXPORT", value)
		require.ErrorContains(t, core.LoadConfiguration(nil, &EventManagementConfiguration{}), "DC_PARQUET_EXPORT", value)
	}
}

func TestParquetRequiresHosts(t *testing.T) {
	t.Setenv("DC_PARQUET_EXPORT", "true")
	t.Setenv("DC_PARQUET_EXPORT_HOSTS", "")
	require.ErrorContains(t, core.LoadConfiguration(nil, &EventManagementConfiguration{}), "DC_PARQUET_EXPORT_HOSTS")
	require.NoError(t, os.Unsetenv("DC_PARQUET_EXPORT_HOSTS"))
	require.ErrorContains(t, core.LoadConfiguration(nil, &EventManagementConfiguration{}), "DC_PARQUET_EXPORT_HOSTS")
}

func TestParquetRejectsMalformedAuthority(t *testing.T) {
	t.Setenv("DC_PARQUET_EXPORT", "true")
	for _, host := range []string{"https://storage.example", "storage.example/path", "*.example", "user@storage.example",
		"storage.example?", "storage.example#frag", " storage.example", "storage..example", "storage:", "storage:0",
		"storage:65536", "storage:abc", ":443", "storage.example,", ",storage.example"} {
		t.Setenv("DC_PARQUET_EXPORT_HOSTS", host)
		require.ErrorContains(t, core.LoadConfiguration(nil, &EventManagementConfiguration{}), "DC_PARQUET_EXPORT_HOSTS", host)
	}
}

// Helm validates each item before joining on commas. Direct service starts
// must apply exactly the same authority rule to each item after splitting.
func TestParquetAuthorityMatchesChart(t *testing.T) {
	schema, err := os.ReadFile("../../../../deploy/helm/devicechain/values.schema.json")
	require.NoError(t, err)
	pattern, err := json.Marshal(parquetAuthority.String())
	require.NoError(t, err)
	require.Contains(t, string(schema), string(pattern))
}
