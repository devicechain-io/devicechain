// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func TestIntegrationDestinationPurge(t *testing.T) {
	db := systemDB(newPostgresManager(t, freshInstance(t, "itdestpurge")))
	plan, err := tenantpurge.Classify(db.Statement.Context, db)
	require.NoError(t, err)
	for _, name := range []string{"parquet_destinations", "secrets"} {
		require.Contains(t, plan.OfClass(tenantpurge.ClassDirect), tenantpurge.Entry{
			Table: tenantpurge.Table{Schema: "event-management", Name: name}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
		})
	}
	checkDestinationPurge(t, db, plan)
}
