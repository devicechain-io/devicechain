// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-update-management/config"
	"github.com/stretchr/testify/require"
)

func TestFindingsScalePostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	ctx := partsCaller(e.tenant)
	api := e.bareReplica()
	api.SBOMPreview = config.SBOMPreview{Enabled: true, Tenants: map[string]bool{e.tenant: true}}

	var components []string
	for i := range 5000 {
		components = append(components, fmt.Sprintf(`{"name":"toy","purl":"pkg:example/toy@%d"}`, i))
	}
	lease, err := api.BeginParts(ctx, "fw-2")
	require.NoError(t, err)
	_, err = lease.AttachParts(ctx, "", []byte(`{"bomFormat":"CycloneDX","specVersion":"1.5","components":[`+strings.Join(components, ",")+`]}`))
	require.NoError(t, err)
	feed := sampleFeed(1, 50000)
	for i, pair := range feed.Pairs {
		a := *pair.Advisory
		a.ID = fmt.Sprintf("sample-%d", i)
		feed.Pairs[i].Advisory = &a
	}
	lease, err = api.BeginFeed(ctx, "full")
	require.NoError(t, err)
	why, err := lease.Finish(ctx, "full", "", feed)
	require.NoError(t, err)
	require.Empty(t, why)
	counter := rdbtest.NewStatementCounter("sbom_advisory_pairs")
	api.RDB.Database.Logger = counter
	first, err := api.ArtifactFindings(ctx, "fw-2", 1, "")
	require.NoError(t, err)
	require.EqualValues(t, 5000, first.Exact)
	cold, reads := counter.Counts()
	require.EqualValues(t, 1, reads)
	require.Less(t, cold, int64(30))
	var warm int64
	for _, n := range []int32{2, 50} {
		counter.Reset()
		page, err := api.ArtifactFindings(ctx, "fw-2", n, first.Snapshot)
		require.NoError(t, err)
		require.Len(t, page.Items, 100)
		queries, reads := counter.Counts()
		require.Zero(t, reads)
		if warm != 0 {
			require.Equal(t, warm, queries)
		}
		warm = queries
	}
}
