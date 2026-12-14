// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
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
