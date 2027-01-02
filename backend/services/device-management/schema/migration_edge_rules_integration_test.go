// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEdgeRulesWarmedWriterOnPostgres(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec("CREATE TABLE devices (id bigint PRIMARY KEY)").Error)
	checkOldHeartbeat(t, db)
}
