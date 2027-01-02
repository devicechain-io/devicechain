// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

func TestFindingsAliases(t *testing.T) {
	const pkg = "pkg:example/gear@1"
	pair := SBOMAdvisoryPair{AdvisoryID: "blue", Aliases: `["lake","sky"]`, PackageURL: pkg}
	other := pair
	other.PackageURL += "?arch=tiny"
	items, count := comparePackages([]string{pkg, pkg, other.PackageURL}, []SBOMAdvisoryPair{pair, other})
	require.EqualValues(t, 1, count)
	require.Len(t, items, 1)
	require.Equal(t, "blue", items[0].Advisory)
}

func TestFindingsQualifiers(t *testing.T) {
	const pkg = "pkg:example/gear@1"
	for _, urls := range [][2]string{{pkg, pkg + "?arch=tiny"}, {pkg + "?arch=tiny", pkg}, {pkg + "?arch=tiny", pkg + "?arch=other"}} {
		items, n := comparePackages([]string{urls[0]}, []SBOMAdvisoryPair{{AdvisoryID: "blue", PackageURL: urls[1]}})
		require.Zero(t, n)
		require.Len(t, items, 1)
		require.Equal(t, "POSSIBLE", items[0].Match)
		require.Equal(t, urls[0], items[0].Package)
	}
}

func TestFindingsSnapshot(t *testing.T) {
	api, ctx := partsAPI(t), partsCaller("acme")
	read := func() *Findings {
		got, err := api.ArtifactFindings(ctx, "sample", 1, "")
		require.NoError(t, err)
		return got
	}
	require.Equal(t, "MISSING_PARTS", read().Status)
	attach := func(expected string) {
		lease, err := api.BeginParts(ctx, "sample")
		require.NoError(t, err)
		_, err = lease.AttachParts(ctx, expected, []byte(`{"bomFormat":"CycloneDX","specVersion":"1.5","components":[{"name":"toy","purl":"pkg:example/toy@1"},{"name":"unknown"}]}`))
		require.NoError(t, err)
	}
	attach("")
	require.Equal(t, "MISSING_FEED", read().Status)
	publishFeed(t, api, ctx, "empty", 1, 0)
	zero := read()
	require.Equal(t, "COMPLETE", zero.Status)
	require.Empty(t, zero.Items)
	counter := rdbtest.NewStatementCounter("sbom_advisory_pairs")
	api.RDB.Database.Logger = counter
	require.Empty(t, read().Items)
	total, joins := counter.Counts()
	require.Positive(t, total)
	require.Zero(t, joins, "zero matches must survive a second read")
	publishFeed(t, api, ctx, "fresh", 2, 2)
	_, err := api.ArtifactFindings(ctx, "sample", 2, zero.Snapshot)
	requireRefusal(t, err, "SBOM_INPUT_CHANGED")
	page := read()
	require.EqualValues(t, 1, page.Exact)
	require.Len(t, page.Items, 1)
	require.NoError(t, rdb.RegisterAuditJournal(api.RDB.Database))
	require.NoError(t, api.RDB.Database.AutoMigrate(&rdb.AuditEvent{}))
	journaled := rdbtest.NewStatementCounter("audit_events")
	api.RDB.Database.Logger = journaled
	require.NoError(t, api.RDB.DB(ctx).Where("artifact_id = ?", page.ArtifactID).Delete(&SBOMFindingPage{}).Error)
	require.Equal(t, page.Items, read().Items)
	_, rebuilt := journaled.Counts()
	require.Zero(t, rebuilt, "a read that fills the cache must not appear as a change by the reader")
	api.RDB.Database.Logger = counter
	require.Equal(t, 1, page.Current.ComponentCount-page.Current.IdentifiedCount)
	counter.Reset()
	require.Equal(t, page.Items, read().Items)
	queries, joins := counter.Counts()
	require.Zero(t, joins)
	require.Equal(t, total, queries)
	api.Clock = func() time.Time { return page.FeedTime.Add(7 * 24 * time.Hour) }
	require.Equal(t, "COMPLETE", read().Status)
	api.Clock = func() time.Time { return page.FeedTime.Add(7*24*time.Hour + time.Nanosecond) }
	require.Equal(t, "STALE", read().Status)
	attach(page.Current.Revision)
	_, err = api.ArtifactFindings(ctx, "sample", 2, page.Snapshot)
	requireRefusal(t, err, "SBOM_INPUT_CHANGED")
	require.Len(t, read().History, 2)
	other, err := api.ArtifactFindings(partsCaller("globex"), "sample", 1, "")
	require.NoError(t, err)
	require.Nil(t, other)
}
