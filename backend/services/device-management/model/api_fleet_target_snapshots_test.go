// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

var fleetSnapshotModels = []any{&FleetTargetSnapshot{}, &FleetTargetSnapshotMember{}}

// newFleetSnapshotTestApi is the group fixture with the snapshot tables, in tenant acme.
func newFleetSnapshotTestApi(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api, ctx := newGroupMemberTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(fleetSnapshotModels...))
	return api, ctx
}

// seedAridGroup seeds n devices d001..dNNN in the "arid" climate and a published dynamic group
// "arid" selecting them, and returns the device ids by token.
func seedAridGroup(t *testing.T, api *Api, ctx context.Context, n int) map[string]uint {
	t.Helper()
	ids := map[string]uint{}
	for i := 1; i <= n; i++ {
		token := fmt.Sprintf("d%03d", i)
		ids[token] = seedDeviceWithClimate(t, api, ctx, token, "arid")
	}
	seedPublishedDeviceGroup(t, api, ctx, "arid", `attr["climate"] == "arid"`)
	return ids
}

func fleetSnapshotCode(t *testing.T, err error) string {
	t.Helper()
	require.Error(t, err)
	var fe *FleetOperationError
	require.True(t, errors.As(err, &fe), "want a coded refusal, got %v", err)
	return fe.Code
}

// allSnapshotMembers pages the whole snapshot through the served read and returns every member.
func allSnapshotMembers(t *testing.T, api *Api, ctx context.Context, token string, first int) []FleetTargetSnapshotMember {
	t.Helper()
	var out []FleetTargetSnapshotMember
	after := int32(0)
	for i := 0; i < 1000; i++ { // a loop bound, so a cursor bug fails instead of hanging
		page, err := api.FleetTargetSnapshotMembers(ctx, token, after, first)
		require.NoError(t, err)
		out = append(out, page.Members...)
		if page.NextAfter == 0 {
			return out
		}
		require.Greater(t, page.NextAfter, after, "the cursor must move forward")
		after = page.NextAfter
	}
	t.Fatal("the member walk did not terminate")
	return nil
}

func memberTokens(members []FleetTargetSnapshotMember) []string {
	out := make([]string, 0, len(members))
	for _, m := range members {
		out = append(out, m.DeviceToken)
	}
	return out
}

func storedSnapshotRows(t *testing.T, api *Api) (headers, members int64) {
	t.Helper()
	system := core.WithSystemContext(context.Background())
	require.NoError(t, api.RDB.DB(system).Model(&FleetTargetSnapshot{}).Count(&headers).Error)
	require.NoError(t, api.RDB.DB(system).Model(&FleetTargetSnapshotMember{}).Count(&members).Error)
	return headers, members
}

func TestFleetTargetSnapshotModelsMatchTheMigration(t *testing.T) {
	migrated := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, schema.NewFleetTargetSnapshotsSchema().Migrate(migrated))
	live := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, live.AutoMigrate(fleetSnapshotModels...))
	for _, table := range []string{"fleet_target_snapshots", "fleet_target_snapshot_members"} {
		want := tableShape(t, migrated, table)
		require.NotEmpty(t, want, table)
		require.Equal(t, want, tableShape(t, live, table), table)
		require.NotEmpty(t, indexNames(t, migrated, table), table)
		require.Equal(t, indexNames(t, migrated, table), indexNames(t, live, table), table)
	}
}

// A dynamic group is frozen at its published version, every member with the identity its device
// row has, under ordinals from 1 with no gaps. The negative control: a device that is not a member
// never appears.
func TestAFleetTargetSnapshotFreezesAGroupWithEachDevicesIdentity(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	ids := seedAridGroup(t, api, ctx, 5)
	seedDeviceWithClimate(t, api, ctx, "humid-1", "humid")
	seedDeviceWithClimate(t, api, ctx, "bare-1", "")

	view, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "alice")
	require.NoError(t, err)
	require.True(t, view.Snapshot.Complete())
	require.Equal(t, int32(5), view.DeviceCount)
	require.Equal(t, "arid", view.Snapshot.GroupToken)
	require.True(t, view.Snapshot.GroupVersion.Valid)
	require.Equal(t, int32(1), view.Snapshot.GroupVersion.Int32)
	require.Equal(t, "alice", view.Snapshot.CreatedBy)
	require.Equal(t, FleetTargetSnapshotTTL, view.Snapshot.ExpiresAt.Sub(view.Snapshot.CreatedAt).Round(time.Minute))

	members := allSnapshotMembers(t, api, ctx, "snap", 2)
	require.Len(t, members, 5)
	for i, m := range members {
		require.Equal(t, int32(i+1), m.Ordinal)
		id, known := ids[m.DeviceToken]
		require.True(t, known, "%s is not a member of the group", m.DeviceToken)
		require.Equal(t, int64(id), m.DeviceId, m.DeviceToken)
		require.Equal(t, int64(id), m.DeviceIncarnation, m.DeviceToken)
		require.NotZero(t, m.DeviceIncarnation)
	}
	require.Equal(t, []string{"d001", "d002", "d003", "d004", "d005"}, memberTokens(members))

	read, err := api.FleetTargetSnapshotByToken(ctx, "snap")
	require.NoError(t, err)
	require.Equal(t, view.Snapshot.ID, read.Snapshot.ID)
	missing, err := api.FleetTargetSnapshotByToken(ctx, "no-such")
	require.NoError(t, err)
	require.Nil(t, missing)
}

// The walk stores chunk by chunk, and completes only on the chunk that comes back short: also
// when the group's size is an exact multiple of the chunk, where the last full chunk is not the
// end and one more (empty) chunk is.
func TestAFleetTargetSnapshotWalksInChunks(t *testing.T) {
	for _, n := range []int{0, 1, 3, 4, 5} {
		t.Run(fmt.Sprintf("%d members", n), func(t *testing.T) {
			api, ctx := newFleetSnapshotTestApi(t)
			seedAridGroup(t, api, ctx, n)
			chunks := 0
			api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2, afterChunk: func(stored int) error {
				chunks++
				// Between chunks the snapshot is never complete.
				row, err := api.fleetSnapshotRow(ctx, "snap")
				require.NoError(t, err)
				require.False(t, row.Complete(), "complete after %d of %d", stored, n)
				require.Equal(t, int32(stored), row.DeviceCount)
				return nil
			}}
			view, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "alice")
			require.NoError(t, err)
			require.True(t, view.Snapshot.Complete())
			require.Equal(t, int32(n), view.DeviceCount)
			require.Equal(t, n/2, chunks, "full chunks before the short one")
			members := allSnapshotMembers(t, api, ctx, "snap", 3)
			require.Len(t, members, n)
			for i, m := range members {
				require.Equal(t, int32(i+1), m.Ordinal)
			}
		})
	}
}

// 🔴 A walk that dies partway leaves an INCOMPLETE snapshot: it says so, its members are refused,
// and creating again with the same token finishes the same walk with every member exactly once.
func TestACrashMidWalkLeavesAnIncompleteSnapshotThatAReplayFinishes(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 7)
	died := errors.New("the walker died")
	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2, afterChunk: func(stored int) error {
		if stored == 4 {
			return died
		}
		return nil
	}}
	req := &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}
	_, err := api.CreateFleetTargetSnapshot(ctx, req, "alice")
	require.ErrorIs(t, err, died)

	view, err := api.FleetTargetSnapshotByToken(ctx, "snap")
	require.NoError(t, err)
	require.NotNil(t, view)
	require.False(t, view.Snapshot.Complete(), "a walk that stored 4 of 7 devices is not a complete snapshot")
	require.Equal(t, int32(4), view.DeviceCount)
	_, err = api.FleetTargetSnapshotMembers(ctx, "snap", 0, 10)
	require.Equal(t, FleetCodeSnapshotIncomplete, fleetSnapshotCode(t, err))

	// The replay continues from the stored cursor; it does not start again.
	var resumedFrom []int
	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2, afterChunk: func(stored int) error {
		resumedFrom = append(resumedFrom, stored)
		return nil
	}}
	view, err = api.CreateFleetTargetSnapshot(ctx, req, "alice")
	require.NoError(t, err)
	require.True(t, view.Snapshot.Complete())
	require.Equal(t, int32(7), view.DeviceCount)
	require.Equal(t, []int{6}, resumedFrom)
	require.Equal(t, []string{"d001", "d002", "d003", "d004", "d005", "d006", "d007"},
		memberTokens(allSnapshotMembers(t, api, ctx, "snap", 100)))
}

// A complete snapshot is frozen: creating again with its token returns it and stores nothing,
// whatever the group has become since. Another source under the token is a CONFLICT.
func TestCreatingAFleetTargetSnapshotAgainReturnsTheSameOne(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 3)
	req := &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}
	first, err := api.CreateFleetTargetSnapshot(ctx, req, "alice")
	require.NoError(t, err)

	seedDeviceWithClimate(t, api, ctx, "d004", "arid")
	leaveTheSelector(t, api, ctx, "d001")
	again, err := api.CreateFleetTargetSnapshot(ctx, req, "bob")
	require.NoError(t, err)
	require.Equal(t, first.Snapshot.ID, again.Snapshot.ID)
	require.Equal(t, int32(3), again.DeviceCount)
	require.Equal(t, []string{"d001", "d002", "d003"}, memberTokens(allSnapshotMembers(t, api, ctx, "snap", 100)))

	pinned := int32(1)
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid", GroupVersion: &pinned}, "alice")
	require.Equal(t, FleetCodeConflict, fleetSnapshotCode(t, err), "a pinned version is a different request from the published one")
	require.NoError(t, func() error {
		_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "other", MemberType: "device"})
		return err
	}())
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "other"}, "alice")
	require.Equal(t, FleetCodeConflict, fleetSnapshotCode(t, err))

	// No token: the server mints one, and each call is a new snapshot.
	minted, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{GroupToken: "arid"}, "alice")
	require.NoError(t, err)
	require.NotEmpty(t, minted.Snapshot.Token)
	require.NotEqual(t, "snap", minted.Snapshot.Token)
	require.Equal(t, int32(3), minted.DeviceCount, "d004 joined and d001 left since the first snapshot")
}

// The fleet keeps living while a group is walked. A device that is a member throughout is stored
// exactly once; one that leaves ahead of the walk is not stored; one already stored stays, because
// the snapshot is the membership as walked.
func TestAFleetTargetSnapshotUnderConcurrentMembershipChanges(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 8)
	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 3, afterChunk: func(stored int) error {
		if stored != 3 {
			return nil
		}
		leaveTheSelector(t, api, ctx, "d002")              // already stored: stays
		leaveTheSelector(t, api, ctx, "d005")              // ahead of the walk: never stored
		seedDeviceWithClimate(t, api, ctx, "d009", "arid") // joins ahead of the walk: stored
		return nil
	}}
	view, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "alice")
	require.NoError(t, err)
	require.True(t, view.Snapshot.Complete())
	members := allSnapshotMembers(t, api, ctx, "snap", 4)
	require.Equal(t, []string{"d001", "d002", "d003", "d004", "d006", "d007", "d008", "d009"}, memberTokens(members))
	require.Equal(t, int32(len(members)), view.DeviceCount)
	for i, m := range members {
		require.Equal(t, int32(i+1), m.Ordinal, "ordinals have no gap where d005 left")
	}
}

// 🔴 Over the ceiling is REFUSED, never truncated, and nothing of the walk is kept. Exactly at the
// ceiling is a snapshot.
func TestAFleetTargetSnapshotOverTheCeilingIsRefusedNotTruncated(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 5)
	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2, ceiling: 4}
	_, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "big", GroupToken: "arid"}, "alice")
	require.Equal(t, FleetCodeTargetTooLarge, fleetSnapshotCode(t, err))
	view, err := api.FleetTargetSnapshotByToken(ctx, "big")
	require.NoError(t, err)
	require.Nil(t, view, "a refused snapshot must not be readable as a smaller one")
	_, err = api.FleetTargetSnapshotMembers(ctx, "big", 0, 10)
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))
	headers, members := storedSnapshotRows(t, api)
	require.Zero(t, headers)
	require.Zero(t, members)

	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2, ceiling: 5}
	view, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "big", GroupToken: "arid"}, "alice")
	require.NoError(t, err)
	require.True(t, view.Snapshot.Complete())
	require.Equal(t, int32(5), view.DeviceCount)
}

// A static group is its member edges; the identity still comes from the device row, and an edge
// family that is not the group's is not a member.
func TestAFleetTargetSnapshotOfAStaticGroup(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	ids := map[string]uint{}
	for i := 1; i <= 5; i++ {
		token := fmt.Sprintf("d%d", i)
		ids[token] = seedDeviceWithClimate(t, api, ctx, token, "")
	}
	_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	edges := []*EntityRelationshipCreateRequest{}
	for _, d := range []string{"d1", "d2", "d4", "d5"} {
		edges = append(edges, &EntityRelationshipCreateRequest{Token: "e-" + d, RelationshipType: MembershipRelationshipType,
			SourceType: string(entity.TypeGroup), Source: "fleet", TargetType: entity.TypeDevice.String(), Target: d})
	}
	_, err = api.CreateEntityRelationships(ctx, edges)
	require.NoError(t, err)

	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2}
	view, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "fleet"}, "alice")
	require.NoError(t, err)
	require.True(t, view.Snapshot.Complete())
	require.False(t, view.Snapshot.GroupVersion.Valid, "a static group has no version")
	members := allSnapshotMembers(t, api, ctx, "snap", 3)
	require.Equal(t, []string{"d1", "d2", "d4", "d5"}, memberTokens(members))
	for _, m := range members {
		require.Equal(t, int64(ids[m.DeviceToken]), m.DeviceId)
		require.Equal(t, int64(ids[m.DeviceToken]), m.DeviceIncarnation)
	}

	version := int32(1)
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{GroupToken: "fleet", GroupVersion: &version}, "alice")
	require.Equal(t, string(RejectGroupNotVersioned), fleetSnapshotCode(t, err))
}

func TestFleetTargetSnapshotRefusals(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 1)
	dynamic, selector := string(MembershipDynamic), `attr["climate"] == "humid"`
	_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "draft", MemberType: "device", MembershipMode: &dynamic, Selector: &selector})
	require.NoError(t, err)
	_, err = api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "areas", MemberType: "area"})
	require.NoError(t, err)
	two, zero := int32(2), int32(0)

	for name, c := range map[string]struct {
		req  *FleetTargetSnapshotRequest
		code string
	}{
		"no request":      {nil, FleetCodeInvalidRequest},
		"no source":       {&FleetTargetSnapshotRequest{Token: "x"}, FleetCodeInvalidRequest},
		"bad token":       {&FleetTargetSnapshotRequest{Token: "has space", GroupToken: "arid"}, FleetCodeInvalidRequest},
		"version zero":    {&FleetTargetSnapshotRequest{GroupToken: "arid", GroupVersion: &zero}, FleetCodeInvalidRequest},
		"unknown group":   {&FleetTargetSnapshotRequest{GroupToken: "nope"}, string(RejectGroupNotFound)},
		"not devices":     {&FleetTargetSnapshotRequest{GroupToken: "areas"}, string(RejectGroupNotADeviceGroup)},
		"never published": {&FleetTargetSnapshotRequest{GroupToken: "draft"}, string(RejectGroupNotPublished)},
		"unknown version": {&FleetTargetSnapshotRequest{GroupToken: "arid", GroupVersion: &two}, string(RejectGroupVersionNotFound)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := api.CreateFleetTargetSnapshot(ctx, c.req, "alice")
			require.Equal(t, c.code, fleetSnapshotCode(t, err))
		})
	}
	headers, members := storedSnapshotRows(t, api)
	require.Zero(t, headers, "a refused request stores nothing")
	require.Zero(t, members)

	_, err = api.CreateFleetTargetSnapshot(core.WithTenant(context.Background(), ""), &FleetTargetSnapshotRequest{GroupToken: "arid"}, "alice")
	require.Error(t, err)
}

func TestFleetTargetSnapshotMemberPaging(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 5)
	_, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "alice")
	require.NoError(t, err)

	page, err := api.FleetTargetSnapshotMembers(ctx, "snap", 0, 2)
	require.NoError(t, err)
	require.Equal(t, []string{"d001", "d002"}, memberTokens(page.Members))
	require.Equal(t, int32(2), page.NextAfter)
	page, err = api.FleetTargetSnapshotMembers(ctx, "snap", 2, 3)
	require.NoError(t, err)
	require.Equal(t, []string{"d003", "d004", "d005"}, memberTokens(page.Members))
	require.Zero(t, page.NextAfter, "the page that ends at the last ordinal says so, without an empty page after it")
	page, err = api.FleetTargetSnapshotMembers(ctx, "snap", 5, 3)
	require.NoError(t, err)
	require.Empty(t, page.Members)
	require.Zero(t, page.NextAfter)

	for _, first := range []int{0, -1, MaxFleetTargetMemberPage + 1} {
		_, err = api.FleetTargetSnapshotMembers(ctx, "snap", 0, first)
		require.Equal(t, FleetCodeInvalidRequest, fleetSnapshotCode(t, err), "first=%d", first)
	}
	_, err = api.FleetTargetSnapshotMembers(ctx, "snap", -1, 2)
	require.Equal(t, FleetCodeInvalidRequest, fleetSnapshotCode(t, err))
	_, err = api.FleetTargetSnapshotMembers(ctx, "no-such", 0, 2)
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))

	for text, want := range map[string]int32{"": 0, "0": 0, "17": 17} {
		got, err := ParseFleetTargetMemberCursor(text)
		require.NoError(t, err, text)
		require.Equal(t, want, got, text)
	}
	for _, bad := range []string{"-1", "x", "1.5", "99999999999"} {
		_, err := ParseFleetTargetMemberCursor(bad)
		require.Equal(t, FleetCodeInvalidRequest, fleetSnapshotCode(t, err), bad)
	}
}

// Another tenant sees nothing of a snapshot, and its own snapshot under the same token is its own.
func TestAFleetTargetSnapshotBelongsToItsTenant(t *testing.T) {
	api, acme := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, acme, 3)
	_, err := api.CreateFleetTargetSnapshot(acme, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "alice")
	require.NoError(t, err)

	globex := core.WithTenant(context.Background(), "globex")
	view, err := api.FleetTargetSnapshotByToken(globex, "snap")
	require.NoError(t, err)
	require.Nil(t, view)
	_, err = api.FleetTargetSnapshotMembers(globex, "snap", 0, 10)
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))
	_, err = api.CreateFleetTargetSnapshot(globex, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "mallory")
	require.Equal(t, string(RejectGroupNotFound), fleetSnapshotCode(t, err), "acme's group is not globex's to walk")

	_, err = api.CreateDeviceType(globex, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	seedDeviceWithClimate(t, api, globex, "g1", "arid")
	seedPublishedDeviceGroup(t, api, globex, "arid", `attr["climate"] == "arid"`)
	own, err := api.CreateFleetTargetSnapshot(globex, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "mallory")
	require.NoError(t, err)
	require.Equal(t, int32(1), own.DeviceCount)
	require.Equal(t, []string{"g1"}, memberTokens(allSnapshotMembers(t, api, globex, "snap", 10)))
	require.Equal(t, []string{"d001", "d002", "d003"}, memberTokens(allSnapshotMembers(t, api, acme, "snap", 10)))
}

func setFleetClock(t *testing.T, now *time.Time) {
	t.Helper()
	old := fleetClock
	fleetClock = func() time.Time { return *now }
	t.Cleanup(func() { fleetClock = old })
}

// Past its expiry a snapshot reads as absent, and the sweep deletes it: the members in chunks,
// the header last. A live snapshot is left alone.
func TestAnExpiredFleetTargetSnapshotIsAbsentAndSwept(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 7)
	now := time.Date(2027, 1, 6, 12, 0, 0, 0, time.UTC)
	setFleetClock(t, &now)
	_, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "old", GroupToken: "arid"}, "alice")
	require.NoError(t, err)
	now = now.Add(time.Hour)
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "young", GroupToken: "arid"}, "alice")
	require.NoError(t, err)

	// One second before expiry it is still there, and a sweep deletes nothing.
	now = time.Date(2027, 1, 7, 11, 59, 59, 0, time.UTC)
	require.NoError(t, api.SweepExpiredFleetTargetSnapshots(ctx))
	require.Len(t, allSnapshotMembers(t, api, ctx, "old", 100), 7)

	now = time.Date(2027, 1, 7, 12, 0, 0, 0, time.UTC)
	view, err := api.FleetTargetSnapshotByToken(ctx, "old")
	require.NoError(t, err)
	require.Nil(t, view, "an expired snapshot reads as absent before the sweep has run")
	_, err = api.FleetTargetSnapshotMembers(ctx, "old", 0, 10)
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))

	api.fleetSnapshotLimits = fleetSnapshotLimits{purge: 3}
	require.NoError(t, api.SweepExpiredFleetTargetSnapshots(ctx))
	headers, members := storedSnapshotRows(t, api)
	require.Equal(t, int64(1), headers)
	require.Equal(t, int64(7), members, "only the live snapshot's members remain")
	require.Len(t, allSnapshotMembers(t, api, ctx, "young", 100), 7)

	// The token is free again.
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "old", GroupToken: "arid"}, "alice")
	require.NoError(t, err)
}

// The purge deletes a chunk a transaction and records how far it got, so one that dies partway
// is finished by the next pass and never leaves members without a header.
func TestTheFleetTargetSnapshotPurgeIsChunkedAndResumable(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 7)
	now := time.Date(2027, 1, 6, 12, 0, 0, 0, time.UTC)
	setFleetClock(t, &now)
	view, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "old", GroupToken: "arid"}, "alice")
	require.NoError(t, err)

	// Live: the purge refuses to touch it.
	require.NoError(t, api.purgeFleetTargetSnapshot(ctx, view.Snapshot.ID))
	_, members := storedSnapshotRows(t, api)
	require.Equal(t, int64(7), members)

	now = now.Add(FleetTargetSnapshotTTL)
	cancelled, cancel := context.WithCancel(ctx)
	chunks := 0
	api.fleetSnapshotLimits = fleetSnapshotLimits{purge: 3, afterPurgeChunk: func() {
		chunks++
		cancel() // the purger dies after its first chunk
	}}
	require.ErrorIs(t, api.purgeFleetTargetSnapshot(cancelled, view.Snapshot.ID), context.Canceled)
	headers, members := storedSnapshotRows(t, api)
	require.Equal(t, int64(1), headers, "the header outlives its members, never the reverse")
	require.Equal(t, int64(4), members)
	row, err := api.fleetSnapshotRow(ctx, "old")
	require.NoError(t, err)
	require.Equal(t, int32(4), row.DeviceCount)

	api.fleetSnapshotLimits = fleetSnapshotLimits{purge: 3}
	require.NoError(t, api.SweepExpiredFleetTargetSnapshots(ctx))
	headers, members = storedSnapshotRows(t, api)
	require.Zero(t, headers)
	require.Zero(t, members)
}

// A tenant holds a bounded number of live snapshots; an expired one no longer counts.
func TestATenantHoldsABoundedNumberOfLiveFleetTargetSnapshots(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 2)
	now := time.Date(2027, 1, 6, 12, 0, 0, 0, time.UTC)
	setFleetClock(t, &now)
	api.fleetSnapshotLimits = fleetSnapshotLimits{live: 2}
	for _, token := range []string{"a", "b"} {
		_, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: token, GroupToken: "arid"}, "alice")
		require.NoError(t, err)
		now = now.Add(time.Hour)
	}
	_, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "c", GroupToken: "arid"}, "alice")
	require.Equal(t, FleetCodeQuotaExceeded, fleetSnapshotCode(t, err))
	// A replay of one it holds is not a new snapshot and is not refused.
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "a", GroupToken: "arid"}, "alice")
	require.NoError(t, err)

	now = time.Date(2027, 1, 7, 12, 30, 0, 0, time.UTC) // "a" has expired, "b" has not
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "c", GroupToken: "arid"}, "alice")
	require.NoError(t, err)
}

// A group deleted while it is being walked must not end the walk as though the group were
// exhausted: the snapshot stays incomplete and says why.
func TestAGroupDeletedMidWalkDoesNotCompleteTheSnapshot(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	for i := 1; i <= 5; i++ {
		seedDeviceWithClimate(t, api, ctx, fmt.Sprintf("d%d", i), "")
	}
	_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	edges := []*EntityRelationshipCreateRequest{}
	for i := 1; i <= 5; i++ {
		edges = append(edges, &EntityRelationshipCreateRequest{Token: fmt.Sprintf("e%d", i), RelationshipType: MembershipRelationshipType,
			SourceType: string(entity.TypeGroup), Source: "fleet", TargetType: entity.TypeDevice.String(), Target: fmt.Sprintf("d%d", i)})
	}
	_, err = api.CreateEntityRelationships(ctx, edges)
	require.NoError(t, err)

	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2, afterChunk: func(stored int) error {
		if stored == 2 {
			require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "fleet").Delete(&EntityGroup{}).Error)
		}
		return nil
	}}
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "fleet"}, "alice")
	require.Equal(t, FleetCodeSnapshotSourceGone, fleetSnapshotCode(t, err))
	row, err := api.fleetSnapshotRow(ctx, "snap")
	require.NoError(t, err)
	require.False(t, row.Complete())

	// Unlike a completed snapshot, an incomplete one cannot be finished without its source:
	// the repeat is refused, and the stored prefix is still not a target set.
	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2}
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "fleet"}, "alice")
	require.Equal(t, string(RejectGroupNotFound), fleetSnapshotCode(t, err))
	_, err = api.FleetTargetSnapshotMembers(ctx, "snap", 0, 10)
	require.Equal(t, FleetCodeSnapshotIncomplete, fleetSnapshotCode(t, err))
}

const humidSelector = `attr["climate"] == "humid"`

// redraftAsHumid points the group's editable DRAFT at the humid devices, a set disjoint from the
// arid ones its published version selects.
func redraftAsHumid(t *testing.T, api *Api, ctx context.Context, group string) {
	t.Helper()
	_, err := api.UpdateEntityGroup(ctx, group, nil, &EntityGroupUpdateRequest{Selector: dcgraphql.OptionalStringOf(humidSelector)})
	require.NoError(t, err)
}

// 🔴 A dynamic group is walked at its PUBLISHED version's frozen selector, never at the draft.
// Every other dynamic fixture in this file has a draft equal to what it published, so it could
// not tell the two apart; here the draft selects a disjoint set of devices.
func TestAFleetTargetSnapshotReadsThePublishedSelectorNotTheDraft(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 3)
	for i := 1; i <= 2; i++ {
		seedDeviceWithClimate(t, api, ctx, fmt.Sprintf("h%03d", i), "humid")
	}
	redraftAsHumid(t, api, ctx, "arid")

	view, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "alice")
	require.NoError(t, err)
	require.Equal(t, int32(1), view.Snapshot.GroupVersion.Int32)
	require.Equal(t, []string{"d001", "d002", "d003"}, memberTokens(allSnapshotMembers(t, api, ctx, "snap", 10)),
		"the snapshot followed the mutable draft; it must read the frozen published version")
}

// 🔴 A version published WHILE a snapshot is being walked does not move it: the walk that died
// is finished at the version it started on, an explicit request for that version still reads it,
// and only a new snapshot of "the published version" reads the new one.
func TestAPublishMidWalkDoesNotMoveASnapshotOffItsVersion(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	seedAridGroup(t, api, ctx, 5)
	for i := 1; i <= 3; i++ {
		seedDeviceWithClimate(t, api, ctx, fmt.Sprintf("h%03d", i), "humid")
	}
	died := errors.New("the walker died")
	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2, afterChunk: func(stored int) error {
		if stored != 2 {
			return nil
		}
		redraftAsHumid(t, api, ctx, "arid")
		v2, err := api.PublishEntityGroup(ctx, "arid", nil, nil, "test")
		require.NoError(t, err)
		require.Equal(t, int32(2), v2.Version)
		return died
	}}
	req := &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}
	_, err := api.CreateFleetTargetSnapshot(ctx, req, "alice")
	require.ErrorIs(t, err, died)

	arid := []string{"d001", "d002", "d003", "d004", "d005"}
	api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: 2}
	view, err := api.CreateFleetTargetSnapshot(ctx, req, "alice")
	require.NoError(t, err)
	require.True(t, view.Snapshot.Complete())
	require.Equal(t, int32(1), view.Snapshot.GroupVersion.Int32, "the interrupted walk stays on the version it started on")
	require.Equal(t, arid, memberTokens(allSnapshotMembers(t, api, ctx, "snap", 10)))

	one := int32(1)
	view, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "pinned", GroupToken: "arid", GroupVersion: &one}, "alice")
	require.NoError(t, err)
	require.Equal(t, int32(1), view.Snapshot.GroupVersion.Int32)
	require.Equal(t, arid, memberTokens(allSnapshotMembers(t, api, ctx, "pinned", 10)))

	// The control: the version now published is the humid one, and a new snapshot reads it.
	view, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "now", GroupToken: "arid"}, "alice")
	require.NoError(t, err)
	require.Equal(t, int32(2), view.Snapshot.GroupVersion.Int32)
	require.Equal(t, []string{"h001", "h002", "h003"}, memberTokens(allSnapshotMembers(t, api, ctx, "now", 10)))
}

// seedStaticFleet creates devices d1..dN and a static group "fleet" with one member edge per
// (edge token, device) pair given.
func seedStaticFleet(t *testing.T, api *Api, ctx context.Context, devices int, edges [][2]string) {
	t.Helper()
	for i := 1; i <= devices; i++ {
		seedDeviceWithClimate(t, api, ctx, fmt.Sprintf("d%d", i), "")
	}
	_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	reqs := []*EntityRelationshipCreateRequest{}
	for _, e := range edges {
		reqs = append(reqs, &EntityRelationshipCreateRequest{Token: e[0], RelationshipType: MembershipRelationshipType,
			SourceType: string(entity.TypeGroup), Source: "fleet", TargetType: entity.TypeDevice.String(), Target: e[1]})
	}
	_, err = api.CreateEntityRelationships(ctx, reqs)
	require.NoError(t, err)
}

// 🔴 A snapshot is frozen and outlives its source. A caller whose first answer was lost repeats
// the create; if the group has been deleted in between, the repeat must still return the
// completed snapshot, not refuse it for a group the snapshot no longer needs.
func TestARepeatedCreateReturnsACompletedSnapshotAfterItsGroupIsDeleted(t *testing.T) {
	api, ctx := newFleetSnapshotTestApi(t)
	// The group delete clears the group's alarms, which the group fixture has no table for.
	require.NoError(t, api.RDB.Database.AutoMigrate(&Alarm{}))
	seedStaticFleet(t, api, ctx, 2, [][2]string{{"e1", "d1"}, {"e2", "d2"}})
	req := &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "fleet"}
	first, err := api.CreateFleetTargetSnapshot(ctx, req, "alice")
	require.NoError(t, err)

	deleted, err := api.DeleteEntityGroup(ctx, "fleet")
	require.NoError(t, err)
	require.True(t, deleted)

	again, err := api.CreateFleetTargetSnapshot(ctx, req, "alice")
	require.NoError(t, err, "the repeat of a completed create must not need the deleted group")
	require.Equal(t, first.Snapshot.ID, again.Snapshot.ID)
	require.True(t, again.Snapshot.Complete())
	require.Equal(t, int32(2), again.DeviceCount)
	require.Equal(t, []string{"d1", "d2"}, memberTokens(allSnapshotMembers(t, api, ctx, "snap", 10)))

	// It is still the same request that is answered: another source under the token conflicts,
	// whether or not that source exists.
	one := int32(1)
	for name, other := range map[string]*FleetTargetSnapshotRequest{
		"another group":    {Token: "snap", GroupToken: "elsewhere"},
		"a pinned version": {Token: "snap", GroupToken: "fleet", GroupVersion: &one},
	} {
		_, err = api.CreateFleetTargetSnapshot(ctx, other, "alice")
		require.Equal(t, FleetCodeConflict, fleetSnapshotCode(t, err), name)
	}
	// And a NEW snapshot of the deleted group is refused: there is nothing left to walk.
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "new", GroupToken: "fleet"}, "alice")
	require.Equal(t, string(RejectGroupNotFound), fleetSnapshotCode(t, err))
	headers, members := storedSnapshotRows(t, api)
	require.Equal(t, int64(1), headers)
	require.Equal(t, int64(2), members)
}

// 🔴 Nothing makes a (group, device) pair of member edges unique, so a device may be named by
// several. It is still ONE member: the target resolver and the snapshot walk must each return
// it once, at every page size, and agree with each other.
func TestDuplicateMemberEdgesNameADeviceOnce(t *testing.T) {
	want := []string{"d1", "d3", "d4"}
	edges := [][2]string{{"e1", "d1"}, {"e1-again", "d1"}, {"e3", "d3"}, {"e3-b", "d3"}, {"e3-c", "d3"}, {"e4", "d4"}}
	for _, size := range []int{1, 2, 3, 100} {
		t.Run(fmt.Sprintf("page %d", size), func(t *testing.T) {
			api, ctx := newFleetSnapshotTestApi(t)
			seedStaticFleet(t, api, ctx, 5, edges)

			resolved := walkAll(t, api, ctx, "fleet", size)
			require.Equal(t, want, resolved, "the resolver returned a device once per edge")

			api.fleetSnapshotLimits = fleetSnapshotLimits{chunk: size}
			view, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "fleet"}, "alice")
			require.NoError(t, err)
			require.Equal(t, int32(len(want)), view.DeviceCount)
			require.Equal(t, resolved, memberTokens(allSnapshotMembers(t, api, ctx, "snap", size)),
				"the snapshot and the resolver disagree about who is in the group")
		})
	}
}
