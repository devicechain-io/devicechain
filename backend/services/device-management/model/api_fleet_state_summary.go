// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// This file is the fleet state summary: the devices of one target counted by one dimension.
//
// # The target
//
// A target is a fleet target snapshot (a frozen set) or a device group (walked now, by the rules
// a snapshot is walked by). Either way the devices that are COUNTED are the ones the caller can
// read at the moment of the call: the target decides which devices are asked about, and the
// caller's own scope decides which of those it is told about. A snapshot member whose device has
// since been deleted, or whose token now names replacement hardware, is not counted: the device
// the snapshot froze has no state any more.
//
// # CONFIG_SYNC
//
// A device's bucket is decided by comparing its CURRENT desired configuration, the newest
// revision minted for it, with what it last reported. The reported row alone cannot answer: it
// keeps saying "APPLIED revision 1" after revision 2 has been minted, and a summary built from it
// would call a device converged that has not been told of, or has not applied, what is now
// desired of it.
//
// # The bucket cap
//
// At most `first` buckets are returned, largest first. Every device of a value beyond the cap is
// summed into OtherCount and TruncatedBuckets is set: the counts always add up to DeviceCount.
//
// # Consistency
//
// The target is read in chunks, not under one database snapshot. Each device is counted once, in
// the state its chunk read it in.

// FleetStateDimension is what a fleet state summary counts devices by.
type FleetStateDimension string

const (
	// FleetDimensionConfigSync counts by how the device's reported configuration compares with
	// its current desired one.
	FleetDimensionConfigSync FleetStateDimension = "CONFIG_SYNC"
	// FleetDimensionDeviceType counts by the token of the device's type.
	FleetDimensionDeviceType FleetStateDimension = "DEVICE_TYPE"
)

// The CONFIG_SYNC buckets. Every device is in exactly one.
const (
	// FleetConfigInSync: the device reported APPLIED for the current desired revision, with its
	// digest.
	FleetConfigInSync = "IN_SYNC"
	// FleetConfigPending: a desired revision exists, the device has reported, and its report
	// does not settle the CURRENT revision: it is about an older revision (whatever it said of
	// that one), it says RECEIVED, or its digest is not the desired one.
	FleetConfigPending = "PENDING"
	// FleetConfigRejected: the device reported REJECTED for the current desired revision, with
	// its digest. A rejection of an older revision is PENDING, since it says nothing of this one.
	FleetConfigRejected = "REJECTED"
	// FleetConfigNeverReported: a desired revision exists and the device has never reported on
	// any revision.
	FleetConfigNeverReported = "NEVER_REPORTED"
	// FleetConfigNotConfigured: no configuration revision has ever been minted for the device,
	// so nothing is desired of it.
	FleetConfigNotConfigured = "NOT_CONFIGURED"
)

const (
	// DefaultFleetStateBuckets is the bucket cap when the caller names none.
	DefaultFleetStateBuckets = 50
	// MaxFleetStateBuckets is the largest bucket cap a caller may ask for.
	MaxFleetStateBuckets = 200

	// fleetStateChunk is how many devices one pass of the summary reads. The revision read binds
	// each id twice, which keeps a chunk far below the statement's parameter limit.
	fleetStateChunk = 5000
)

// FleetStateTarget names the devices to summarize: exactly one of a snapshot and a group.
type FleetStateTarget struct {
	// SnapshotToken is a complete, live fleet target snapshot.
	SnapshotToken string
	// GroupToken is a device group, walked now.
	GroupToken string
	// GroupVersion pins a dynamic group's published version; nil is the version in force now.
	// It is refused with a snapshot, whose version was fixed when it was made.
	GroupVersion *int32
}

// FleetStateBucket is one value of the dimension and the number of devices holding it.
type FleetStateBucket struct {
	Value string
	Count int32
}

// FleetStateSummary is the devices of a target counted by one dimension.
type FleetStateSummary struct {
	GroupBy FleetStateDimension
	// AsOf is the database's clock when the read began.
	AsOf time.Time
	// GroupVersion is the published version the devices were read from: the snapshot's, or the
	// one a group target was walked at. Not valid for a static group.
	GroupVersion sql.NullInt32
	// DeviceCount is the number of devices counted: the sum of every bucket and OtherCount.
	DeviceCount int32
	// Buckets are the largest values, by count descending and then by value.
	Buckets []FleetStateBucket
	// OtherCount is the number of devices whose value is beyond the bucket cap.
	OtherCount int32
	// TruncatedBuckets says values were left out of Buckets and summed into OtherCount.
	TruncatedBuckets bool
}

// ConfigSyncBucket decides a device's CONFIG_SYNC bucket from its current desired revision and
// its reported state, either of which may be nil.
//
// The desired revision is asked first, on purpose: with none there is nothing to be in or out of
// sync with, whatever a state row says. IN_SYNC is exactly "not pending" as IsPending decides it
// for one device, which TestConfigSyncAgreesWithIsPending holds.
func ConfigSyncBucket(desired *DeviceConfigurationRevision, reported *DeviceConfigurationState) string {
	if desired == nil {
		return FleetConfigNotConfigured
	}
	if reported == nil || !reported.ReportedStatus.Valid || !reported.ReportedRevision.Valid ||
		!reported.ReportedDigest.Valid {
		return FleetConfigNeverReported
	}
	if reported.ReportedRevision.Int64 != desired.Revision || reported.ReportedDigest.String != desired.Digest {
		return FleetConfigPending
	}
	switch ConfigurationStatus(reported.ReportedStatus.String) {
	case ConfigurationApplied:
		return FleetConfigInSync
	case ConfigurationRejected:
		return FleetConfigRejected
	default:
		return FleetConfigPending
	}
}

// capFleetStateBuckets orders the counted values (largest first, ties by value) and keeps at most
// first of them. Every count beyond the cap is summed into other, never dropped.
func capFleetStateBuckets(counts map[string]int64, first int) (buckets []FleetStateBucket, other int64, truncated bool) {
	buckets = make([]FleetStateBucket, 0, len(counts))
	for value, n := range counts {
		if n > 0 {
			buckets = append(buckets, FleetStateBucket{Value: value, Count: int32(n)})
		}
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].Count != buckets[j].Count {
			return buckets[i].Count > buckets[j].Count
		}
		return buckets[i].Value < buckets[j].Value
	})
	if len(buckets) <= first {
		return buckets, 0, false
	}
	for _, b := range buckets[first:] {
		other += int64(b.Count)
	}
	return buckets[:first], other, true
}

// fleetStateDevice is one device of a target that the caller can read.
type fleetStateDevice struct {
	ID           uint
	DeviceTypeId uint
}

func (api *Api) fleetStateChunkSize() int {
	if n := api.fleetSnapshotLimits.stateChunk; n > 0 {
		return n
	}
	return fleetStateChunk
}

// FleetStateSummary counts the devices of a target by one dimension, keeping at most first
// buckets (zero is the default cap).
//
// A refusal carries a stable code: INVALID_REQUEST for a target that names both or neither
// source, an unknown dimension or a cap out of range; the snapshot codes for a snapshot target
// (SNAPSHOT_NOT_FOUND, SNAPSHOT_INCOMPLETE); the group codes ResolveDeviceGroupTargets uses for a
// group target; TARGET_TOO_LARGE for a group over the snapshot ceiling. An empty target is not a
// refusal: it is a summary of no devices, with no buckets.
func (api *Api) FleetStateSummary(ctx context.Context, target FleetStateTarget, groupBy FleetStateDimension, first int) (*FleetStateSummary, error) {
	if first == 0 {
		first = DefaultFleetStateBuckets
	}
	if first < 1 || first > MaxFleetStateBuckets {
		return nil, fleetErr(FleetCodeInvalidRequest, "first must be 1-%d", MaxFleetStateBuckets)
	}
	if groupBy != FleetDimensionConfigSync && groupBy != FleetDimensionDeviceType {
		return nil, fleetErr(FleetCodeInvalidRequest, "groupBy %q is not a dimension this build counts by", groupBy)
	}
	snapshotToken, groupToken := strings.TrimSpace(target.SnapshotToken), strings.TrimSpace(target.GroupToken)
	if (snapshotToken == "") == (groupToken == "") {
		return nil, fleetErr(FleetCodeInvalidRequest, "the target names exactly one of snapshotToken and groupToken")
	}
	if snapshotToken != "" && target.GroupVersion != nil {
		return nil, fleetErr(FleetCodeInvalidRequest, "groupVersion applies to a group target; a snapshot's version was fixed when it was made")
	}
	if target.GroupVersion != nil && *target.GroupVersion < 1 {
		return nil, fleetErr(FleetCodeInvalidRequest, "groupVersion must be at least 1")
	}

	store := fleetSnapshotStoreContext(ctx)
	now, err := fleetDBNow(api.RDB.DB(store))
	if err != nil {
		return nil, err
	}
	summary := &FleetStateSummary{GroupBy: groupBy, AsOf: now}

	counts := map[string]int64{}
	byType := map[uint]int64{}
	visit := func(devices []fleetStateDevice) error {
		if len(devices) == 0 {
			return nil
		}
		summary.DeviceCount += int32(len(devices))
		if groupBy == FleetDimensionDeviceType {
			for _, d := range devices {
				byType[d.DeviceTypeId]++
			}
			return nil
		}
		return api.fleetConfigSyncCounts(store, devices, counts)
	}

	if snapshotToken != "" {
		summary.GroupVersion, err = api.fleetStateSnapshotDevices(ctx, snapshotToken, visit)
	} else {
		summary.GroupVersion, err = api.fleetStateGroupDevices(ctx, groupToken, target.GroupVersion, visit)
	}
	if err != nil {
		return nil, err
	}

	if groupBy == FleetDimensionDeviceType {
		if counts, err = api.fleetStateTypeTokens(ctx, byType); err != nil {
			return nil, err
		}
	}
	buckets, other, truncated := capFleetStateBuckets(counts, first)
	summary.Buckets, summary.OtherCount, summary.TruncatedBuckets = buckets, int32(other), truncated
	return summary, nil
}

// fleetStateSnapshotDevices hands visit the devices of a complete, live snapshot that the caller
// can read, a chunk at a time in ordinal order.
//
// The devices are read through the Device model joined to the members (see
// fleetSnapshotVisibleMembers), under the CALLER's context: the store applies the device's own
// scope rule, so a member limited to part of the tenant is counted only the devices it can read
// now. The header is read under the caller's context too, so a snapshot outside its scope is
// SNAPSHOT_NOT_FOUND. Expiry is checked again after the last chunk, as the member pages do: a
// summary of a set that expired while it was read is refused, never returned short.
func (api *Api) fleetStateSnapshotDevices(ctx context.Context, token string, visit func([]fleetStateDevice) error) (sql.NullInt32, error) {
	notFound := fleetErr(FleetCodeSnapshotNotFound, "no live target snapshot has token %q", token)
	snap, err := api.fleetSnapshotRow(ctx, token)
	if err != nil {
		return sql.NullInt32{}, err
	}
	if snap == nil {
		return sql.NullInt32{}, notFound
	}
	if expired, err := api.fleetSnapshotExpired(ctx, snap); err != nil {
		return sql.NullInt32{}, err
	} else if expired {
		return sql.NullInt32{}, notFound
	}
	if !snap.Complete() {
		return sql.NullInt32{}, fleetErr(FleetCodeSnapshotIncomplete,
			"target snapshot %q is still being walked (%d devices so far); create it again with the same token to finish the walk", token, snap.DeviceCount)
	}

	chunk := api.fleetStateChunkSize()
	after := int32(0)
	for {
		if err := ctx.Err(); err != nil {
			return sql.NullInt32{}, err
		}
		var rows []struct {
			ID           uint
			DeviceTypeId uint
			Ordinal      int32
		}
		if err := api.fleetSnapshotVisibleMembers(ctx, snap.ID).Where("m.ordinal > ?", after).
			Select("devices.id AS id", "devices.device_type_id AS device_type_id", "m.ordinal AS ordinal").
			Order("m.ordinal").Limit(chunk).Scan(&rows).Error; err != nil {
			return sql.NullInt32{}, err
		}
		devices := make([]fleetStateDevice, 0, len(rows))
		for _, r := range rows {
			devices = append(devices, fleetStateDevice{ID: r.ID, DeviceTypeId: r.DeviceTypeId})
		}
		if err := visit(devices); err != nil {
			return sql.NullInt32{}, err
		}
		if len(rows) < chunk {
			break
		}
		after = rows[len(rows)-1].Ordinal
	}
	if expired, err := api.fleetSnapshotExpired(ctx, snap); err != nil {
		return sql.NullInt32{}, err
	} else if expired {
		return sql.NullInt32{}, notFound
	}
	return snap.GroupVersion, nil
}

// fleetStateGroupDevices hands visit the devices of a device group that the caller can read, a
// chunk at a time, walking the group as a snapshot of it would be walked now.
//
// The group is named under the CALLER's context, so a member limited to part of the tenant
// reaches only a group its scope names. Its membership is then read without the scope, as the
// snapshot's walk reads it (see fleetSnapshotStoreContext): that is the group's membership, not
// the caller's view of it. 🔴 Each chunk's devices are therefore read AGAIN under the caller's
// context, through the Device model, before anything is counted; that second read is the caller's
// scope, and dropping it would count devices the caller cannot read.
//
// A group over the snapshot ceiling is refused with TARGET_TOO_LARGE, never counted in part.
func (api *Api) fleetStateGroupDevices(ctx context.Context, token string, pinned *int32, visit func([]fleetStateDevice) error) (sql.NullInt32, error) {
	group, err := fleetSnapshotGroup(api.RDB.DB(ctx), token)
	if err != nil {
		return sql.NullInt32{}, err
	}
	store := fleetSnapshotStoreContext(ctx)
	version, err := api.fleetSnapshotVersion(store, group, pinned)
	if err != nil {
		return sql.NullInt32{}, err
	}
	// The walk's position, in the shape the snapshot's page reader takes. Nothing is stored.
	walk := &FleetTargetSnapshot{GroupId: int64(group.ID), GroupToken: group.Token, GroupVersion: version}
	limits := api.fleetSnapshotLimit()
	limits.chunk = api.fleetStateChunkSize()
	ceiling := limits.ceiling
	walked := 0
	for {
		if err := ctx.Err(); err != nil {
			return sql.NullInt32{}, err
		}
		page, err := api.fleetSnapshotPage(store, api.RDB.DB(store), walk, limits)
		if err != nil {
			return sql.NullInt32{}, err
		}
		walked += len(page.members)
		if walked > ceiling {
			return sql.NullInt32{}, fleetErr(FleetCodeTargetTooLarge,
				"entity group %q resolves to more than %d devices; a fleet state summary is refused rather than counted in part", group.Token, ceiling)
		}
		if len(page.members) > 0 {
			ids := make([]uint, 0, len(page.members))
			for _, m := range page.members {
				ids = append(ids, m.Id)
			}
			var devices []fleetStateDevice
			if err := api.RDB.DB(ctx).Model(&Device{}).Where("id IN ?", ids).
				Select("id", "device_type_id").Find(&devices).Error; err != nil {
				return sql.NullInt32{}, err
			}
			if err := visit(devices); err != nil {
				return sql.NullInt32{}, err
			}
		}
		if page.exhausted {
			return version, nil
		}
		walk.WalkCursor = page.cursor
	}
}

// fleetConfigSyncCounts adds each device's CONFIG_SYNC bucket to counts.
//
// The devices were already filtered by the caller's scope, so the two configuration tables are
// read without it (ctx is the store context): neither declares a scope rule, and the store
// refuses a scoped read of them.
//
// The reported rows are read BEFORE the desired heads. A device that is minted a new revision
// between the two reads is then compared as "what it had reported, against what is desired now",
// which was true at the moment of the second read. The other order could pair an old head with a
// newer report, a state the device was never in.
func (api *Api) fleetConfigSyncCounts(ctx context.Context, devices []fleetStateDevice, counts map[string]int64) error {
	ids := make([]uint, 0, len(devices))
	for _, d := range devices {
		ids = append(ids, d.ID)
	}
	var states []DeviceConfigurationState
	if err := api.RDB.DB(ctx).Model(&DeviceConfigurationState{}).Where("device_id IN ?", ids).
		Select("device_id", "reported_revision", "reported_digest", "reported_status").Find(&states).Error; err != nil {
		return err
	}
	// The head of each device: its row with the highest revision.
	newest := api.RDB.DB(ctx).Model(&DeviceConfigurationRevision{}).Where("device_id IN ?", ids).
		Select("device_id, MAX(revision)").Group("device_id")
	var heads []DeviceConfigurationRevision
	if err := api.RDB.DB(ctx).Model(&DeviceConfigurationRevision{}).Where("device_id IN ?", ids).
		Where("(device_id, revision) IN (?)", newest).
		Select("device_id", "revision", "digest").Find(&heads).Error; err != nil {
		return err
	}
	reported := make(map[uint]*DeviceConfigurationState, len(states))
	for i := range states {
		reported[states[i].DeviceId] = &states[i]
	}
	desired := make(map[uint]*DeviceConfigurationRevision, len(heads))
	for i := range heads {
		desired[heads[i].DeviceId] = &heads[i]
	}
	for _, id := range ids {
		counts[ConfigSyncBucket(desired[id], reported[id])]++
	}
	return nil
}

// fleetStateTypeTokens turns counts by device type id into counts by device type token. A device
// type is catalogue data, readable by a member limited to part of the tenant, so it is read under
// the caller's context. A counted device whose type cannot be read is an error, never a bucket
// left out.
func (api *Api) fleetStateTypeTokens(ctx context.Context, byType map[uint]int64) (map[string]int64, error) {
	counts := make(map[string]int64, len(byType))
	if len(byType) == 0 {
		return counts, nil
	}
	ids := make([]uint, 0, len(byType))
	for id := range byType {
		ids = append(ids, id)
	}
	var types []DeviceType
	if err := api.RDB.DB(ctx).Model(&DeviceType{}).Where("id IN ?", ids).Select("id", "token").Find(&types).Error; err != nil {
		return nil, err
	}
	tokens := make(map[uint]string, len(types))
	for _, t := range types {
		tokens[t.ID] = t.Token
	}
	for id, n := range byType {
		token, ok := tokens[id]
		if !ok {
			return nil, fmt.Errorf("fleet state summary: device type %d of %d counted devices could not be read", id, n)
		}
		counts[token] += n
	}
	return counts, nil
}
