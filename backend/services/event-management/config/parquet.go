// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

type ParquetExportConfiguration struct {
	Enabled bool
	Hosts   []string // Exact authorities for ParquetDestinations.Hosts, including any explicit port.
}

// Match values.schema.json. Keep the original spelling for exact HTTPS origin comparisons.
const parquetLabel = `[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?`
const parquetPort = `([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])`

var parquetAuthority = regexp.MustCompile(`^(` + parquetLabel + `\.)*` + parquetLabel + `(:` + parquetPort + `)?$`)

func parquetExportFromEnv() (ParquetExportConfiguration, error) {
	var off ParquetExportConfiguration
	value, present := os.LookupEnv("DC_PARQUET_EXPORT")
	if !present || value == "false" {
		return off, nil
	}
	if value != "true" {
		return off, fmt.Errorf("DC_PARQUET_EXPORT must be true or false")
	}
	raw := os.Getenv("DC_PARQUET_EXPORT_HOSTS")
	if raw == "" {
		return off, fmt.Errorf("DC_PARQUET_EXPORT_HOSTS is required when DC_PARQUET_EXPORT is true")
	}
	hosts := strings.Split(raw, ",")
	for i, host := range hosts {
		if !parquetAuthority.MatchString(host) {
			return off, fmt.Errorf("DC_PARQUET_EXPORT_HOSTS entry %d must be an exact host or host:port", i+1)
		}
	}
	return ParquetExportConfiguration{Enabled: true, Hosts: hosts}, nil
}
