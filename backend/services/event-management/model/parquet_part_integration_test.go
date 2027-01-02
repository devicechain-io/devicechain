// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIntegrationPublishedParts(t *testing.T) {
	db := systemDB(newPostgresManager(t, freshInstance(t, "itreceipts")))
	require.NoError(t, NewParquetReceiptsSchema().Migrate(db))
	checkPublishedParts(t, db)
}
