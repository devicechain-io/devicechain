// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	dccore "github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// failNthCreate fails the n-th insert of one projection's row type, once.
func failNthCreate[T any](t *testing.T, db *gorm.DB, n int) *int {
	t.Helper()
	creates := 0
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:fail_nth_create", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*T); ok {
			creates++
			if creates == n {
				_ = tx.AddError(errors.New("projection write unavailable"))
			}
		}
	}))
	return &creates
}

// A roster repair that committed one device and then failed on the next must still arm the first:
// the next sweep finds its row current and never signals it again.
func TestPartialRosterRepairStillArmsTheCommittedDevice(t *testing.T) {
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"dead": deadRule})
	dm.deviceType("sensor", "p")
	dm.publish("p")
	d1 := dm.device("d1", "sensor") // both roster facts are lost
	d2 := dm.device("d2", "sensor")
	rig := newReconcileRig(t, dm)
	rig.deliverRules(0)

	creates := failNthCreate[model.DeviceRoster](t, rig.db, 2)
	rig.sweep()
	require.Equal(t, 2, *creates)
	require.Equal(t, 1.0, rig.failures(projectionRoster))
	rig.sweep()

	id := runtime.PublishedRuleID("acme", "p@1", "dead")
	since := d2.CreatedAt
	if d1.CreatedAt.After(since) {
		since = d1.CreatedAt
	}
	if a := dm.activeSince("p"); a.After(since) {
		since = a
	}
	rig.rp.engine.Advance(since.Add(11 * time.Second))
	fired := map[string]bool{}
	for _, d := range rig.rp.engine.Drain() {
		if d.RuleID == id {
			fired[d.Series] = true
		}
	}
	for _, token := range []string{"d1", "d2"} {
		_, live, err := rig.rp.RosterStore.Load(context.Background(), "acme", token)
		require.NoError(t, err)
		require.True(t, live, token)
		assert.True(t, fired[token], "%s was rostered but its dead-man was never armed", token)
	}
}

// The same for threshold attributes: a value committed before a later write failed must reach the
// live view.
func TestPartialAttributeRepairStillUpdatesTheCommittedDevice(t *testing.T) {
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"hot": dynamicRule})
	dm.deviceType("sensor", "p")
	dm.device("d1", "sensor")
	dm.device("d2", "sensor")
	dm.publish("p")
	dm.setAttr("d1", "SHARED", "tempLimit", "80") // both attribute facts are lost
	dm.setAttr("d2", "SHARED", "tempLimit", "80")
	rig := newReconcileRig(t, dm)
	rig.deliverRules(0)
	rig.deliverRoster(0, 1)

	creates := failNthCreate[model.DeviceAttribute](t, rig.db, 2)
	rig.sweep()
	require.Equal(t, 2, *creates)
	require.Equal(t, 1.0, rig.failures(projectionAttributes))
	rig.sweep()

	for _, d := range []string{"d1", "d2"} {
		assert.Equal(t, 80.0, rig.rp.attrView.For("acme", d)["tempLimit"], d)
		assert.Zero(t, rig.measure(d, "p@1", "60"), "%s: 60 against a limit of 80", d)
		assert.Equal(t, 1, rig.measure(d, "p@1", "90"), "%s: 90 against a limit of 80", d)
	}
}

// A deletion the sweep confirms must forget the device's keyed detection state, as a delivered
// deletion does: a device re-created under the same token must not inherit the raised latch.
func TestSweptDeviceDeletionClearsTheLatchBeforeTokenReuse(t *testing.T) {
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"hot": hotRule})
	dm.deviceType("sensor", "p")
	dm.device("d1", "sensor")
	dm.device("d2", "sensor")
	dm.publish("p")
	rig := newReconcileRig(t, dm)
	rig.deliverRules(0)
	rig.deliverRoster(0, 1)
	require.Equal(t, 1, rig.measure("d1", "p@1", "90"), "raises d1's latch")
	require.Equal(t, 1, rig.measure("d2", "p@1", "90"), "raises d2's latch")
	require.Zero(t, rig.measure("d1", "p@1", "90"), "control: the latch holds")

	dm.deleteDevice("d1") // its entity-deleted fact never arrives
	rig.sweep()
	rig.sweep()
	_, live, err := rig.rp.RosterStore.Load(context.Background(), "acme", "d1")
	require.NoError(t, err)
	require.False(t, live, "two sweeps tombstone the device")

	dm.device("d1", "sensor")
	rig.deliverRoster(len(dm.roster.payloads) - 1)
	assert.Equal(t, 1, rig.measure("d1", "p@1", "90"), "the re-created device's first reading raises")
	assert.Zero(t, rig.measure("d2", "p@1", "90"), "an unrelated device's latch survives")
}

// The sweep visits a map. Use the stored tombstones to identify which device
// committed before the failure, then check the live state before any retry.
func TestPartialTombstoneReachesLoop(t *testing.T) {
	for _, projection := range []reconcileProjection{projectionRoster, projectionAttributes} {
		t.Run(string(projection), func(t *testing.T) {
			dm := newDmWorld(t)
			dm.profile("p", map[string]string{"dead": deadRule})
			dm.publish("p")
			rig := newReconcileRig(t, dm)
			rig.deliverRules(0)
			ctx := context.Background()
			for _, device := range []string{"d1", "d2"} {
				if projection == projectionRoster {
					require.NoError(t, rig.rp.RosterStore.Upsert(ctx, &model.DeviceRoster{
						Tenant: "acme", DeviceToken: device, ProfileToken: "p", ExpectedSince: time.Now().UTC()}))
					require.True(t, rig.rp.signalArmRecheck("acme", device))
				} else {
					require.NoError(t, rig.rp.AttributeStore.Upsert(ctx, &model.DeviceAttribute{
						Tenant: "acme", DeviceToken: device, Scope: "SHARED", AttrKey: "tempLimit", Value: 80, LastEventAt: time.Now().UTC()}))
					require.True(t, rig.rp.signalAttrRecheck("acme", device))
				}
			}
			rig.pump()
			check := func(wantDeleted int) {
				t.Helper()
				dump := rig.dump()
				deleted := 0
				if projection == projectionRoster {
					require.Len(t, dump.Roster, 2)
					for _, row := range dump.Roster {
						if row.Deleted {
							deleted++
						}
						key := detectcore.SeriesKey{Rule: "acme/p@1/dead", Series: row.DeviceToken}
						assert.Equal(t, !row.Deleted, rig.rp.armer.AbsenceLive(key), "dead-man for %s", row.DeviceToken)
					}
				} else {
					require.Len(t, dump.Attributes, 2)
					for _, row := range dump.Attributes {
						if row.Deleted {
							deleted++
						}
						_, live := rig.rp.attrView.For("acme", row.DeviceToken)["tempLimit"]
						assert.Equal(t, !row.Deleted, live, "threshold for %s", row.DeviceToken)
					}
				}
				require.Equal(t, wantDeleted, deleted)
				assert.Equal(t, float64(wantDeleted), rig.repairs(projection))
			}
			rig.sweep() // first sighting of both omissions
			check(0)
			updates := 0
			require.NoError(t, rig.db.Callback().Update().Before("gorm:update").Register("test:fail_second_tombstone", func(tx *gorm.DB) {
				if changes, ok := tx.Statement.Dest.(map[string]any); ok && changes["deleted"] == true {
					updates++
					if updates == 2 {
						tx.AddError(errors.New("second tombstone unavailable"))
					}
				}
			}))
			rig.sweep()
			require.Equal(t, 2, updates)
			require.Equal(t, 1.0, rig.failures(projection))
			check(1)
			rig.sweep()
			check(2)
			require.True(t, rig.rp.reconcileFacts(ctx))
			assert.Equal(t, 3, updates)
			assert.Empty(t, rig.rp.armUpdates)
			assert.Empty(t, rig.rp.seriesDrops)
			assert.Empty(t, rig.rp.attrUpdates)
		})
	}
}

func TestReconcileDoesNotCacheAConcurrentlyPurgedAttribute(t *testing.T) {
	for _, zone := range []*time.Location{
		time.FixedZone("UTC-5", -5*60*60),
		time.FixedZone("UTC+9", 9*60*60),
	} {
		t.Run(zone.String(), func(t *testing.T) {
			checkConcurrentAttributePurge(t, zone)
		})
	}
}

func checkConcurrentAttributePurge(t *testing.T, zone *time.Location) {
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"hot": dynamicRule})
	dm.deviceType("sensor", "p")
	dm.device("d1", "sensor")
	dm.setAttr("d1", "SHARED", "tempLimit", "80")
	rig := newReconcileRig(t, dm)
	rig.clock.Set(rig.clock.Now().In(zone))
	ctx := context.Background()
	purged := false
	require.NoError(t, rig.db.Callback().Query().After("gorm:query").Register("test:purge_after_read", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.DeviceAttributeDeletion); ok && !purged {
			purged = true
			// SQLite compares timestamp text. Match the reconciled attribute's UTC last_event_at.
			require.NoError(t, rig.rp.AttributeStore.PurgeDevice(ctx, "acme", "d1", rig.clock.Now().UTC()))
		}
	}))
	require.True(t, rig.rp.reconcileFacts(ctx))
	require.True(t, purged)
	rig.pump()
	assert.Empty(t, rig.dump().Attributes)
	assert.NotContains(t, rig.rp.attrView.For("acme", "d1"), "tempLimit")
	assert.Zero(t, rig.repairs(projectionAttributes))
}

// Override only the two projection pages. The normal schema fixture cannot
// produce malformed entries that a broken upstream might send.
type mixedFactPages struct {
	DeviceManagementFacts
	at time.Time
}

func (p mixedFactPages) Roster(context.Context, string) ([]dmcontract.DeviceRosterEntry, error) {
	return []dmcontract.DeviceRosterEntry{
		{ProfileToken: "p", ExpectedSince: p.at},
		{DeviceToken: "zero", ProfileToken: "p"},
		{DeviceToken: "valid", ProfileToken: "p", ExpectedSince: p.at},
	}, nil
}

func (p mixedFactPages) ThresholdAttributes(context.Context, string) ([]dmcontract.DeviceThresholdAttribute, error) {
	return []dmcontract.DeviceThresholdAttribute{
		{Scope: "SHARED", AttrKey: "tempLimit", Value: 1, UpdatedAt: p.at},
		{DeviceToken: "zero", Scope: "SHARED", AttrKey: "tempLimit", Value: 2},
		{DeviceToken: "valid", Scope: "SERVER", AttrKey: strings.Repeat("x", dccore.MaxTokenLen+1), Value: 3, UpdatedAt: p.at},
		{DeviceToken: "valid", Scope: "CLIENT", AttrKey: "tempLimit", Value: 4, UpdatedAt: p.at},
		{DeviceToken: "valid", Scope: "SHARED", AttrKey: "tempLimit", Value: 80, UpdatedAt: p.at},
	}, nil
}

func TestReconcileSkipsMalformedFacts(t *testing.T) {
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"dead": deadRule, "hot": dynamicRule})
	dm.publish("p")
	rig := newReconcileRig(t, dm)
	rig.deliverRules(0)
	rig.rp.DeviceManagement = mixedFactPages{rig.src.client, time.Now().UTC()}
	writes := rig.writes.Load()
	rig.sweep()
	assert.EqualValues(t, 2, rig.writes.Load()-writes)
	dump := rig.dump()
	require.Len(t, dump.Roster, 1)
	assert.Equal(t, "valid", dump.Roster[0].DeviceToken)
	require.Len(t, dump.Attributes, 1)
	assert.Equal(t, "SHARED", dump.Attributes[0].Scope)
	assert.Equal(t, 1.0, rig.repairs(projectionRoster))
	assert.Equal(t, 1.0, rig.repairs(projectionAttributes))
	for _, device := range []string{"", "zero", "valid"} {
		key := detectcore.SeriesKey{Rule: "acme/p@1/dead", Series: device}
		assert.Equal(t, device == "valid", rig.rp.armer.AbsenceLive(key))
		if device != "valid" {
			assert.Empty(t, rig.rp.attrView.For("acme", device))
		}
	}
	assert.Equal(t, 80.0, rig.rp.attrView.For("acme", "valid")["tempLimit"])
	assert.Zero(t, rig.measure("valid", "p@1", "60"))
	assert.Equal(t, 1, rig.measure("valid", "p@1", "90"))
}
