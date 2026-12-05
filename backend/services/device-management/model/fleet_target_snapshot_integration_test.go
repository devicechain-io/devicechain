// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Fleet target snapshots on the real engine: a hundred thousand members, walkers that race on one
// snapshot, a walk another replica finishes, replacement hardware, expiry, and a member limited to
// part of the tenant. The schema comes from the real migration chain, so the appended snapshot
// migration is exercised here too.
//
//	DC_IT_PGPORT=$PORT go test -tags integration -count=1 ./model/... -run FleetTargetSnapshot -v
package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// fleetSnapshotRig is a fresh tenant (a unique name per run) with a device type.
type fleetSnapshotRig struct {
	api      *Api
	tenant   string
	operator context.Context
	typeID   uint
}

func newFleetSnapshotRig(t *testing.T) fleetSnapshotRig {
	t.Helper()
	api := NewApi(newPostgresRdbManager(t))
	tenant := fmt.Sprintf("fts-%d", time.Now().UnixNano())
	r := fleetSnapshotRig{api: api, tenant: tenant,
		operator: auth.WithClaims(core.WithTenant(context.Background(), tenant),
			&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Authorities: []string{"*"}})}
	dt, err := api.CreateDeviceType(r.operator, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	r.typeID = dt.ID
	return r
}

// bulkStaticGroup creates a static device group with n member devices, written with two
// statements rather than n calls so a hundred thousand of them cost seconds. It returns the
// members' device ids in ascending order.
func (r fleetSnapshotRig) bulkStaticGroup(t *testing.T, group string, n int) []int64 {
	t.Helper()
	g, err := r.api.CreateEntityGroup(r.operator, &EntityGroupCreateRequest{Token: group, MemberType: "device"})
	require.NoError(t, err)
	member, err := r.api.EnsureMembershipType(r.operator)
	require.NoError(t, err)
	system := r.api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, system.Exec(`INSERT INTO devices (created_at, updated_at, tenant_id, token, device_type_id)
		SELECT now(), now(), ?, ? || '-' || g, ? FROM generate_series(1, ?) AS g`, r.tenant, group, r.typeID, n).Error)
	require.NoError(t, system.Exec(`INSERT INTO entity_relationships (created_at, updated_at, tenant_id, token, source_type, source_id,
			target_type, target_id, relationship_type_id, target_token)
		SELECT now(), now(), d.tenant_id, 'm-' || d.token, ?, ?, ?, d.id, ?, d.token
		FROM devices AS d WHERE d.tenant_id = ? AND d.token LIKE ? AND d.deleted_at IS NULL`,
		string(entity.TypeGroup), g.ID, string(entity.TypeDevice), member.ID, r.tenant, group+"-%").Error)
	var ids []int64
	require.NoError(t, system.Raw(`SELECT id FROM devices WHERE tenant_id = ? AND token LIKE ? ORDER BY id`, r.tenant, group+"-%").Scan(&ids).Error)
	require.Len(t, ids, n)
	return ids
}

func (r fleetSnapshotRig) rows(t *testing.T) (headers, members int64) {
	t.Helper()
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&FleetTargetSnapshot{}).Count(&headers).Error)
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&FleetTargetSnapshotMember{}).Count(&members).Error)
	return headers, members
}

// requireWholeSet pages the snapshot and requires exactly the wanted device ids, each once, in
// order, under ordinals 1..n with no gaps.
func requireWholeSet(t *testing.T, api *Api, ctx context.Context, token string, first int, want []int64) {
	t.Helper()
	members := allSnapshotMembers(t, api, ctx, token, first)
	require.Len(t, members, len(want))
	seen := make(map[int64]bool, len(members))
	for i, m := range members {
		require.Equal(t, int32(i+1), m.Ordinal)
		require.Equal(t, want[i], m.DeviceId, "ordinal %d", m.Ordinal)
		require.Equal(t, want[i], m.DeviceIncarnation, "ordinal %d", m.Ordinal)
		require.False(t, seen[m.DeviceId], "device %d is in the snapshot twice", m.DeviceId)
		seen[m.DeviceId] = true
	}
}

// TestAHundredThousandMemberFleetTargetSnapshot: the size the ceiling admits, frozen whole. Every
// member is on exactly one page, and a device that is not a member is on none.
func TestAHundredThousandMemberFleetTargetSnapshot(t *testing.T) {
	r := newFleetSnapshotRig(t)
	const n = MaxFleetTargetSnapshotMembers
	want := r.bulkStaticGroup(t, "fleet", n)
	// The negative control: devices of the tenant that are not in the group.
	r.bulkStaticGroup(t, "others", 25)

	start := time.Now()
	view, err := r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "big", GroupToken: "fleet"}, "alice")
	require.NoError(t, err)
	t.Logf("walked %d members in %s", n, time.Since(start))
	require.True(t, view.Snapshot.Complete())
	require.Equal(t, int32(n), view.DeviceCount)

	pages := 0
	after := int32(0)
	for {
		page, err := r.api.FleetTargetSnapshotMembers(r.operator, "big", after, MaxFleetTargetMemberPage)
		require.NoError(t, err)
		pages++
		if page.NextAfter == 0 {
			break
		}
		after = page.NextAfter
	}
	require.Equal(t, n/MaxFleetTargetMemberPage, pages, "the last full page ends the walk; no empty page follows it")
	requireWholeSet(t, r.api, r.operator, "big", MaxFleetTargetMemberPage, want)
	requireWholeSet(t, r.api, r.operator, "big", 777, want)

	// One device more is over the ceiling: refused, and nothing of that walk is kept.
	extra := r.bulkStaticGroup(t, "extra", 1)
	member, err := r.api.EnsureMembershipType(r.operator)
	require.NoError(t, err)
	var fleet EntityGroup
	require.NoError(t, r.api.RDB.DB(r.operator).Where("token = ?", "fleet").First(&fleet).Error)
	require.NoError(t, r.api.RDB.DB(core.WithSystemContext(context.Background())).Exec(
		`INSERT INTO entity_relationships (created_at, updated_at, tenant_id, token, source_type, source_id, target_type, target_id, relationship_type_id, target_token)
		 VALUES (now(), now(), ?, 'm-over', ?, ?, ?, ?, ?, 'extra-1')`,
		r.tenant, string(entity.TypeGroup), fleet.ID, string(entity.TypeDevice), extra[0], member.ID).Error)
	_, err = r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "over", GroupToken: "fleet"}, "alice")
	require.Equal(t, FleetCodeTargetTooLarge, fleetSnapshotCode(t, err))
	headers, members := r.rows(t)
	require.Equal(t, int64(1), headers, "only the snapshot that fitted remains")
	require.Equal(t, int64(n), members)
}

// 🔴 TestConcurrentWalkersOfOneFleetTargetSnapshot: a retry racing the call it retries. Every
// walker reads the cursor from the header it has locked, so they take turns and the set is whole:
// no device twice, none missed, no ordinal reused.
func TestConcurrentWalkersOfOneFleetTargetSnapshot(t *testing.T) {
	r := newFleetSnapshotRig(t)
	want := r.bulkStaticGroup(t, "fleet", 3000)
	r.api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 37}

	const walkers = 6
	var wg sync.WaitGroup
	errs := make(chan error, walkers)
	for i := 0; i < walkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			view, err := r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "raced", GroupToken: "fleet"}, "alice")
			if err == nil && (!view.Snapshot.Complete() || view.DeviceCount != 3000) {
				err = fmt.Errorf("a walker returned complete=%v count=%d", view.Snapshot.Complete(), view.DeviceCount)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	requireWholeSet(t, r.api, r.operator, "raced", 500, want)
	headers, members := r.rows(t)
	require.Equal(t, int64(1), headers)
	require.Equal(t, int64(3000), members)
}

// TestAnotherReplicaFinishesAFleetTargetSnapshotWalk: the replica walking a snapshot dies; the
// snapshot says it is incomplete, and the create repeated on another replica finishes it.
func TestAnotherReplicaFinishesAFleetTargetSnapshotWalk(t *testing.T) {
	r := newFleetSnapshotRig(t)
	want := r.bulkStaticGroup(t, "fleet", 2500)
	died := errors.New("the replica died")
	r.api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 400, afterChunk: func(stored int) error {
		if stored >= 1200 {
			return died
		}
		return nil
	}}
	req := &FleetTargetSnapshotRequest{Token: "resumed", GroupToken: "fleet"}
	_, err := r.api.CreateFleetTargetSnapshot(r.operator, req, "alice")
	require.ErrorIs(t, err, died)

	other := NewApi(newPostgresRdbManager(t))
	view, err := other.FleetTargetSnapshotByToken(r.operator, "resumed")
	require.NoError(t, err)
	require.False(t, view.Snapshot.Complete())
	require.Equal(t, int32(1200), view.DeviceCount)
	_, err = other.FleetTargetSnapshotMembers(r.operator, "resumed", 0, 100)
	require.Equal(t, FleetCodeSnapshotIncomplete, fleetSnapshotCode(t, err))

	view, err = other.CreateFleetTargetSnapshot(r.operator, req, "alice")
	require.NoError(t, err)
	require.True(t, view.Snapshot.Complete())
	require.Equal(t, int32(2500), view.DeviceCount)
	requireWholeSet(t, other, r.operator, "resumed", 1000, want)
}

// 🔴 TestReplacementHardwareIsNotTheSnapshottedDevice: a device is deleted and new hardware is
// registered under its token. The snapshot still names the device it walked, by id and
// incarnation, so a reader joining on that identity does not reach the replacement.
func TestReplacementHardwareIsNotTheSnapshottedDevice(t *testing.T) {
	r := newFleetSnapshotRig(t)
	_, err := r.api.CreateEntityGroup(r.operator, &EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	join := func(d *Device) {
		_, err := r.api.CreateEntityRelationships(r.operator, []*EntityRelationshipCreateRequest{{
			Token: fmt.Sprintf("e-%s-%d", d.Token, d.ID), RelationshipType: MembershipRelationshipType,
			SourceType: string(entity.TypeGroup), Source: "fleet", TargetType: entity.TypeDevice.String(), Target: d.Token}})
		require.NoError(t, err)
	}
	first, err := r.api.CreateDevice(r.operator, &DeviceCreateRequest{Token: "pump-1", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	join(first)
	request := &DeviceCreateRequest{Token: "pump-2", DeviceTypeToken: "sensor"}
	second, err := r.api.CreateDevice(r.operator, request)
	require.NoError(t, err)
	join(second)
	_, err = r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "before", GroupToken: "fleet"}, "alice")
	require.NoError(t, err)
	original := second.ID

	deleted, err := r.api.DeleteDevice(r.operator, request.Token)
	require.NoError(t, err)
	require.True(t, deleted)
	newDevice := recreateDeviceAfterTokenQuarantine(t, r.api, r.operator, request)
	join(newDevice)
	replacement := newDevice.ID
	require.NotEqual(t, original, replacement, "the replacement is a new device row")

	before := allSnapshotMembers(t, r.api, r.operator, "before", 10)
	require.Equal(t, []string{"pump-1", "pump-2"}, memberTokens(before))
	require.Equal(t, int64(original), before[1].DeviceId)
	require.Equal(t, int64(original), before[1].DeviceIncarnation, "the snapshot names the device it walked, not whoever holds its token now")

	_, err = r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "after", GroupToken: "fleet"}, "alice")
	require.NoError(t, err)
	after := allSnapshotMembers(t, r.api, r.operator, "after", 10)
	require.Equal(t, []string{"pump-1", "pump-2"}, memberTokens(after))
	require.Equal(t, int64(replacement), after[1].DeviceIncarnation)
}

// TestAnExpiredFleetTargetSnapshotIsSweptOnTheRealEngine: expiry on the database's clock, the
// chunked delete under the header's lock, and a walker that meets expiry partway.
func TestAnExpiredFleetTargetSnapshotIsSweptOnTheRealEngine(t *testing.T) {
	r := newFleetSnapshotRig(t)
	r.bulkStaticGroup(t, "fleet", 1000)
	for _, token := range []string{"old", "young"} {
		_, err := r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: token, GroupToken: "fleet"}, "alice")
		require.NoError(t, err)
	}
	long := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	expire := func(token string) {
		require.NoError(t, r.api.RDB.DB(r.operator).Model(&FleetTargetSnapshot{}).Where("token = ?", token).Update("expires_at", long).Error)
	}
	expire("old")
	view, err := r.api.FleetTargetSnapshotByToken(r.operator, "old")
	require.NoError(t, err)
	require.Nil(t, view)
	_, err = r.api.FleetTargetSnapshotMembers(r.operator, "old", 0, 10)
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))

	r.api.fleetSnapshotLimits = fleetSnapshotLimits{purge: 150}
	require.NoError(t, r.api.SweepExpiredFleetTargetSnapshots(context.Background()))
	headers, members := r.rows(t)
	require.Equal(t, int64(1), headers)
	require.Equal(t, int64(1000), members)
	require.Len(t, allSnapshotMembers(t, r.api, r.operator, "young", 1000), 1000)

	// A walker that meets expiry partway stops, and what it stored is swept with the header.
	r.api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 100, purge: 150, afterChunk: func(stored int) error {
		if stored == 300 {
			expire("late")
		}
		return nil
	}}
	_, err = r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "late", GroupToken: "fleet"}, "alice")
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))
	require.NoError(t, r.api.SweepExpiredFleetTargetSnapshots(context.Background()))
	headers, members = r.rows(t)
	require.Equal(t, int64(1), headers)
	require.Equal(t, int64(1000), members, "no member outlives its header")
}

func snapshotTokens(t *testing.T, api *Api, ctx context.Context, token string) []string {
	t.Helper()
	return memberTokens(allSnapshotMembers(t, api, ctx, token, 100))
}

// 🔴 TestAScopedMemberAndFleetTargetSnapshots: a member limited to an access-scope group reads
// the snapshots walked from that group, filtered by the devices it can see NOW; another customer's
// member, and another tenant, read nothing.
func TestAScopedMemberAndFleetTargetSnapshots(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.region(t, "acme-pump", "north")
	r.region(t, "globex-pump", "north")
	dynamic, selector := "dynamic", `attr["region"] == "north"`
	_, err := r.api.CreateEntityGroup(r.operator, &EntityGroupCreateRequest{Token: "north",
		MemberType: "device", MembershipMode: &dynamic, Selector: &selector})
	require.NoError(t, err)
	_, err = r.api.PublishEntityGroup(r.operator, "north", nil, nil, "tester")
	require.NoError(t, err)
	_, err = r.api.SetEntityGroupAccessScope(r.operator, "north", true)
	require.NoError(t, err)
	_, err = r.api.CreateEntityGroup(r.operator, &EntityGroupCreateRequest{Token: "south", MemberType: "device"})
	require.NoError(t, err)

	_, err = r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "s1", GroupToken: "north"}, "operator")
	require.NoError(t, err)
	both := []string{"acme-pump", "globex-pump"}
	require.Equal(t, both, snapshotTokens(t, r.api, r.operator, "s1"))

	north := r.member("group:north")
	view, err := r.api.FleetTargetSnapshotByToken(north, "s1")
	require.NoError(t, err)
	require.NotNil(t, view)
	require.True(t, view.Snapshot.Complete())
	require.Equal(t, int32(2), view.DeviceCount)
	require.Equal(t, both, snapshotTokens(t, r.api, north, "s1"))
	// A scoped member's pages are keyset pages too.
	page, err := r.api.FleetTargetSnapshotMembers(north, "s1", 0, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"acme-pump"}, memberTokens(page.Members))
	require.Equal(t, int32(1), page.NextAfter)

	// Members whose scope does not name the group: another customer, another group.
	for name, outsider := range map[string]context.Context{
		"customer": r.member("customer:acme"), "other group": r.member("group:south")} {
		view, err := r.api.FleetTargetSnapshotByToken(outsider, "s1")
		require.NoError(t, err, name)
		require.Nil(t, view, "%s read a snapshot of a group outside its scope", name)
		_, err = r.api.FleetTargetSnapshotMembers(outsider, "s1", 0, 10)
		require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err), name)
		_, err = r.api.CreateFleetTargetSnapshot(outsider, &FleetTargetSnapshotRequest{Token: "mine-" + name[:1], GroupToken: "north"}, "member")
		require.Equal(t, string(RejectGroupNotFound), fleetSnapshotCode(t, err), name)
	}
	// The member rows themselves are closed to every scoped caller at the store.
	var direct []FleetTargetSnapshotMember
	require.ErrorIs(t, r.api.RDB.DB(north).Find(&direct).Error, auth.ErrScopeUnsupported)

	// A member the scope names may create one: the group's whole frozen membership is stored,
	// and the member reads what it can see.
	mine, err := r.api.CreateFleetTargetSnapshot(north, &FleetTargetSnapshotRequest{Token: "s2", GroupToken: "north"}, "member")
	require.NoError(t, err)
	require.True(t, mine.Snapshot.Complete())
	require.Equal(t, int32(2), mine.DeviceCount)
	require.Equal(t, both, snapshotTokens(t, r.api, r.operator, "s2"))

	// 🔴 The CURRENT scope decides, not the one in force when the snapshot was made. globex-pump
	// leaves the group: the snapshot still holds it, the operator still reads it, the member no
	// longer does.
	r.region(t, "globex-pump", "south")
	require.Equal(t, both, snapshotTokens(t, r.api, r.operator, "s1"), "the snapshot is frozen")
	require.Equal(t, []string{"acme-pump"}, snapshotTokens(t, r.api, north, "s1"))
	view, err = r.api.FleetTargetSnapshotByToken(north, "s1")
	require.NoError(t, err)
	require.Equal(t, int32(1), view.DeviceCount, "the count is of what the member can read")
	// A member who also owns the device by its customer still reads it.
	require.Equal(t, both, snapshotTokens(t, r.api, r.member("group:north", "customer:globex"), "s1"))

	// Replacement hardware under a member's token is not the member.
	deleted, err := r.api.DeleteDevice(r.operator, "acme-pump")
	require.NoError(t, err)
	require.True(t, deleted)
	recreateDeviceAfterTokenQuarantine(t, r.api, r.operator, &DeviceCreateRequest{Token: "acme-pump", DeviceTypeToken: "pump"})
	r.region(t, "acme-pump", "north")
	require.Equal(t, []string{"acme-pump"}, r.deviceTokens(t, north), "the replacement is in the group and visible")
	require.Empty(t, snapshotTokens(t, r.api, north, "s1"), "but it is not the device the snapshot walked")
	require.Equal(t, both, snapshotTokens(t, r.api, r.operator, "s1"))

	// The group stops being an access scope: the member still reads the header, and no device.
	_, err = r.api.SetEntityGroupAccessScope(r.operator, "north", false)
	require.NoError(t, err)
	view, err = r.api.FleetTargetSnapshotByToken(north, "s2")
	require.NoError(t, err)
	require.NotNil(t, view)
	require.Zero(t, view.DeviceCount)
	require.Empty(t, snapshotTokens(t, r.api, north, "s2"))

	// Another tenant, with every authority, reads nothing and cannot name the group.
	stranger := auth.WithClaims(core.WithTenant(context.Background(), r.tenant+"-other"),
		&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: r.tenant + "-other", Authorities: []string{"*"}})
	view, err = r.api.FleetTargetSnapshotByToken(stranger, "s1")
	require.NoError(t, err)
	require.Nil(t, view)
	_, err = r.api.FleetTargetSnapshotMembers(stranger, "s1", 0, 10)
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))
	_, err = r.api.CreateFleetTargetSnapshot(stranger, &FleetTargetSnapshotRequest{GroupToken: "north"}, "stranger")
	require.Equal(t, string(RejectGroupNotFound), fleetSnapshotCode(t, err))
}

// 🔴 TestAGroupDeletedInsideAChunkDoesNotCompleteAPrefix: the group is deleted in the one window
// a chunk leaves open, after its row was read and before its members are. Committed there, the
// delete took the member edges with it, the member read came back empty, and the empty page was
// taken for the end of the group: the stored prefix was marked COMPLETE. The chunk now holds the
// group row until it commits, so the delete waits for it, and the next chunk finds the group gone.
func TestAGroupDeletedInsideAChunkDoesNotCompleteAPrefix(t *testing.T) {
	r := newFleetSnapshotRig(t)
	want := r.bulkStaticGroup(t, "fleet", 30)
	system := r.api.RDB.DB(core.WithSystemContext(context.Background()))

	type deleted struct {
		ok  bool
		err error
	}
	deleteDone := make(chan deleted, 1)
	raced := false
	r.api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 10, afterSourceRead: func(tx *gorm.DB, stored int) {
		if raced || stored != 10 {
			return
		}
		raced = true
		var walker int64
		require.NoError(t, tx.Raw("SELECT pg_backend_pid()").Scan(&walker).Error)
		go func() {
			ok, err := r.api.DeleteEntityGroup(r.operator, "fleet")
			deleteDone <- deleted{ok, err}
		}()
		// Hold the window until the delete has either committed (the race lost) or is waiting
		// on this chunk's transaction (the race closed).
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case d := <-deleteDone:
				deleteDone <- d
				return
			default:
			}
			var waiting int64
			require.NoError(t, system.Raw(`SELECT count(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))`, walker).Scan(&waiting).Error)
			if waiting > 0 {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Errorf("the group delete neither committed nor waited on the walking chunk")
	}}

	view, err := r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "raced", GroupToken: "fleet"}, "alice")
	require.True(t, raced, "the delete was never raced against a chunk")
	d := <-deleteDone
	require.NoError(t, d.err)
	require.True(t, d.ok, "the group delete went through")

	if err == nil {
		// Only the whole group may be a complete snapshot.
		require.True(t, view.Snapshot.Complete())
		require.Equal(t, int32(len(want)), view.DeviceCount, "a prefix of the deleted group was recorded as the complete set")
		requireWholeSet(t, r.api, r.operator, "raced", 100, want)
		return
	}
	require.Equal(t, FleetCodeSnapshotSourceGone, fleetSnapshotCode(t, err))
	var snap FleetTargetSnapshot
	require.NoError(t, r.api.RDB.DB(r.operator).Where("token = ?", "raced").First(&snap).Error)
	require.False(t, snap.Complete(), "a snapshot whose group vanished mid-walk was recorded as complete")
	_, err = r.api.FleetTargetSnapshotMembers(r.operator, "raced", 0, 100)
	require.Equal(t, FleetCodeSnapshotIncomplete, fleetSnapshotCode(t, err))
}

// forgetPlannerStatistics puts the tables a static group walk reads back into the state a
// bulk import leaves them in before autoanalyze reaches them: no column statistics and no
// row estimate. Autovacuum is switched off on them for the rest of the test, so it cannot
// restore the statistics halfway through and turn a test of the cold plan into a race.
func forgetPlannerStatistics(t *testing.T, db *gorm.DB) {
	t.Helper()
	tables := []string{"devices", "entity_relationships", "entity_relationship_types"}
	for _, table := range tables {
		qualified := fmt.Sprintf(`"device-management".%q`, table)
		require.NoError(t, db.Exec(`ALTER TABLE `+qualified+` SET (autovacuum_enabled = false)`).Error)
		t.Cleanup(func() {
			_ = db.Exec(`ALTER TABLE ` + qualified + ` RESET (autovacuum_enabled)`).Error
			_ = db.Exec(`ANALYZE ` + qualified).Error
		})
		require.NoError(t, db.Exec(`DELETE FROM pg_catalog.pg_statistic WHERE starelid = ?::regclass`, qualified).Error)
		require.NoError(t, db.Exec(`UPDATE pg_catalog.pg_class SET reltuples = -1, relpages = 0 WHERE oid = ?::regclass`, qualified).Error)
	}
}

// 🔴 TestAStaticGroupWalkIsLinearOnColdStatistics: a group bulk-imported and walked before
// autoanalyze has seen it. The walk's member read used to be ONE statement (the devices whose
// id is IN the group's edge targets, ordered, limited), and against tables with no statistics
// the planner estimated one row on each side and chose a nested-loop semi join that rescans
// the group's edges for every device of the tenant: a hundred thousand members became ~10^10
// row visits, a walk that never finished (it hung a CI run for half an hour). Both readers of
// a static group's members, the target snapshot walk and the fleet-operation target pages, are
// walked here on cold statistics under a deadline that a linear walk meets many times over.
func TestAStaticGroupWalkIsLinearOnColdStatistics(t *testing.T) {
	r := newFleetSnapshotRig(t)
	const n = MaxFleetTargetSnapshotMembers
	want := r.bulkStaticGroup(t, "fleet", n)
	r.bulkStaticGroup(t, "others", 25)
	forgetPlannerStatistics(t, r.api.RDB.DB(core.WithSystemContext(context.Background())))

	ctx, cancel := context.WithTimeout(r.operator, 90*time.Second)
	defer cancel()
	start := time.Now()
	view, err := r.api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "cold", GroupToken: "fleet"}, "alice")
	require.NoError(t, err, "the snapshot walk on cold statistics did not finish in %s", time.Since(start))
	t.Logf("walked %d members on cold statistics in %s", n, time.Since(start))
	require.True(t, view.Snapshot.Complete())
	require.Equal(t, int32(n), view.DeviceCount)
	requireWholeSet(t, r.api, r.operator, "cold", MaxFleetTargetMemberPage, want)

	start = time.Now()
	var targeted []string
	cursor := uint64(0)
	for {
		page, err := r.api.ResolveDeviceGroupTargets(ctx, "fleet", nil, cursor, 1000)
		require.NoError(t, err, "the target pages on cold statistics did not finish in %s", time.Since(start))
		require.False(t, page.Rejected, page.Reason)
		targeted = append(targeted, page.DeviceTokens...)
		if page.NextCursor == 0 {
			break
		}
		cursor = page.NextCursor
	}
	t.Logf("paged %d targets on cold statistics in %s", len(targeted), time.Since(start))
	require.Len(t, targeted, n)
	require.Equal(t, "fleet-1", targeted[0])
	require.Equal(t, fmt.Sprintf("fleet-%d", n), targeted[n-1])
}
