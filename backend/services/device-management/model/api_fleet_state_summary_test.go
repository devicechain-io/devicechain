// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------------------------
// The ten-thousand-device fixture.
//
// 🔴 THE EXPECTED COUNTS BELOW ARE WRITTEN BY HAND, NOT COMPUTED. Each cohort is a number of
// devices put into one configuration state by the rows the seeder writes for it; which bucket a
// cohort belongs in was decided by reading the contract, and the totals per bucket were added up
// on paper. Nothing here asks the code under test, or a second query that could share its
// predicate, what the answer should be.
//
// revisions  the newest revision minted for the device; every revision from 1 up to it is stored.
// report     "" (no state row), "SYNC_ONLY" (a state row that records a sync and no report), or
//            the status of the device's last report.
// reportedRevision / foreignDigest  the revision that report was about, and whether it carried a
//            digest other than that revision's.
// ---------------------------------------------------------------------------------------------

type fleetStateCohort struct {
	name             string
	devices          int
	revisions        int64
	report           string
	reportedRevision int64
	foreignDigest    bool
}

var fleetStateFixtureCohorts = []fleetStateCohort{
	// Converged: desired r2, reported APPLIED r2.
	{name: "applied-current", devices: 4100, revisions: 2, report: "APPLIED", reportedRevision: 2},
	// The state row still says "APPLIED" from r1 while r2 is desired.
	{name: "applied-r1-desired-r2", devices: 1700, revisions: 2, report: "APPLIED", reportedRevision: 1},
	// Holds the current revision, has not applied it.
	{name: "received-current", devices: 300, revisions: 1, report: "RECEIVED", reportedRevision: 1},
	// Says APPLIED for the current revision number, with a digest that is not that revision's.
	{name: "applied-foreign-digest", devices: 150, revisions: 2, report: "APPLIED", reportedRevision: 2, foreignDigest: true},
	// Refused the current revision.
	{name: "rejected-current", devices: 450, revisions: 2, report: "REJECTED", reportedRevision: 2},
	// Refused r1; r2 is desired now and the device has said nothing of it.
	{name: "rejected-r1-desired-r2", devices: 250, revisions: 2, report: "REJECTED", reportedRevision: 1},
	// A revision is desired; the device has no state row at all.
	{name: "no-state-row", devices: 1300, revisions: 1},
	// A revision is desired; the device synced and never reported.
	{name: "synced-never-reported", devices: 200, revisions: 1, report: "SYNC_ONLY"},
	// Nothing was ever minted for the device.
	{name: "no-revision", devices: 1550},
}

const fleetStateFixtureDevices = 10000 // 4100+1700+300+150+450+250+1300+200+1550

// fleetStateFixtureConfigSync is the CONFIG_SYNC answer for the fixture's group.
//
//	IN_SYNC        4100                      applied-current
//	PENDING        1700 + 300 + 150 + 250    applied-r1-desired-r2, received-current,
//	                                         applied-foreign-digest, rejected-r1-desired-r2
//	REJECTED       450                       rejected-current
//	NEVER_REPORTED 1300 + 200                no-state-row, synced-never-reported
//	NOT_CONFIGURED 1550                      no-revision
var fleetStateFixtureConfigSync = []FleetStateBucket{
	{Value: "IN_SYNC", Count: 4100},
	{Value: "PENDING", Count: 2400},
	{Value: "NOT_CONFIGURED", Count: 1550},
	{Value: "NEVER_REPORTED", Count: 1500},
	{Value: "REJECTED", Count: 450},
}

// fleetStateFixtureDeviceTypes is the DEVICE_TYPE answer: device i of the group (from 0) has
// type fs-type-(i mod 3), and 0..9999 holds 3334 multiples of three.
var fleetStateFixtureDeviceTypes = []FleetStateBucket{
	{Value: "fs-type-0", Count: 3334},
	{Value: "fs-type-1", Count: 3333},
	{Value: "fs-type-2", Count: 3333},
}

// fleetStateFixtureOutsiders are devices seeded beside the group that are NOT members of it, all
// converged. They are the negative control: a summary that counted them would be 10300 devices.
const fleetStateFixtureOutsiders = 300

func fleetStateDigest(device, revision int) string {
	return fmt.Sprintf("sha256:%064x", device*16+revision)
}

// seedFleetStateFixture writes the fixture into ctx's tenant: three device types, the static
// group "fs-fleet" of ten thousand devices in the cohorts above, and the outsiders. Rows are
// written in batches through the models, so the same seeder serves the SQLite unit fixture and
// the real engine.
//
// A device's cohort is decided by a fixed permutation of its position, so the cohorts are
// interleaved through the id order the summary reads in and every chunk holds a mixture.
func seedFleetStateFixture(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	tenant, ok := core.TenantFromContext(ctx)
	require.True(t, ok)
	total := 0
	for _, c := range fleetStateFixtureCohorts {
		total += c.devices
	}
	require.Equal(t, fleetStateFixtureDevices, total, "the cohort sizes no longer add up to the fixture")

	typeIds := make([]uint, 3)
	for i := range typeIds {
		dt, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: fmt.Sprintf("fs-type-%d", i)})
		require.NoError(t, err)
		typeIds[i] = dt.ID
	}
	db := func() *gorm.DB { return api.RDB.DB(ctx) }

	all := fleetStateFixtureDevices + fleetStateFixtureOutsiders
	devices := make([]Device, 0, all)
	for i := 0; i < all; i++ {
		token := fmt.Sprintf("fs-%05d", i)
		if i >= fleetStateFixtureDevices {
			token = fmt.Sprintf("fs-outside-%03d", i-fleetStateFixtureDevices)
		}
		devices = append(devices, Device{TenantScoped: rdb.TenantScoped{TenantId: tenant},
			TokenReference: rdb.TokenReference{Token: token}, DeviceTypeId: typeIds[i%3]})
	}
	require.NoError(t, db().CreateInBatches(&devices, 500).Error)

	group, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "fs-fleet", MemberType: "device"})
	require.NoError(t, err)
	member, err := api.EnsureMembershipType(ctx)
	require.NoError(t, err)

	cohortOf := func(position int) fleetStateCohort {
		// 7919 is prime and shares no factor with 10000, so this visits every slot once.
		slot := (position * 7919) % fleetStateFixtureDevices
		for _, c := range fleetStateFixtureCohorts {
			if slot < c.devices {
				return c
			}
			slot -= c.devices
		}
		t.Fatalf("position %d is in no cohort", position)
		return fleetStateCohort{}
	}

	edges := make([]EntityRelationship, 0, fleetStateFixtureDevices)
	revisions := make([]DeviceConfigurationRevision, 0, 2*all)
	states := make([]DeviceConfigurationState, 0, all)
	for i, d := range devices {
		cohort := fleetStateCohort{name: "outsider", revisions: 2, report: "APPLIED", reportedRevision: 2}
		if i < fleetStateFixtureDevices {
			cohort = cohortOf(i)
			edges = append(edges, EntityRelationship{TenantScoped: rdb.TenantScoped{TenantId: tenant},
				TokenReference: rdb.TokenReference{Token: "fs-m-" + d.Token},
				SourceType:     string(entity.TypeGroup), SourceId: group.ID,
				TargetType: string(entity.TypeDevice), TargetId: d.ID, TargetToken: d.Token,
				RelationshipTypeId: member.ID})
		}
		for r := int64(1); r <= cohort.revisions; r++ {
			revisions = append(revisions, DeviceConfigurationRevision{TenantScoped: rdb.TenantScoped{TenantId: tenant},
				DeviceId: d.ID, Revision: r, Document: "{}", Digest: fleetStateDigest(i, int(r))})
		}
		switch cohort.report {
		case "":
		case "SYNC_ONLY":
			states = append(states, DeviceConfigurationState{TenantScoped: rdb.TenantScoped{TenantId: tenant},
				DeviceId: d.ID, LastSyncAt: sql.NullTime{Time: time.Unix(1_700_000_000, 0).UTC(), Valid: true}})
		default:
			digest := fleetStateDigest(i, int(cohort.reportedRevision))
			if cohort.foreignDigest {
				digest = fleetStateDigest(i, 9)
			}
			states = append(states, DeviceConfigurationState{TenantScoped: rdb.TenantScoped{TenantId: tenant},
				DeviceId:         d.ID,
				ReportedRevision: sql.NullInt64{Int64: cohort.reportedRevision, Valid: true},
				ReportedDigest:   sql.NullString{String: digest, Valid: true},
				ReportedStatus:   sql.NullString{String: cohort.report, Valid: true}})
		}
	}
	require.NoError(t, db().CreateInBatches(&edges, 500).Error)
	require.NoError(t, db().CreateInBatches(&revisions, 500).Error)
	require.NoError(t, db().CreateInBatches(&states, 500).Error)
}

// requireFleetStateFixture reads the fixture through one target and requires the hand-written
// answers: every bucket, the capped forms, and counts that add up.
func requireFleetStateFixture(t *testing.T, api *Api, ctx context.Context, target FleetStateTarget) {
	t.Helper()
	got, err := api.FleetStateSummary(ctx, target, FleetDimensionConfigSync, 0)
	require.NoError(t, err)
	require.Equal(t, fleetStateFixtureConfigSync, got.Buckets)
	require.Equal(t, int32(10000), got.DeviceCount)
	require.Zero(t, got.OtherCount)
	require.False(t, got.TruncatedBuckets)
	require.Equal(t, FleetDimensionConfigSync, got.GroupBy)
	require.False(t, got.GroupVersion.Valid, "the fixture's group is static")
	require.False(t, got.AsOf.IsZero())

	// The cap at exactly the number of values truncates nothing.
	got, err = api.FleetStateSummary(ctx, target, FleetDimensionConfigSync, 5)
	require.NoError(t, err)
	require.Equal(t, fleetStateFixtureConfigSync, got.Buckets)
	require.False(t, got.TruncatedBuckets)
	require.Zero(t, got.OtherCount)

	// Two buckets: the other three values are 1550 + 1500 + 450 = 3500 devices, kept in
	// otherCount.
	got, err = api.FleetStateSummary(ctx, target, FleetDimensionConfigSync, 2)
	require.NoError(t, err)
	require.Equal(t, []FleetStateBucket{{Value: "IN_SYNC", Count: 4100}, {Value: "PENDING", Count: 2400}}, got.Buckets)
	require.Equal(t, int32(3500), got.OtherCount)
	require.True(t, got.TruncatedBuckets)
	require.Equal(t, int32(10000), got.DeviceCount)

	got, err = api.FleetStateSummary(ctx, target, FleetDimensionDeviceType, 0)
	require.NoError(t, err)
	require.Equal(t, fleetStateFixtureDeviceTypes, got.Buckets)
	require.Equal(t, int32(10000), got.DeviceCount)
	require.False(t, got.TruncatedBuckets)

	// One bucket: 3333 + 3333 = 6666 devices of the other two types.
	got, err = api.FleetStateSummary(ctx, target, FleetDimensionDeviceType, 1)
	require.NoError(t, err)
	require.Equal(t, []FleetStateBucket{{Value: "fs-type-0", Count: 3334}}, got.Buckets)
	require.Equal(t, int32(6666), got.OtherCount)
	require.True(t, got.TruncatedBuckets)
}

var fleetStateModels = []any{&DeviceConfigurationRevision{}, &DeviceConfigurationReport{}, &DeviceConfigurationState{}}

// newFleetStateTestApi is the snapshot fixture with the configuration tables, in tenant acme.
func newFleetStateTestApi(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api, ctx := newFleetSnapshotTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(fleetStateModels...))
	return api, ctx
}

// TestTheTenThousandDeviceFleetStateFixture: the fixture read as a group and as a snapshot of
// that group, at the default chunk and at one that does not divide the fixture.
func TestTheTenThousandDeviceFleetStateFixture(t *testing.T) {
	api, ctx := newFleetStateTestApi(t)
	seedFleetStateFixture(t, api, ctx)
	view, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "fs-snap", GroupToken: "fs-fleet"}, "tester")
	require.NoError(t, err)
	require.Equal(t, int32(10000), view.DeviceCount)

	for _, chunk := range []int{0, 777} {
		api.fleetSnapshotLimits.stateChunk = chunk
		for name, target := range map[string]FleetStateTarget{
			"group": {GroupToken: "fs-fleet"}, "snapshot": {SnapshotToken: "fs-snap"}} {
			t.Run(fmt.Sprintf("%s/chunk-%d", name, chunk), func(t *testing.T) {
				requireFleetStateFixture(t, api, ctx, target)
			})
		}
	}
}

// ---------------------------------------------------------------------------------------------
// The classification, case by case.
// ---------------------------------------------------------------------------------------------

func TestConfigSyncBucket(t *testing.T) {
	r2 := &DeviceConfigurationRevision{Revision: 2, Digest: "sha256:two"}
	state := func(status string, revision int64, digest string) *DeviceConfigurationState {
		return &DeviceConfigurationState{
			ReportedStatus:   sql.NullString{String: status, Valid: true},
			ReportedRevision: sql.NullInt64{Int64: revision, Valid: true},
			ReportedDigest:   sql.NullString{String: digest, Valid: true},
		}
	}
	for _, c := range []struct {
		name     string
		desired  *DeviceConfigurationRevision
		reported *DeviceConfigurationState
		want     string
	}{
		{"nothing minted, nothing reported", nil, nil, "NOT_CONFIGURED"},
		{"nothing minted, a state row that says APPLIED", nil, state("APPLIED", 1, "sha256:one"), "NOT_CONFIGURED"},
		{"desired, no state row", r2, nil, "NEVER_REPORTED"},
		{"desired, synced and never reported", r2, &DeviceConfigurationState{LastSyncAt: sql.NullTime{Valid: true}}, "NEVER_REPORTED"},
		{"applied the current revision", r2, state("APPLIED", 2, "sha256:two"), "IN_SYNC"},
		{"applied r1 while r2 is desired", r2, state("APPLIED", 1, "sha256:one"), "PENDING"},
		{"applied r1, whose digest equals the current one", r2, state("APPLIED", 1, "sha256:two"), "PENDING"},
		{"applied the current number with another digest", r2, state("APPLIED", 2, "sha256:other"), "PENDING"},
		{"received the current revision", r2, state("RECEIVED", 2, "sha256:two"), "PENDING"},
		{"rejected the current revision", r2, state("REJECTED", 2, "sha256:two"), "REJECTED"},
		{"rejected r1 while r2 is desired", r2, state("REJECTED", 1, "sha256:one"), "PENDING"},
		{"rejected the current number with another digest", r2, state("REJECTED", 2, "sha256:other"), "PENDING"},
		{"a report newer than the head that was read", r2, state("APPLIED", 3, "sha256:three"), "PENDING"},
		{"a status this build does not know", r2, state("FUTURE", 2, "sha256:two"), "PENDING"},
	} {
		require.Equal(t, c.want, ConfigSyncBucket(c.desired, c.reported), c.name)
	}
}

// IN_SYNC is exactly "not pending" as the single-device read decides it, for a device that has a
// desired revision: the summary and deviceConfiguration can never disagree about convergence.
func TestConfigSyncAgreesWithIsPending(t *testing.T) {
	desired := &DeviceConfigurationRevision{Revision: 2, Digest: "sha256:two"}
	checked := 0
	for _, status := range []string{"APPLIED", "RECEIVED", "REJECTED"} {
		for _, revision := range []int64{1, 2, 3} {
			for _, digest := range []string{"sha256:one", "sha256:two"} {
				reported := &DeviceConfigurationState{
					ReportedStatus:   sql.NullString{String: status, Valid: true},
					ReportedRevision: sql.NullInt64{Int64: revision, Valid: true},
					ReportedDigest:   sql.NullString{String: digest, Valid: true}}
				inSync := ConfigSyncBucket(desired, reported) == FleetConfigInSync
				require.Equal(t, !IsPending(desired, reported), inSync, "%s r%d %s", status, revision, digest)
				checked++
			}
		}
	}
	require.Equal(t, 18, checked)
	require.True(t, IsPending(desired, nil))
	require.Equal(t, FleetConfigNeverReported, ConfigSyncBucket(desired, nil))
}

func TestFleetStateBucketsBeyondTheCapAreSummedNotDropped(t *testing.T) {
	counts := map[string]int64{"a": 50, "b": 40, "c": 30, "d": 20, "e": 10, "f": 5, "g": 1, "zero": 0}
	// first = 3 keeps a, b and c; d + e + f + g = 20 + 10 + 5 + 1 = 36.
	buckets, other, truncated := capFleetStateBuckets(counts, 3)
	require.Equal(t, []FleetStateBucket{{"a", 50}, {"b", 40}, {"c", 30}}, buckets)
	require.Equal(t, int64(36), other)
	require.True(t, truncated)

	// A value nothing was counted under is not a bucket, so seven values fit a cap of seven.
	buckets, other, truncated = capFleetStateBuckets(counts, 7)
	require.Len(t, buckets, 7)
	require.Zero(t, other)
	require.False(t, truncated)

	// Equal counts order by value, so the answer does not depend on map order.
	buckets, other, truncated = capFleetStateBuckets(map[string]int64{"y": 2, "x": 2, "z": 2}, 2)
	require.Equal(t, []FleetStateBucket{{"x", 2}, {"y", 2}}, buckets)
	require.Equal(t, int64(2), other)
	require.True(t, truncated)

	buckets, other, truncated = capFleetStateBuckets(map[string]int64{}, 50)
	require.Empty(t, buckets)
	require.NotNil(t, buckets)
	require.Zero(t, other)
	require.False(t, truncated)
}

// ---------------------------------------------------------------------------------------------
// Through the real write path.
// ---------------------------------------------------------------------------------------------

// newFleetStateConfigApi is the configuration fixture (real declaration, real revision minting,
// real device reports) with the group and snapshot tables.
func newFleetStateConfigApi(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api, ctx := configTestApi(t)
	// Only the tables the configuration fixture does not already have: migrating an existing
	// one reads its columns through a statement the tenant guard refuses outside a migration.
	require.NoError(t, api.RDB.Database.AutoMigrate(&StaticMembershipGeneration{}, &FleetTargetSnapshot{}, &FleetTargetSnapshotMember{}))
	return api, ctx
}

func fleetStateJoin(t *testing.T, api *Api, ctx context.Context, group string, devices ...string) {
	t.Helper()
	for _, device := range devices {
		_, err := api.CreateEntityRelationships(ctx, []*EntityRelationshipCreateRequest{{
			Token: group + "-" + device, RelationshipType: MembershipRelationshipType,
			SourceType: string(entity.TypeGroup), Source: group, TargetType: entity.TypeDevice.String(), Target: device}})
		require.NoError(t, err)
	}
}

func fleetStateBuckets(t *testing.T, api *Api, ctx context.Context, target FleetStateTarget) map[string]int32 {
	t.Helper()
	got, err := api.FleetStateSummary(ctx, target, FleetDimensionConfigSync, 0)
	require.NoError(t, err)
	out := map[string]int32{}
	sum := got.OtherCount
	for _, b := range got.Buckets {
		out[b.Value] = b.Count
		sum += b.Count
	}
	require.Equal(t, got.DeviceCount, sum, "the buckets do not add up to deviceCount")
	return out
}

// One device, taken through the states a real device passes through, by the attribute write that
// mints a revision and the report path that records a verdict: the summary follows the DESIRED
// revision, not the last thing the state row said.
func TestFleetStateSummaryFollowsTheDesiredRevision(t *testing.T) {
	api, ctx := newFleetStateConfigApi(t)
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "mode", ValueType: string(AttributeValueString)}})
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "bare", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	_, err = api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	fleetStateJoin(t, api, ctx, "fleet", "dev", "bare")
	fleet := FleetStateTarget{GroupToken: "fleet"}

	require.Equal(t, map[string]int32{"NOT_CONFIGURED": 2}, fleetStateBuckets(t, api, ctx, fleet))

	setConfigAttr(t, api, ctx, AttributeScopeShared, "mode", AttributeValueString, "eco")
	r1 := readConfig(t, api, ctx).Desired
	require.Equal(t, int64(1), r1.Revision)
	require.Equal(t, map[string]int32{"NEVER_REPORTED": 1, "NOT_CONFIGURED": 1}, fleetStateBuckets(t, api, ctx, fleet))

	require.NoError(t, api.ApplyDeviceConfigurationReport(ctx, "dev", 1, r1.Digest, ConfigurationReceived, nil))
	require.Equal(t, map[string]int32{"PENDING": 1, "NOT_CONFIGURED": 1}, fleetStateBuckets(t, api, ctx, fleet))

	require.NoError(t, api.ApplyDeviceConfigurationReport(ctx, "dev", 1, r1.Digest, ConfigurationApplied, nil))
	require.Equal(t, map[string]int32{"IN_SYNC": 1, "NOT_CONFIGURED": 1}, fleetStateBuckets(t, api, ctx, fleet))

	// 🔴 A second revision is desired. The state row is untouched and still says APPLIED r1.
	setConfigAttr(t, api, ctx, AttributeScopeShared, "mode", AttributeValueString, "boost")
	config := readConfig(t, api, ctx)
	require.Equal(t, int64(2), config.Desired.Revision)
	require.Equal(t, "APPLIED", config.Reported.ReportedStatus.String)
	require.Equal(t, int64(1), config.Reported.ReportedRevision.Int64)
	require.True(t, config.Pending)
	require.Equal(t, map[string]int32{"PENDING": 1, "NOT_CONFIGURED": 1}, fleetStateBuckets(t, api, ctx, fleet))

	// A snapshot made now is the same two devices, and reads the same state.
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "fleet"}, "tester")
	require.NoError(t, err)
	snap := FleetStateTarget{SnapshotToken: "snap"}
	require.Equal(t, map[string]int32{"PENDING": 1, "NOT_CONFIGURED": 1}, fleetStateBuckets(t, api, ctx, snap))

	require.NoError(t, api.ApplyDeviceConfigurationReport(ctx, "dev", 2, config.Desired.Digest, ConfigurationRejected, []string{"mode: unsupported"}))
	require.Equal(t, map[string]int32{"REJECTED": 1, "NOT_CONFIGURED": 1}, fleetStateBuckets(t, api, ctx, fleet))
	require.Equal(t, map[string]int32{"REJECTED": 1, "NOT_CONFIGURED": 1}, fleetStateBuckets(t, api, ctx, snap),
		"a snapshot freezes which devices, never their state")

	// A third revision: the rejection was of r2 and says nothing of r3.
	setConfigAttr(t, api, ctx, AttributeScopeShared, "mode", AttributeValueString, "eco")
	require.Equal(t, int64(3), readConfig(t, api, ctx).Desired.Revision)
	require.Equal(t, map[string]int32{"PENDING": 1, "NOT_CONFIGURED": 1}, fleetStateBuckets(t, api, ctx, fleet))

	// A snapshot member whose device is deleted is not counted; replacement hardware registered
	// under its token is another device and is not counted either.
	deleted, err := api.DeleteDevice(ctx, "bare")
	require.NoError(t, err)
	require.True(t, deleted)
	require.Equal(t, map[string]int32{"PENDING": 1}, fleetStateBuckets(t, api, ctx, snap))
	_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: "bare", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	require.Equal(t, map[string]int32{"PENDING": 1}, fleetStateBuckets(t, api, ctx, snap))
	header, err := api.FleetTargetSnapshotByToken(ctx, "snap")
	require.NoError(t, err)
	require.Equal(t, int32(2), header.DeviceCount, "the snapshot still holds both identities")
}

// ---------------------------------------------------------------------------------------------
// Targets: empty, refused, and another tenant's.
// ---------------------------------------------------------------------------------------------

// The negative control: a target with no devices is a summary of nothing, not an error.
func TestAnEmptyFleetStateTargetHasNoBuckets(t *testing.T) {
	api, ctx := newFleetStateTestApi(t)
	seedDeviceWithClimate(t, api, ctx, "elsewhere", "humid")
	_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "nobody", MemberType: "device"})
	require.NoError(t, err)
	seedPublishedDeviceGroup(t, api, ctx, "arid", `attr["climate"] == "arid"`)
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "none", GroupToken: "nobody"}, "tester")
	require.NoError(t, err)

	for name, target := range map[string]FleetStateTarget{
		"static group": {GroupToken: "nobody"}, "dynamic group": {GroupToken: "arid"}, "snapshot": {SnapshotToken: "none"}} {
		for _, dimension := range []FleetStateDimension{FleetDimensionConfigSync, FleetDimensionDeviceType} {
			got, err := api.FleetStateSummary(ctx, target, dimension, 0)
			require.NoError(t, err, name)
			require.NotNil(t, got.Buckets, name)
			require.Empty(t, got.Buckets, name)
			require.Zero(t, got.DeviceCount, name)
			require.Zero(t, got.OtherCount, name)
			require.False(t, got.TruncatedBuckets, name)
		}
	}
	// The dynamic group was read at its published version, and says so.
	got, err := api.FleetStateSummary(ctx, FleetStateTarget{GroupToken: "arid"}, FleetDimensionConfigSync, 0)
	require.NoError(t, err)
	require.True(t, got.GroupVersion.Valid)
	require.Equal(t, int32(1), got.GroupVersion.Int32)
}

func TestFleetStateSummaryRefusals(t *testing.T) {
	api, ctx := newFleetStateTestApi(t)
	seedAridGroup(t, api, ctx, 3)
	_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "static", MemberType: "device"})
	require.NoError(t, err)
	dynamic, selector := string(MembershipDynamic), `attr["climate"] == "humid"`
	_, err = api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "draft", MemberType: "device", MembershipMode: &dynamic, Selector: &selector})
	require.NoError(t, err)
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "tester")
	require.NoError(t, err)
	one, zero, nine := int32(1), int32(0), int32(9)

	for name, c := range map[string]struct {
		target  FleetStateTarget
		groupBy FleetStateDimension
		first   int
		code    string
	}{
		"no source":             {FleetStateTarget{}, FleetDimensionConfigSync, 0, FleetCodeInvalidRequest},
		"two sources":           {FleetStateTarget{SnapshotToken: "snap", GroupToken: "arid"}, FleetDimensionConfigSync, 0, FleetCodeInvalidRequest},
		"version on a snapshot": {FleetStateTarget{SnapshotToken: "snap", GroupVersion: &one}, FleetDimensionConfigSync, 0, FleetCodeInvalidRequest},
		"version zero":          {FleetStateTarget{GroupToken: "arid", GroupVersion: &zero}, FleetDimensionConfigSync, 0, FleetCodeInvalidRequest},
		"unknown dimension":     {FleetStateTarget{GroupToken: "arid"}, FleetStateDimension("FIRMWARE"), 0, FleetCodeInvalidRequest},
		"negative cap":          {FleetStateTarget{GroupToken: "arid"}, FleetDimensionConfigSync, -1, FleetCodeInvalidRequest},
		"cap too large":         {FleetStateTarget{GroupToken: "arid"}, FleetDimensionConfigSync, 201, FleetCodeInvalidRequest},
		"unknown snapshot":      {FleetStateTarget{SnapshotToken: "nope"}, FleetDimensionConfigSync, 0, FleetCodeSnapshotNotFound},
		"unknown group":         {FleetStateTarget{GroupToken: "nope"}, FleetDimensionConfigSync, 0, string(RejectGroupNotFound)},
		"unpublished group":     {FleetStateTarget{GroupToken: "draft"}, FleetDimensionConfigSync, 0, string(RejectGroupNotPublished)},
		"version on static":     {FleetStateTarget{GroupToken: "static", GroupVersion: &one}, FleetDimensionConfigSync, 0, string(RejectGroupNotVersioned)},
		"unknown version":       {FleetStateTarget{GroupToken: "arid", GroupVersion: &nine}, FleetDimensionConfigSync, 0, string(RejectGroupVersionNotFound)},
	} {
		_, err := api.FleetStateSummary(ctx, c.target, c.groupBy, c.first)
		require.Equal(t, c.code, fleetSnapshotCode(t, err), name)
	}

	// A group over the ceiling is refused whole, never counted up to the ceiling.
	api.fleetSnapshotLimits.ceiling = 2
	_, err = api.FleetStateSummary(ctx, FleetStateTarget{GroupToken: "arid"}, FleetDimensionConfigSync, 0)
	require.Equal(t, FleetCodeTargetTooLarge, fleetSnapshotCode(t, err))
	api.fleetSnapshotLimits.ceiling = 3
	got, err := api.FleetStateSummary(ctx, FleetStateTarget{GroupToken: "arid"}, FleetDimensionConfigSync, 0)
	require.NoError(t, err)
	require.Equal(t, int32(3), got.DeviceCount)
	api.fleetSnapshotLimits.ceiling = 0

	// An incomplete snapshot is not a set, so it has no summary.
	api.fleetSnapshotLimits.chunk = 1
	api.fleetSnapshotLimits.afterChunk = func(int) error { return fmt.Errorf("the walker died") }
	_, err = api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "half", GroupToken: "arid"}, "tester")
	require.Error(t, err)
	_, err = api.FleetStateSummary(ctx, FleetStateTarget{SnapshotToken: "half"}, FleetDimensionConfigSync, 0)
	require.Equal(t, FleetCodeSnapshotIncomplete, fleetSnapshotCode(t, err))

	// An expired snapshot reads as absent.
	now := time.Now().Add(FleetTargetSnapshotTTL + time.Minute)
	setFleetClock(t, &now)
	_, err = api.FleetStateSummary(ctx, FleetStateTarget{SnapshotToken: "snap"}, FleetDimensionConfigSync, 0)
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))
}

func TestAFleetStateSummaryBelongsToItsTenant(t *testing.T) {
	api, ctx := newFleetStateTestApi(t)
	seedAridGroup(t, api, ctx, 2)
	_, err := api.CreateFleetTargetSnapshot(ctx, &FleetTargetSnapshotRequest{Token: "snap", GroupToken: "arid"}, "tester")
	require.NoError(t, err)
	got, err := api.FleetStateSummary(ctx, FleetStateTarget{SnapshotToken: "snap"}, FleetDimensionDeviceType, 0)
	require.NoError(t, err)
	require.Equal(t, []FleetStateBucket{{Value: "sensor", Count: 2}}, got.Buckets)

	other := core.WithTenant(context.Background(), "globex")
	_, err = api.FleetStateSummary(other, FleetStateTarget{SnapshotToken: "snap"}, FleetDimensionConfigSync, 0)
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))
	_, err = api.FleetStateSummary(other, FleetStateTarget{GroupToken: "arid"}, FleetDimensionConfigSync, 0)
	require.Equal(t, string(RejectGroupNotFound), fleetSnapshotCode(t, err))
}
