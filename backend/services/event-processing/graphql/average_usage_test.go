// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestLiveAverageUsageReadsStoredPartitions(t *testing.T) {
	_, _, _, db := healthStores(t)
	require.NoError(t, model.NewAverageUsage().Migrate(db))
	manager := &rdb.RdbManager{Database: db}
	ctx := previewCtx(auth.DeviceRead)
	const query = "{ liveAverageUsage { readings readingsAllowed windows windowsAllowed late tooOld overLimit noRoom sampledAt } }"
	r := &SchemaResolver{}
	s := gql.MustParseSchema(SchemaContent, r)
	off := s.Exec(ctx, query, "", nil)
	require.Empty(t, off.Errors)
	require.JSONEq(t, `{"liveAverageUsage":null}`, string(off.Data))
	r.AverageUsage = manager
	_, err := r.LiveAverageUsage(previewCtx())
	require.Error(t, err)
	for i, part := range []string{"p1", "p2"} {
		w := model.AverageWriter{DB: manager, Partition: part}
		require.NoError(t, w.Refresh(context.Background(), time.Unix(int64(i+1), 0), []averages.TenantUsage{
			{Tenant: "acme", Usage: averages.Usage{Readings: i + 2, Windows: 1, Counts: averages.Counts{Late: 1, TooOld: 2, OverLimit: 3, NoRoom: 4}}},
			{Tenant: "other", Usage: averages.Usage{Readings: 55, Windows: 5}},
		}))
	}
	// No live processor exists on this replica. Even a system marker must not widen a user query.
	resp := s.Exec(core.WithSystemContext(ctx), query, "", nil)
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"liveAverageUsage":{"readings":5,"readingsAllowed":262144,"windows":2,"windowsAllowed":32768,
		"late":2,"tooOld":4,"overLimit":6,"noRoom":8,"sampledAt":"1970-01-01T00:00:02Z"}}`, string(resp.Data))
}
