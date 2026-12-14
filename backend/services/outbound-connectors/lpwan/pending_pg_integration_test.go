// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package lpwan

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"

	"github.com/devicechain-io/dc-outbound-connectors/schema"
)

// The claim that records a device acknowledgement is a conditional UPDATE with a COALESCE and a
// RETURNING clause, over a column an appended migration adds: the kind of statement that renders
// differently on PostgreSQL than on SQLite, so it is asked of a real server, on the migrated schema.
func TestClaimRecordsTheFirstAcknowledgementOnPostgres(t *testing.T) {
	host, port := "localhost", 5432
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		p, err := strconv.Atoi(raw)
		require.NoError(t, err, "DC_IT_PGPORT must be a port number")
		port = p
	}
	ctx := context.Background()
	const instance = "oclpwanack"
	require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, "postgres", "postgres", instance, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "outbound-connectors"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type: "postgres",
			Configuration: map[string]interface{}{
				"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
			},
		},
	}
	require.NoError(t, mgr.ExecuteInitialize(ctx))
	t.Cleanup(func() {
		if sqldb, err := mgr.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	})
	s := NewDBPending(mgr)
	tenant := "ack" + strconv.FormatInt(time.Now().UnixNano(), 36)
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, s.Add(ctx, Pending{Tenant: tenant, Integration: "cs1", DeviceToken: "dev-1", DevEUI: "0102030405060708",
		CommandToken: "cmd-1", DispatchNonce: "n-1", QueueItemID: itemID, DeadlineAt: now.Add(10 * time.Second)}))
	p, err := s.Lookup(ctx, tenant, itemID)
	require.NoError(t, err)
	require.Nil(t, p.AckFrameCounter)

	_, won, err := s.Claim(ctx, &Pending{Tenant: "other" + tenant, ID: p.ID}, now, time.Minute, ptr64(1))
	require.NoError(t, err)
	require.False(t, won, "another tenant cannot claim, or record an acknowledgement on, the row")

	first := int64(0) // zero is a valid frame counter
	_, won, err = s.Claim(ctx, p, now, time.Minute, &first)
	require.NoError(t, err)
	require.True(t, won)
	require.NotNil(t, p.AckFrameCounter)
	require.EqualValues(t, 0, *p.AckFrameCounter)
	held, err := s.Lookup(ctx, tenant, itemID)
	require.NoError(t, err)
	require.True(t, held.DeadlineAt.After(now.Add(24*time.Hour)), "an acknowledged row is off a previous release's deadline list")

	due, err := s.Expired(ctx, now.Add(30*time.Second), 10)
	require.NoError(t, err)
	require.Empty(t, due, "a held row is not offered to the sweep")
	later := now.Add(2 * time.Minute)
	due, err = s.Expired(ctx, later, 10)
	require.NoError(t, err)
	require.Len(t, due, 1, "an acknowledgement still to publish is offered once its lease runs out")
	require.NotNil(t, due[0].AckFrameCounter)

	// A later settler, with or without its own acknowledgement, reads back the first one.
	again := &Pending{Tenant: tenant, ID: p.ID}
	_, won, err = s.Claim(ctx, again, later, time.Minute, ptr64(9))
	require.NoError(t, err)
	require.True(t, won)
	require.NotNil(t, again.AckFrameCounter)
	require.EqualValues(t, 0, *again.AckFrameCounter, "the first recorded acknowledgement is kept")

	swept := &Pending{Tenant: tenant, ID: p.ID}
	token, won, err := s.Claim(ctx, swept, later.Add(time.Minute), time.Minute, nil)
	require.NoError(t, err)
	require.True(t, won)
	require.Equal(t, &first, swept.AckFrameCounter, "a sweep without its own counter reads the stored acknowledgement")
	require.NoError(t, s.Delete(ctx, tenant, p.ID, token))
}

func ptr64(v int64) *int64 { return &v }
