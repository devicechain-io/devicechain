// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import "testing"

func TestIntegrationParquetRootRotation(t *testing.T) {
	checkRootRotation(t, systemDB(newPostgresManager(t, freshInstance(t, "itrootrotate"))))
}

func TestIntegrationParquetRootReplay(t *testing.T) {
	checkRootReplay(t, systemDB(newPostgresManager(t, freshInstance(t, "itroot"))))
}

func TestIntegrationParquetRootPages(t *testing.T) {
	checkRootPages(t, systemDB(newPostgresManager(t, freshInstance(t, "itrootpages"))))
}
