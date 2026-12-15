// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func configurationCountStorage(t *testing.T) storage {
	t.Helper()
	st := sqliteStorage(t)
	db := st.api(nil).RDB.Database
	require.NoError(t, schema.NewConfigurationCountsSchema().Migrate(db))
	require.NoError(t, schema.NewConfigurationCountsSchema().Migrate(db))
	return st
}

type countObserverFunc func(context.Context, string, int32, int) (*ConfigurationCountObservation, error)

func (f countObserverFunc) ConfigurationCounts(ctx context.Context, spec string, version int32, bound int) (*ConfigurationCountObservation, error) {
	return f(ctx, spec, version, bound)
}

func TestConfigurationCountDemandCadenceAndLastGood(t *testing.T) {
	st := configurationCountStorage(t)
	api := st.api(newStoreSeam())
	other := st.api(newStoreSeam())
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	api.Now = func() time.Time { return now }
	other.Now = api.Now
	ctx := tenantCtx(tenantA)
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "counts", spec{}))
	mustPublish(t, api, tenantB, create(t, api, tenantB, in.Token, spec{}))
	active := func(context.Context, string) bool { return true }
	calls := 0
	observe := countObserverFunc(func(ctx context.Context, doc string, version int32, bound int) (*ConfigurationCountObservation, error) {
		calls++
		tenant, _ := core.TenantFromContext(ctx)
		require.Equal(t, tenantA, tenant)
		require.EqualValues(t, 1, version)
		require.Equal(t, 10_000, bound)
		require.NotEmpty(t, doc)
		if calls > 1 {
			return nil, ErrSeamUnserved
		}
		return &ConfigurationCountObservation{
			ObservedAt: now,
			Group: ConfigurationCohort{MemberCount: 2, DesiredRecord: DesiredConfigurationCounts{InSync: 2},
				Reported: ReportedConfigurationCounts{Confirmed: 1, NeverReported: 1}, Quiet: 1},
			Profiles: map[string]ConfigurationCohort{
				"active": {MemberCount: 1, DesiredRecord: DesiredConfigurationCounts{InSync: 1},
					Reported: ReportedConfigurationCounts{Confirmed: 1}},
			},
		}, nil
	})
	require.NoError(t, api.RefreshConfigurationCounts(t.Context(), observe, active))
	require.Zero(t, calls, "ordinary publication must not create demand")
	got, err := api.ReadConfigurationCounts(ctx, in.Token, nil)
	require.NoError(t, err)
	require.Equal(t, "UNKNOWN", got.Availability)
	require.Nil(t, got.Snapshot)
	require.NoError(t, api.RefreshConfigurationCounts(t.Context(), observe, active))
	require.NoError(t, other.RefreshConfigurationCounts(t.Context(), observe, active))
	require.Equal(t, 1, calls)
	got, err = other.ReadConfigurationCounts(ctx, in.Token, nil)
	require.NoError(t, err)
	require.Equal(t, "AVAILABLE", got.Availability)
	require.EqualValues(t, 2, got.Snapshot.MemberCount)
	filtered, err := api.ReadConfigurationCounts(ctx, in.Token, ptr("active"))
	require.NoError(t, err)
	require.Equal(t, "AVAILABLE", filtered.Availability)
	require.EqualValues(t, 1, filtered.Snapshot.MemberCount)
	empty, err := api.ReadConfigurationCounts(ctx, in.Token, ptr("other"))
	require.NoError(t, err)
	require.Equal(t, "AVAILABLE", empty.Availability)
	require.Zero(t, empty.Snapshot.MemberCount)
	foreign, err := api.ReadConfigurationCounts(tenantCtx(tenantB), in.Token, nil)
	require.NoError(t, err)
	require.Equal(t, "UNKNOWN", foreign.Availability)
	require.Nil(t, foreign.Snapshot)

	now = now.Add(5 * time.Minute)
	require.NoError(t, api.RefreshConfigurationCounts(t.Context(), observe, func(_ context.Context, tenant string) bool { return tenant == tenantA }))
	require.Equal(t, 2, calls)
	got, err = api.ReadConfigurationCounts(ctx, in.Token, nil)
	require.NoError(t, err)
	require.Equal(t, "UNKNOWN", got.Availability)
	require.Equal(t, "FEATURE_UNAVAILABLE", got.Reason)
	require.Nil(t, got.Snapshot)
	require.EqualValues(t, 2, got.LastGoodSnapshot.MemberCount)
	now = now.Add(5 * time.Minute)
	require.NoError(t, st.raw("UPDATE intent_configuration_counts SET reason = '' WHERE tenant_id = ?", tenantA))
	got, err = api.ReadConfigurationCounts(ctx, in.Token, nil)
	require.NoError(t, err)
	require.Equal(t, "UNKNOWN", got.Availability)
	require.Equal(t, "EXPIRED", got.Reason)
	require.Nil(t, got.Snapshot)
	require.EqualValues(t, 2, got.LastGoodSnapshot.MemberCount)
}

func TestConfigurationCountRefreshMakesProgressPastBlockedTenants(t *testing.T) {
	for _, tc := range []struct {
		name      string
		blocked   int
		malformed bool
	}{
		{"inactive tenant fills discovery window", countCandidateLimit, false},
		{"unreadable published spec", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := configurationCountStorage(t)
			api := st.api(newStoreSeam())
			now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
			api.Now = func() time.Time { return now }
			demand := func(tenant, token string) ConfigurationCounts {
				t.Helper()
				got, err := api.ReadConfigurationCounts(tenantCtx(tenant), token, nil)
				require.NoError(t, err)
				return got
			}
			for i := range tc.blocked {
				token := fmt.Sprintf("blocked-%d", i)
				mustPublish(t, api, tenantA, create(t, api, tenantA, token, spec{key: token, maxDevices: 10}))
				demand(tenantA, token)
			}
			if tc.malformed {
				require.NoError(t, st.raw("UPDATE intent_versions SET spec = '{}' WHERE tenant_id = ?", tenantA))
			}
			now = now.Add(time.Second)
			mustPublish(t, api, tenantB, create(t, api, tenantB, "healthy", spec{}))
			demand(tenantB, "healthy")

			active := func(_ context.Context, tenant string) bool { return tc.malformed || tenant == tenantB }
			var observed []string
			observe := countObserverFunc(func(ctx context.Context, _ string, _ int32, _ int) (*ConfigurationCountObservation, error) {
				tenant, _ := core.TenantFromContext(ctx)
				observed = append(observed, tenant)
				return &ConfigurationCountObservation{ObservedAt: now, Profiles: map[string]ConfigurationCohort{}}, nil
			})
			var sawFailure bool
			for range 2 {
				if err := api.RefreshConfigurationCounts(t.Context(), observe, active); err != nil {
					require.True(t, tc.malformed, "%v", err)
					require.ErrorContains(t, err, "configuration counts cannot read intent")
					sawFailure = true
				}
				now = now.Add(5 * time.Second)
			}
			require.Equal(t, tc.malformed, sawFailure)
			require.Equal(t, []string{tenantB}, observed)
			require.Equal(t, "AVAILABLE", demand(tenantB, "healthy").Availability)
			blocked := demand(tenantA, "blocked-0")
			require.Equal(t, "UNKNOWN", blocked.Availability)
			require.Nil(t, blocked.Snapshot)

			// A successful pass must leave earlier rows reachable again.
			err := api.RefreshConfigurationCounts(t.Context(), observe, func(context.Context, string) bool { return true })
			if tc.malformed {
				require.ErrorContains(t, err, "configuration counts cannot read intent")
				require.Equal(t, []string{tenantB}, observed)
			} else {
				require.NoError(t, err)
				require.Equal(t, []string{tenantB, tenantA}, observed)
			}
		})
	}
}

func TestConfigurationCountCompletionChecksExpiryAtWrite(t *testing.T) {
	st := configurationCountStorage(t)
	api := st.api(newStoreSeam())
	now := time.Now().UTC()
	api.Now = func() time.Time { return now }
	ctx := tenantCtx(tenantA)
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "counts", spec{}))
	_, err := api.ReadConfigurationCounts(ctx, in.Token, nil)
	require.NoError(t, err)
	key := configurationCountRow{TenantId: tenantA, IntentId: int64(in.ID)}
	lease, err := api.claimConfigurationCounts(ctx, key)
	require.NoError(t, err)
	require.NotNil(t, lease)
	observation := &ConfigurationCountObservation{ObservedAt: now, Profiles: map[string]ConfigurationCohort{}}
	// Reach the exact expiry boundary after the transaction's initial clock read.
	err = api.completeConfigurationCounts(ctx, lease, observation, nil, func(context.Context, string) bool {
		now = now.Add(countLeaseDuration)
		return true
	})
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Take(&key).Error)
	require.False(t, key.Snapshot.Valid, "expired worker published a snapshot")
	require.True(t, key.LeaseUntil.Valid, "expired worker consumed the lease")
}

func TestConfigurationCountCompletionFencesLifecycleLeaseAndPurge(t *testing.T) {
	for _, change := range []string{"lease", "version", "generation", "suspend", "tenant lifecycle", "purge"} {
		t.Run(change, func(t *testing.T) {
			st := configurationCountStorage(t)
			api := st.api(newStoreSeam())
			ctx := tenantCtx(tenantA)
			in := mustPublish(t, api, tenantA, create(t, api, tenantA, "counts", spec{}))
			_, err := api.ReadConfigurationCounts(ctx, in.Token, nil)
			require.NoError(t, err)
			active := true
			calls := 0
			observe := countObserverFunc(func(context.Context, string, int32, int) (*ConfigurationCountObservation, error) {
				calls++
				switch change {
				case "lease":
					require.NoError(t, st.raw("UPDATE intent_configuration_counts SET lease_generation = lease_generation + 1"))
				case "version":
					require.NoError(t, st.raw("UPDATE intents SET published_version = 2 WHERE id = ?", in.ID))
				case "generation":
					require.NoError(t, st.raw("UPDATE intents SET epoch = epoch + 1 WHERE id = ?", in.ID))
				case "suspend":
					require.NoError(t, st.raw("UPDATE intents SET lifecycle = 'SUSPENDED' WHERE id = ?", in.ID))
				case "tenant lifecycle":
					active = false
				case "purge":
					require.NoError(t, st.raw("INSERT INTO purged_tenants (token, epoch, planted_at) VALUES (?, ?, ?)", tenantA, time.Now(), time.Now()))
					// The write callback also enforces the fence. Completion must stop
					// before its locking read, so it cannot contend with the erasure.
					require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:counts-purge-lock-order", func(tx *gorm.DB) {
						if tx.Statement.Table == "intents" {
							t.Error("completion reached the intent lock after the erasure fence was planted")
						}
					}))
				}
				return &ConfigurationCountObservation{ObservedAt: time.Now().UTC(), Profiles: map[string]ConfigurationCohort{}}, nil
			})
			err = api.RefreshConfigurationCounts(t.Context(), observe, func(context.Context, string) bool { return active })
			require.True(t, err == nil || errors.Is(err, rdb.ErrTenantPurged), "%v", err)
			require.Equal(t, 1, calls)
			var stored int64
			require.NoError(t, api.RDB.Database.Raw("SELECT count(*) FROM intent_configuration_counts WHERE snapshot IS NOT NULL").Scan(&stored).Error)
			require.Zero(t, stored, "a stale worker published its snapshot")
		})
	}
}

func TestConfigurationCountCompletionChecksTenantAfterCountLock(t *testing.T) {
	st := configurationCountStorage(t)
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "counts", spec{}))
	_, err := api.ReadConfigurationCounts(ctx, in.Token, nil)
	require.NoError(t, err)
	key := configurationCountRow{TenantId: tenantA, IntentId: int64(in.ID)}
	lease, err := api.claimConfigurationCounts(ctx, key)
	require.NoError(t, err)
	require.NotNil(t, lease)
	read := func() configurationCountRow {
		t.Helper()
		row := key
		require.NoError(t, api.RDB.DB(ctx).Take(&row).Error)
		return row
	}
	before := read()
	// SQLite has no row locks. Flip activity as the locking query returns.
	active := true
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:deactivate-after-count-lock", func(tx *gorm.DB) {
		if _, locking := tx.Statement.Clauses["FOR"]; locking && tx.Statement.Table == key.TableName() {
			active = false
		}
	}))
	observation := &ConfigurationCountObservation{ObservedAt: time.Now().UTC(), Profiles: map[string]ConfigurationCohort{}}
	err = api.completeConfigurationCounts(ctx, lease, observation, nil, func(context.Context, string) bool { return active })
	require.NoError(t, err)
	require.False(t, active)
	require.Equal(t, before, read())
	require.NoError(t, api.completeConfigurationCounts(ctx, lease, observation, nil, func(context.Context, string) bool { return true }))
	require.True(t, read().Snapshot.Valid)
}

func TestConfigurationCountQueriesRejectForeignRowsWithMatchingIntentID(t *testing.T) {
	st := configurationCountStorage(t)
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "counts", spec{}))
	_, err := api.ReadConfigurationCounts(ctx, in.Token, nil)
	require.NoError(t, err)
	row := configurationCountRow{TenantId: tenantA, IntentId: int64(in.ID)}
	require.NoError(t, api.RDB.DB(ctx).Take(&row).Error)
	foreign := row
	foreign.TenantId = tenantB
	require.NoError(t, api.RDB.DB(tenantCtx(tenantB)).Create(&foreign).Error)
	candidates, err := api.configurationCountCandidates(t.Context())
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, tenantA, candidates[0].TenantId)
	require.Equal(t, row.IntentId, candidates[0].IntentId)

	require.NoError(t, st.raw("UPDATE intent_versions SET tenant_id = ? WHERE tenant_id = ? AND intent_id = ?", tenantB, tenantA, in.ID))
	// Isolate the helper's explicit tenant predicate from the tenant callback.
	system := api.RDB.DB(core.WithSystemContext(t.Context()))
	_, err = configurationCountVersion(system, tenantA, row.IntentId, row.Version)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.ReadConfigurationCounts(ctx, in.Token, nil)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	observe := countObserverFunc(func(context.Context, string, int32, int) (*ConfigurationCountObservation, error) {
		t.Fatal("foreign specification reached the observer")
		return nil, nil
	})
	err = api.RefreshConfigurationCounts(t.Context(), observe, func(context.Context, string) bool { return true })
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	for _, want := range []configurationCountRow{row, foreign} {
		got := configurationCountRow{TenantId: want.TenantId, IntentId: want.IntentId}
		require.NoError(t, api.RDB.DB(tenantCtx(want.TenantId)).Take(&got).Error)
		require.Equal(t, want, got)
	}
}

func TestConfigurationCountObservationRejectsImpossibleProfileTotals(t *testing.T) {
	one := ConfigurationCohort{
		MemberCount:   1,
		DesiredRecord: DesiredConfigurationCounts{InSync: 1},
		Reported:      ReportedConfigurationCounts{Confirmed: 1},
		Quiet:         1,
	}
	observation := &ConfigurationCountObservation{
		ObservedAt: time.Now().UTC(),
		Group: ConfigurationCohort{
			MemberCount:   2,
			DesiredRecord: DesiredConfigurationCounts{InSync: 1, Drifted: 1},
			Reported:      ReportedConfigurationCounts{Confirmed: 1, NeverReported: 1},
			Quiet:         1,
		},
		Profiles: map[string]ConfigurationCohort{"first": one},
	}
	require.True(t, observation.Valid(2), "a profile may cover only part of the group")
	other := ConfigurationCohort{
		MemberCount:   1,
		DesiredRecord: DesiredConfigurationCounts{Drifted: 1},
		Reported:      ReportedConfigurationCounts{NeverReported: 1},
	}
	observation.Profiles["second"] = other
	require.True(t, observation.Valid(2))

	// Each profile fits separately. Only their sum contradicts the group.
	for _, field := range []string{"reported", "desired", "quiet", "non-quiet"} {
		t.Run(field, func(t *testing.T) {
			first, second := one, other
			switch field {
			case "reported":
				second.Reported = first.Reported
			case "desired":
				second.DesiredRecord = first.DesiredRecord
			case "quiet":
				second.Quiet = 1
			case "non-quiet":
				first.Quiet = 0
			}
			observation.Profiles["first"], observation.Profiles["second"] = first, second
			require.False(t, observation.Valid(2))
			require.Equal(t, "MALFORMED_SNAPSHOT", configurationCountFailure(observation, nil, 2))
		})
	}
}

func TestConfigurationCountRefreshResumesAcrossEqualDueKeys(t *testing.T) {
	st := configurationCountStorage(t)
	api := st.api(newStoreSeam())
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	api.Now = func() time.Time { return now }
	seed := func(tenant, token string) configurationCountRow {
		t.Helper()
		in := mustPublish(t, api, tenant, create(t, api, tenant, token, spec{key: token, maxDevices: 10}))
		ctx := tenantCtx(tenant)
		_, err := api.ReadConfigurationCounts(ctx, token, nil)
		require.NoError(t, err)
		row := configurationCountRow{TenantId: tenant, IntentId: int64(in.ID)}
		require.NoError(t, api.RDB.DB(ctx).Take(&row).Error)
		return row
	}
	// B sorts last by tenant but first by ID. Every due timestamp is identical.
	seed(tenantB, "healthy")
	var page []configurationCountRow
	for i := range countCandidateLimit {
		page = append(page, seed(tenantA, fmt.Sprintf("blocked-%d", i)))
	}
	broken := seed(tenantA, "broken")
	require.NoError(t, st.raw("UPDATE intent_versions SET spec = '{}' WHERE tenant_id = ? AND intent_id = ?", tenantA, broken.IntentId))

	var observed []string
	observe := countObserverFunc(func(ctx context.Context, _ string, _ int32, _ int) (*ConfigurationCountObservation, error) {
		tenant, _ := core.TenantFromContext(ctx)
		observed = append(observed, tenant)
		return &ConfigurationCountObservation{ObservedAt: now, Profiles: map[string]ConfigurationCohort{}}, nil
	})
	active := func(context.Context, string) bool { return true }
	require.NoError(t, api.RefreshConfigurationCounts(t.Context(), observe, func(_ context.Context, tenant string) bool {
		return tenant == tenantB
	}))
	require.Empty(t, observed)
	// Even after A becomes active, resume strictly after the last key in the page.
	require.ErrorContains(t, api.RefreshConfigurationCounts(t.Context(), observe, active), "configuration counts cannot read intent")
	require.NoError(t, api.RefreshConfigurationCounts(t.Context(), observe, active))
	require.Equal(t, []string{tenantB}, observed)
	for _, want := range append(page, broken) {
		got := configurationCountRow{TenantId: tenantA, IntentId: want.IntentId}
		require.NoError(t, api.RDB.DB(tenantCtx(tenantA)).Take(&got).Error)
		require.Equal(t, want, got)
	}

	// Success resets discovery to the oldest key. Drain the original page in order.
	for _, row := range page {
		require.NoError(t, api.RefreshConfigurationCounts(t.Context(), observe, active))
		got := configurationCountRow{TenantId: tenantA, IntentId: row.IntentId}
		require.NoError(t, api.RDB.DB(tenantCtx(tenantA)).Take(&got).Error)
		require.True(t, got.Snapshot.Valid)
	}
	require.Len(t, observed, 1+countCandidateLimit)
}

func TestConfigurationCountRefreshLeavesShadowEvaluationAlone(t *testing.T) {
	st := configurationCountStorage(t)
	fleet := mixedFleet()
	const token = "counts-shadow"
	rig := newRig(t, st, fleet, token, spec{})
	require.Equal(t, intent.OutcomeRecorded, rig.run().Outcome)
	plans, journal := rig.plans(), rig.journal()
	runtime := rig.runtime()
	previewCalls := fleet.count(opPreview)

	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	_, err := api.ReadConfigurationCounts(ctx, token, nil)
	require.NoError(t, err)
	confirmed := int32(0)
	observe := countObserverFunc(func(context.Context, string, int32, int) (*ConfigurationCountObservation, error) {
		return &ConfigurationCountObservation{ObservedAt: time.Now().UTC(), Profiles: map[string]ConfigurationCohort{},
			Group: ConfigurationCohort{MemberCount: 5, DesiredRecord: DesiredConfigurationCounts{InSync: 3, Drifted: 2},
				Reported: ReportedConfigurationCounts{Confirmed: confirmed, NeverReported: 5 - confirmed}}}, nil
	})
	active := func(context.Context, string) bool { return true }
	require.NoError(t, api.RefreshConfigurationCounts(t.Context(), observe, active))

	// A report arrived without a change to declarations, desired values or membership.
	confirmed = 3
	require.NoError(t, st.raw("UPDATE intent_configuration_counts SET next_eligible_at = ?", time.Now().Add(-time.Minute)))
	require.NoError(t, api.RefreshConfigurationCounts(t.Context(), observe, active))
	answer, err := api.ReadConfigurationCounts(ctx, token, nil)
	require.NoError(t, err)
	require.Equal(t, "AVAILABLE", answer.Availability)
	require.EqualValues(t, 3, answer.Snapshot.Reported.Confirmed)
	require.Equal(t, runtime, rig.runtime())
	require.Equal(t, plans, rig.plans())
	require.Equal(t, journal, rig.journal())

	require.Equal(t, intent.OutcomeUnchanged, rig.run().Outcome)
	require.Equal(t, runtime.LastInputsDigest, rig.runtime().LastInputsDigest)
	require.Equal(t, plans, rig.plans())
	require.Equal(t, journal, rig.journal())
	require.Equal(t, previewCalls, fleet.count(opPreview))
}
