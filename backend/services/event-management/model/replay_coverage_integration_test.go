// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/readingquota"
	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var replayCoverageTables = []string{"replay_coverage_inventories", "replay_coverage_owners",
	"replay_coverage_routes", "replay_coverage_proofs"}

// seedReplayCoverage gives the tenant live accounting, a registered source and one proven
// route, through the migrated schema.
func seedReplayCoverage(t *testing.T, api *Api, ctx context.Context, tenant string) int64 {
	t.Helper()
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		_, err := DebitLiveQuota(ctx, tx, quotaRigCeiling, 0)
		return err
	}))
	source := readingquota.Source{Tenant: tenant, Holder: "publisher", Scope: "mqtt", Incarnation: tenant}
	require.NoError(t, api.RegisterReplayQuotaSource(ctx, source))
	route := rc.Route{Owner: rc.OwnerEventSources, Key: "mqtt", Class: rc.ClassDeviceMQTT}
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, []rc.Route{route})
	require.NoError(t, err)
	// A second census of the same route exercises every ON CONFLICT target against the
	// migration's own keys, which the SQLite tests (live structs) cannot.
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, []rc.Route{route})
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, api.AttestReplayCoverage(ctx, ReplayCoverageAttestation{Owner: rc.OwnerEventSources,
			RouteKey: "mqtt", Revision: revision, Stream: "inbound-events", StreamGeneration: 1,
			AccountingGeneration: 1, SourceHolder: source.ReservationHolder(), FirstSequence: 1}))
	}
	verdict, err := api.ReplayCoverage(ctx, []rc.Owner{rc.OwnerEventSources})
	require.NoError(t, err)
	require.True(t, verdict.Current, "%+v", verdict)
	return revision
}

// A verdict reads under the inventory row's share lock, so no invalidation commits between
// its reads: the verdict is about one inventory revision, never a mix of two.
func TestIntegrationReplayCoverageVerdictExcludesInvalidation(t *testing.T) {
	const instance = "itcoverageverdict"
	reader, owner := NewApi(newPostgresManager(t, instance)), NewApi(newPostgresManager(t, instance))
	tenant := fmt.Sprintf("coverage-verdict-%d", time.Now().UnixNano())
	deadline, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ctx := core.WithTenant(deadline, tenant)
	revision := seedReplayCoverage(t, reader, ctx, tenant)

	reading := make(chan struct{})
	release := make(chan struct{})
	var once, resume sync.Once
	defer resume.Do(func() { close(release) })
	require.NoError(t, reader.RDB.Database.Callback().Query().Before("gorm:query").
		Register("test:pause-verdict", func(tx *gorm.DB) {
			if tx.Statement.Schema != nil && tx.Statement.Schema.ModelType == reflect.TypeFor[ReplayCoverageRoute]() {
				once.Do(func() { close(reading) })
				select {
				case <-release:
				case <-deadline.Done():
				}
			}
		}))
	verdicts := make(chan ReplayCoverage, 1)
	go func() {
		v, err := reader.ReplayCoverage(ctx, []rc.Owner{rc.OwnerEventSources})
		if err != nil {
			v.Blockers = append(v.Blockers, ReplayCoverageBlocker{Reason: err.Error()})
		}
		verdicts <- v
	}()
	select {
	case <-reading:
	case <-deadline.Done():
		t.Fatal(deadline.Err())
	}
	probe, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	_, err := owner.InvalidateReplayCoverageRoute(probe, rc.Route{Owner: rc.OwnerEventSources, Key: "mqtt", Class: rc.ClassDeviceMQTT})
	stop()
	require.Error(t, err, "an invalidation must not commit while a verdict is reading the inventory")
	resume.Do(func() { close(release) })
	verdict := <-verdicts
	require.True(t, verdict.Current, "%+v", verdict)
	require.Equal(t, revision, verdict.Revision)

	next, err := owner.InvalidateReplayCoverageRoute(ctx, rc.Route{Owner: rc.OwnerEventSources, Key: "mqtt", Class: rc.ClassDeviceMQTT})
	require.NoError(t, err)
	require.Equal(t, revision+1, next)
	verdict, err = owner.ReplayCoverage(ctx, []rc.Owner{rc.OwnerEventSources})
	require.NoError(t, err)
	require.False(t, verdict.Current)
}

// A coverage change takes the tenant's quota account before its inventory, as replay and the
// tenant purge do, and the purge erases every coverage table.
func TestIntegrationReplayCoverageAndPurgeUseSameLockOrder(t *testing.T) {
	const instance = "itcoveragepurge"
	owner, purger := NewApi(newPostgresManager(t, instance)), NewApi(newPostgresManager(t, instance))
	tenant := fmt.Sprintf("coverage-purge-%d", time.Now().UnixNano())
	deadline, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ctx := core.WithTenant(deadline, tenant)
	sys := core.WithSystemContext(deadline)
	seedReplayCoverage(t, owner, ctx, tenant)

	plan, err := tenantpurge.Classify(sys, purger.RDB.Database)
	require.NoError(t, err)
	for _, table := range replayCoverageTables {
		var entry *tenantpurge.Entry
		for _, e := range plan.Actionable() {
			if e.Table == (tenantpurge.Table{Schema: "event-management", Name: table}) {
				entry = &e
			}
		}
		require.NotNil(t, entry, "the purge must sweep %s", table)
		require.Equal(t, tenantpurge.ClassDirect, entry.Class, table)
	}

	atAccount := make(chan struct{})
	accountDeleted := make(chan struct{})
	require.NoError(t, purger.RDB.Database.Callback().Raw().Before("gorm:raw").Register("test:purge-at-account", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), `DELETE FROM "event-management"."replay_quota_accounts"`) {
			close(atAccount)
		}
	}))
	require.NoError(t, purger.RDB.Database.Callback().Raw().After("gorm:raw").Register("test:purge-past-account", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), `DELETE FROM "event-management"."replay_quota_accounts"`) {
			close(accountDeleted)
		}
	}))
	holding := make(chan struct{})
	release := make(chan struct{})
	var resume sync.Once
	defer resume.Do(func() { close(release) })
	require.NoError(t, owner.RDB.Database.Callback().Create().Before("gorm:create").
		Register("test:pause-invalidation", func(tx *gorm.DB) {
			if tx.Statement.Schema != nil && tx.Statement.Schema.ModelType == reflect.TypeFor[ReplayCoverageRoute]() {
				close(holding)
				select {
				case <-release:
				case <-deadline.Done():
				}
			}
		}))
	invalidated := make(chan error, 1)
	go func() {
		_, err := owner.InvalidateReplayCoverageRoute(ctx, rc.Route{Owner: rc.OwnerEventSources, Key: "http", Class: rc.ClassBoundHTTP})
		invalidated <- err
	}()
	select {
	case <-holding:
	case err := <-invalidated:
		t.Fatalf("invalidation finished before it was paused: %v", err)
	case <-deadline.Done():
		t.Fatal(deadline.Err())
	}
	swept := make(chan error, 1)
	go func() {
		_, err := tenantpurge.Sweep(sys, purger.RDB.Database, plan, tenant, time.Now().UTC(), nil)
		swept <- err
	}()
	select {
	case <-atAccount:
	case err := <-swept:
		t.Fatalf("purge finished while the invalidation held the tenant: %v", err)
	case <-deadline.Done():
		t.Fatal(deadline.Err())
	}
	select {
	case <-accountDeleted:
		t.Fatal("the purge deleted the quota account while a coverage change held it")
	case <-time.After(300 * time.Millisecond):
	}
	resume.Do(func() { close(release) })
	require.NoError(t, <-invalidated)
	select {
	case err := <-swept:
		require.NoError(t, err)
	case <-deadline.Done():
		t.Fatal(deadline.Err())
	}
	for _, table := range append([]string{"replay_quota_accounts"}, replayCoverageTables...) {
		var left int64
		require.NoError(t, purger.RDB.Database.WithContext(sys).
			Raw(`SELECT count(*) FROM "event-management".`+table+` WHERE tenant_id = ?`, tenant).Scan(&left).Error)
		require.Zero(t, left, "%s keeps rows of the purged tenant", table)
	}
}
