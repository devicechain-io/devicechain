// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claims_dormant

package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	updconfig "github.com/devicechain-io/dc-update-management/config"
	"github.com/devicechain-io/dc-update-management/schema"
	"github.com/stretchr/testify/require"
)

// With enforcement compiled off, this service's real startup (the migration
// chain it ships, then buildApi exactly as AfterRdb calls it) must leave the
// issuer registry empty and must never address an issuer table. A boot that
// registered itself here would fence nothing yet change what a v1.18 pod
// alongside it sees.
func TestIssuerRegistryStaysEmptyThroughStartup(t *testing.T) {
	host, port := "localhost", 5432
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		p, err := strconv.Atoi(raw)
		require.NoError(t, err)
		port = p
	}
	instance := fmt.Sprintf("issuerboot%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, "postgres", "postgres", instance, ""))

	prevMs, prevCfg, prevApi, prevRdb := Microservice, Configuration, Api, RdbManager
	t.Cleanup(func() { Microservice, Configuration, Api, RdbManager = prevMs, prevCfg, prevApi, prevRdb })
	Microservice = &core.Microservice{InstanceId: instance, FunctionalArea: "update-management", Readiness: core.NewReadinessGate()}
	Microservice.MicroserviceConfigurationRaw = []byte(`{}`)
	require.NoError(t, parseConfiguration())
	Configuration.Updates.ObjectStore = updconfig.ObjectStoreNone

	RdbManager = &rdb.RdbManager{
		Microservice: Microservice,
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type: "postgres",
			Configuration: map[string]interface{}{
				"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
			},
		},
	}
	require.NoError(t, RdbManager.ExecuteInitialize(t.Context()))
	t.Cleanup(func() {
		if sqldb, err := RdbManager.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	})
	counter := rdbtest.NewStatementCounter("control_issuer")
	RdbManager.Database.Logger = counter

	var err error
	Api, err = buildApi(context.Background())
	require.NoError(t, err)
	require.NoError(t, Api.StartControlIssuer(t.Context(), ""))
	require.NoError(t, Api.RetireControlIssuer(t.Context()))
	_, marked := counter.Counts()
	require.Zero(t, marked, "startup addressed an issuer table")

	db := RdbManager.DB(core.WithSystemContext(t.Context()))
	for _, table := range []string{"control_issuer_boots", "control_issuer_fences", "control_issuer_receipts", "control_issuer_work"} {
		var n int64
		require.NoError(t, db.Table(table).Count(&n).Error, table)
		require.Zero(t, n, "startup wrote %s", table)
	}
}
