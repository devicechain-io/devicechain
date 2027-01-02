// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-event-management/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestParquetMetricsSwitch(t *testing.T) {
	ms, cfg, old := Microservice, Configuration, ParquetMetrics
	t.Cleanup(func() { Microservice, Configuration, ParquetMetrics = ms, cfg, old })
	for _, enabled := range []bool{true, false} {
		Microservice = &core.Microservice{FunctionalArea: "event-management"}
		reg := prometheus.NewRegistry()
		Microservice.UseMetricsRegistry(reg)
		Configuration = &config.EventManagementConfiguration{ParquetExport: config.ParquetExportConfiguration{Enabled: enabled}}
		buildMetrics()
		families, err := reg.Gather()
		require.NoError(t, err)
		found := false
		for _, f := range families {
			if strings.Contains(f.GetName(), "_parquet_") {
				require.True(t, enabled, f.GetName())
				found = true
			}
		}
		require.Equal(t, enabled, found)
	}
}
