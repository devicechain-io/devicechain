// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This file is the fleet target snapshot: a frozen set of devices walked once from a device
// group and then read by everything that acts on or counts that set.
//
// # The walk
//
// The set is stored in chunks. Each chunk is ONE transaction that locks the header, reads the
// walk cursor and the member count from the locked row, reads the next page of the group by
// keyset on the device's row id, stores the page's members under the next ordinals and moves the
// cursor and the count. The transaction that stores a SHORT page, which is the end of the group,
// sets completed_at; nothing else does. So:
//
//   - a walk that dies between chunks leaves an incomplete snapshot whose stored members are a
//     correct prefix, and creating again with the same token continues from the stored cursor;
//   - two walkers of one snapshot (a retry racing the call it retries) take turns on the header
//     lock and each reads the cursor the other committed, so no device is stored twice or missed;
//   - an incomplete snapshot is never a target set: its members are refused to every reader.
//
// It is the group's membership AS WALKED, the contract a keyset walk gives (see
// ResolveDeviceGroupTargets): a device that is a member throughout is stored exactly once; one
// that joins behind the cursor or leaves ahead of it is not in the set.
//
// # The ceiling
//
// A group that resolves to more devices than the ceiling is REFUSED, never truncated: a set that
// silently stops at the ceiling would be acted on as though it were the group.
//
// # Expiry
//
// expires_at is set once and never moves later. Past it the snapshot reads as absent and a
// walker stops; the sweep then deletes the members in chunks and the header last, every chunk
// under the header's lock, so a member can never outlive its header.

const (
	// FleetTargetSnapshotTTL is how long a snapshot lives.
	FleetTargetSnapshotTTL = 24 * time.Hour
	// MaxFleetTargetSnapshotMembers is the most devices one snapshot may hold.
	MaxFleetTargetSnapshotMembers = 100_000
	// MaxLiveFleetTargetSnapshots is how many unexpired snapshots a tenant may hold. Creating one
	// needs only device:read and stores a row per member, so the number has to be bounded.
	MaxLiveFleetTargetSnapshots = 16
	// MaxFleetTargetMemberPage is the largest member page a reader may ask for.
	MaxFleetTargetMemberPage = 5000

	// fleetTargetSnapshotChunk is how many devices one walk transaction stores. Six bound
	// columns a row keeps a chunk far below the statement's parameter limit.
	fleetTargetSnapshotChunk = 2000
	// fleetTargetSnapshotPurgeChunk is how many members one purge transaction deletes.
	fleetTargetSnapshotPurgeChunk = 5000
	// fleetTargetSnapshotsPerSweep bounds one sweep pass.
	fleetTargetSnapshotsPerSweep = 20

	fleetTargetSnapshotSweepTimeout  = 45 * time.Second
	fleetTargetSnapshotSweepLockName = "device-management-fleet-target-snapshot-sweep"
)

const (
	// FleetCodeTargetTooLarge: the group resolves to more devices than a snapshot may hold.
	FleetCodeTargetTooLarge = "TARGET_TOO_LARGE"
	// FleetCodeSnapshotNotFound: no live snapshot has this token (never created, expired, or
	// outside the caller's scope).
	FleetCodeSnapshotNotFound = "SNAPSHOT_NOT_FOUND"
	// FleetCodeSnapshotIncomplete: the walk has not finished, so there is no target set to read.
	FleetCodeSnapshotIncomplete = "SNAPSHOT_INCOMPLETE"
	// FleetCodeSnapshotSourceGone: the group, or the version the snapshot was pinned to, was
	// deleted before the walk finished.
	FleetCodeSnapshotSourceGone = "SNAPSHOT_SOURCE_GONE"
)

// errFleetSnapshotTooLarge leaves the chunk transaction when the next page would pass the ceiling.
var errFleetSnapshotTooLarge = errors.New("fleet target snapshot: over the member ceiling")

// FleetTargetSnapshotRequest names what to freeze.
type FleetTargetSnapshotRequest struct {
	// Token identifies the snapshot. Empty asks the server to mint one. Creating again with the
	// same token and the same source returns the same snapshot, finishing its walk if an earlier
	// call died partway.
	Token string
	// GroupToken is the device group to walk. It is the only source this build has.
	GroupToken string
	// GroupVersion pins a dynamic group's published version; nil is the version in force now.
	GroupVersion *int32
}

// FleetTargetSnapshotView is a snapshot as one caller may see it.
type FleetTargetSnapshotView struct {
	Snapshot FleetTargetSnapshot
	// DeviceCount is the number of members the CALLER can read: every stored member for a
	// caller with the whole tenant, and the ones whose device it can see now for a member
	// limited to part of it.
	DeviceCount int32
}

// FleetTargetMemberPage is one keyset page of a snapshot's members, ascending by ordinal.
type FleetTargetMemberPage struct {
	Members []FleetTargetSnapshotMember
	// NextAfter is the ordinal to continue after; zero means the set is exhausted.
	NextAfter int32
}

// fleetSnapshotLimits are the walk's sizes. Production reads the constants; a test shrinks them
// to reach a ceiling or a chunk boundary without a hundred thousand rows.
type fleetSnapshotLimits struct {
	chunk, ceiling, live, purge int
	// afterChunk runs after each chunk commits, outside any transaction (tests only): returning
	// an error is a walker that died there.
	afterChunk func(stored int) error
	// afterSourceRead runs inside a chunk's transaction, after the source group row has been
	// read and before its members are (tests only): the window a concurrent group delete races.
	afterSourceRead func(tx *gorm.DB, stored int)
	// afterPurgeChunk runs after each purge chunk that left members behind commits (tests only).
	afterPurgeChunk func()
	// stateChunk is how many devices one pass of a fleet state summary reads (tests only; zero
	// is fleetStateChunk).
	stateChunk int
}

func (api *Api) fleetSnapshotLimit() fleetSnapshotLimits {
	l := api.fleetSnapshotLimits
	if l.chunk <= 0 {
		l.chunk = fleetTargetSnapshotChunk
	}
	if l.ceiling <= 0 {
		l.ceiling = MaxFleetTargetSnapshotMembers
	}
	if l.live <= 0 {
		l.live = MaxLiveFleetTargetSnapshots
	}
	if l.purge <= 0 {
		l.purge = fleetTargetSnapshotPurgeChunk
	}
	return l
}

func fleetSnapshotTenantKey(tenant string) int64 {
	return rdb.AdvisoryLockKey(tenant + "\x00fleet-target-snapshot\x00")
}

// deviceIncarnationOf is the incarnation of a device row. It is the row's id: a device deleted
// and registered again is a new row, and the ownership facts every other area keys on carry the
// same number (see ownershipFacts).
func deviceIncarnationOf(deviceId uint) int64 { return int64(deviceId) }

// fleetSnapshotStoreContext is the context the snapshot's own storage runs in for a caller
// limited to part of the tenant: the same tenant and identity, without the scope.
//
// The scope has already been applied to the one decision it governs, whether the caller may read
// the group it names (fleetSnapshotGroup runs under the caller's own context). The walk then
// reads the group's frozen membership rule and its member edges, which the store refuses to every
// scoped caller, and writes rows no scoped caller may write. What is stored is the group's
// membership, not the caller's view of it; every READ of it is filtered by the reader's scope
// as it is then.
func fleetSnapshotStoreContext(ctx context.Context) context.Context {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims.ScopeAnchors == nil {
		return ctx
	}
	unscoped := *claims
	unscoped.ScopeAnchors = nil
	return auth.WithClaims(ctx, &unscoped)
}

// fleetSnapshotGroup reads the group to walk under the CALLER's context, so a member limited to
// part of the tenant reaches only a group its scope names, and refuses a group that cannot be a
// device target set.
func (api *Api) fleetSnapshotGroup(ctx context.Context, token string) (*EntityGroup, error) {
	var group EntityGroup
	err := api.RDB.DB(ctx).Where("token = ?", token).First(&group).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fleetErr(string(RejectGroupNotFound), "entity group %q does not exist", token)
	}
	if err != nil {
		return nil, err
	}
	// The family check is a safety check: tokens are unique per table, so an asset group's
	// members would otherwise be read as device ids.
	if entity.Type(group.MemberType) != entity.TypeDevice {
		return nil, fleetErr(string(RejectGroupNotADeviceGroup),
			"entity group %q collects %s, not devices, so it cannot be a device target set", token, group.MemberType)
	}
	return &group, nil
}

// fleetSnapshotVersion decides which version of the group the walk reads, by the rules
// ResolveDeviceGroupTargets applies: a dynamic group is walked at a FROZEN published version
// (the pinned one, or the one in force now), never at its mutable draft; a static group has no
// versions, and naming one is refused rather than ignored.
func (api *Api) fleetSnapshotVersion(ctx context.Context, group *EntityGroup, pinned *int32) (sql.NullInt32, error) {
	if MembershipMode(group.MembershipMode) != MembershipDynamic {
		if pinned != nil {
			return sql.NullInt32{}, fleetErr(string(RejectGroupNotVersioned),
				"entity group %q is a static group and has no versions; omit the version", group.Token)
		}
		return sql.NullInt32{}, nil
	}
	wanted := pinned
	if wanted == nil {
		if !group.ActiveVersion.Valid {
			return sql.NullInt32{}, fleetErr(string(RejectGroupNotPublished),
				"entity group %q has never been published, so it has no frozen membership rule to walk; publish it and retry", group.Token)
		}
		active := group.ActiveVersion.Int32
		wanted = &active
	}
	var n int64
	if err := api.RDB.DB(ctx).Model(&EntityGroupVersion{}).
		Where("entity_group_id = ? AND version = ?", group.ID, *wanted).Count(&n).Error; err != nil {
		return sql.NullInt32{}, err
	}
	if n == 0 {
		return sql.NullInt32{}, fleetErr(string(RejectGroupVersionNotFound), "entity group %q has no version %d", group.Token, *wanted)
	}
	return sql.NullInt32{Int32: *wanted, Valid: true}, nil
}

func sameNullInt32(a, b sql.NullInt32) bool {
	return a.Valid == b.Valid && (!a.Valid || a.Int32 == b.Int32)
}

// CreateFleetTargetSnapshot freezes a device group's members and returns the snapshot once the
// whole walk has finished.
//
// It is idempotent on the token. The same token with the same source returns the same snapshot
// and writes nothing when it is complete, also after the group it was made from is deleted;
// when an earlier call died partway it continues that walk from the stored cursor, for which the
// group must still exist. The same token with another source is a CONFLICT.
//
// A refusal carries a stable code: the group codes ResolveDeviceGroupTargets uses,
// TARGET_TOO_LARGE for a group over the ceiling (nothing is kept), QUOTA_EXCEEDED for a tenant
// already holding its number of live snapshots.
func (api *Api) CreateFleetTargetSnapshot(ctx context.Context, req *FleetTargetSnapshotRequest, actor string) (*FleetTargetSnapshotView, error) {
	if req == nil {
		return nil, fleetErr(FleetCodeInvalidRequest, "a request is required")
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		token = uuid.NewString()
	}
	if err := core.ValidateToken(token); err != nil {
		return nil, fleetErr(FleetCodeInvalidRequest, "token: %v", err)
	}
	groupToken := strings.TrimSpace(req.GroupToken)
	if groupToken == "" {
		return nil, fleetErr(FleetCodeInvalidRequest, "groupToken is required: a device group is the only source a snapshot can be made from")
	}
	if req.GroupVersion != nil && *req.GroupVersion < 1 {
		return nil, fleetErr(FleetCodeInvalidRequest, "groupVersion must be at least 1")
	}
	requested := sql.NullInt32{}
	if req.GroupVersion != nil {
		requested = sql.NullInt32{Int32: *req.GroupVersion, Valid: true}
	}

	// A repeat of a create that already finished is answered from the snapshot alone, before
	// the group is looked up. The snapshot is frozen and outlives its source: a caller whose
	// first answer was lost must get the same snapshot back even if the group has been deleted
	// since. It is read under the CALLER's context, so a member limited to part of the tenant
	// is answered only about a snapshot it could read anyway.
	if done, err := api.completedFleetTargetSnapshot(ctx, token, groupToken, requested); err != nil || done != nil {
		return done, err
	}

	group, err := api.fleetSnapshotGroup(ctx, groupToken)
	if err != nil {
		return nil, err
	}
	store := fleetSnapshotStoreContext(ctx)
	version, err := api.fleetSnapshotVersion(store, group, req.GroupVersion)
	if err != nil {
		return nil, err
	}

	// A header left under this token by a snapshot that has since expired is cleared first, so
	// the token is usable again without waiting for the sweep.
	if stale, err := api.fleetSnapshotRow(store, token); err != nil {
		return nil, err
	} else if stale != nil {
		expired, err := api.fleetSnapshotExpired(store, stale)
		if err != nil {
			return nil, err
		}
		if expired {
			if err := api.purgeFleetTargetSnapshot(store, stale.ID); err != nil {
				return nil, err
			}
		}
	}

	var snap FleetTargetSnapshot
	err = api.RDB.DB(store).Transaction(func(tx *gorm.DB) error {
		// One creator at a time per tenant, so the count below is the count the insert joins.
		if err := fleetLock(tx, fleetSnapshotTenantKey(tenant), false); err != nil {
			return err
		}
		err := tx.Where("token = ?", token).First(&snap).Error
		if err == nil {
			if snap.GroupId != int64(group.ID) || !sameNullInt32(snap.RequestedVersion, requested) {
				return fleetErr(FleetCodeConflict, "snapshot token %q is already used by a different request", token)
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		var live int64
		if err := tx.Model(&FleetTargetSnapshot{}).Where("expires_at > ?", now).Count(&live).Error; err != nil {
			return err
		}
		if limit := api.fleetSnapshotLimit().live; live >= int64(limit) {
			return fleetErr(FleetCodeQuotaExceeded,
				"the tenant already holds %d live target snapshots; one expires %s after it is created", limit, FleetTargetSnapshotTTL)
		}
		snap = FleetTargetSnapshot{
			TenantId: tenant, Token: token,
			GroupId: int64(group.ID), GroupToken: group.Token,
			RequestedVersion: requested, GroupVersion: version,
			ScopeAnchors: rdb.Anchors{auth.AnchorKindGroup + ":" + group.Token},
			ExpiresAt:    now.Add(FleetTargetSnapshotTTL), CreatedBy: actor,
		}
		return tx.Create(&snap).Error
	})
	if err != nil {
		return nil, err
	}

	if err := api.walkFleetTargetSnapshot(store, snap.ID); err != nil {
		if !errors.Is(err, errFleetSnapshotTooLarge) {
			return nil, err
		}
		// Refused, never truncated: nothing of the walk is kept. Expiring the header first makes
		// the refusal hold even if the delete that follows does not finish; the sweep ends it.
		if err := api.expireFleetTargetSnapshot(store, snap.ID); err != nil {
			return nil, err
		}
		if err := api.purgeFleetTargetSnapshot(store, snap.ID); err != nil {
			return nil, err
		}
		return nil, fleetErr(FleetCodeTargetTooLarge,
			"entity group %q resolves to more than %d devices; a target snapshot is refused rather than truncated",
			group.Token, api.fleetSnapshotLimit().ceiling)
	}

	view, err := api.FleetTargetSnapshotByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if view == nil {
		return nil, fleetErr(FleetCodeSnapshotNotFound, "target snapshot %q expired before its walk finished", token)
	}
	return view, nil
}

// completedFleetTargetSnapshot answers a repeated create from a live, COMPLETE snapshot the
// caller can read: the snapshot when the request names the source it was made from, a CONFLICT
// when it names another, and nil when there is no such snapshot (none, expired, or still being
// walked, which the caller then continues and for which the source must still exist).
//
// The stored source is compared by the group's TOKEN and the version the first request pinned.
// A deleted group's token is retired, so the token names the same group for as long as the
// snapshot lives.
func (api *Api) completedFleetTargetSnapshot(ctx context.Context, token, groupToken string, requested sql.NullInt32) (*FleetTargetSnapshotView, error) {
	view, err := api.FleetTargetSnapshotByToken(ctx, token)
	if err != nil || view == nil || !view.Snapshot.Complete() {
		return nil, err
	}
	if view.Snapshot.GroupToken != groupToken || !sameNullInt32(view.Snapshot.RequestedVersion, requested) {
		return nil, fleetErr(FleetCodeConflict, "snapshot token %q is already used by a different request", token)
	}
	return view, nil
}

// walkFleetTargetSnapshot stores chunks until the walk is complete.
func (api *Api) walkFleetTargetSnapshot(ctx context.Context, snapshotId uint) error {
	limits := api.fleetSnapshotLimit()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		done, stored, err := api.fleetSnapshotChunk(ctx, snapshotId, limits)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if limits.afterChunk != nil {
			if err := limits.afterChunk(stored); err != nil {
				return err
			}
		}
	}
}

// fleetSnapshotChunk stores the next page of the walk in one transaction and reports whether the
// walk is now complete, and how many members the snapshot holds.
//
// 🔴 THE CURSOR AND THE COUNT ARE READ FROM THE LOCKED HEADER, INSIDE THIS TRANSACTION. Read
// before it, two walkers of one snapshot would both start from the same cursor: the second would
// store the page the first already stored, under ordinals that are taken.
func (api *Api) fleetSnapshotChunk(ctx context.Context, snapshotId uint, limits fleetSnapshotLimits) (done bool, stored int, err error) {
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		snap, err := fleetSnapshotLocked(tx, snapshotId)
		if err != nil {
			return err
		}
		if snap == nil {
			return fleetErr(FleetCodeSnapshotNotFound, "the target snapshot was deleted before its walk finished")
		}
		stored = int(snap.DeviceCount)
		if snap.Complete() {
			done = true
			return nil
		}
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		if !snap.ExpiresAt.After(now) {
			return fleetErr(FleetCodeSnapshotNotFound, "target snapshot %q expired before its walk finished", snap.Token)
		}

		page, err := api.fleetSnapshotPage(ctx, tx, snap, limits)
		if err != nil {
			return err
		}
		if stored+len(page.members) > limits.ceiling {
			return errFleetSnapshotTooLarge
		}
		rows := make([]FleetTargetSnapshotMember, 0, len(page.members))
		for i, m := range page.members {
			rows = append(rows, FleetTargetSnapshotMember{
				SnapshotId: int64(snap.ID), Ordinal: int32(stored + i + 1), TenantId: snap.TenantId,
				DeviceId: int64(m.Id), DeviceIncarnation: deviceIncarnationOf(m.Id), DeviceToken: m.Token,
			})
		}
		if len(rows) > 0 {
			if err := tx.Create(&rows).Error; err != nil {
				return err
			}
		}
		stored += len(rows)
		changes := map[string]any{"walk_cursor": page.cursor, "device_count": int32(stored)}
		// Complete only at the end of the group: the page that came back short.
		if page.exhausted {
			changes["completed_at"] = sql.NullTime{Time: now, Valid: true}
			done = true
		}
		return tx.Model(&FleetTargetSnapshot{}).Where("id = ?", snap.ID).Updates(changes).Error
	})
	if err != nil {
		return false, 0, err
	}
	return done, stored, nil
}

// fleetSnapshotLocked reads a header for update. PostgreSQL takes the row lock; the SQLite unit
// fixtures have one writer at a time.
func fleetSnapshotLocked(tx *gorm.DB, snapshotId uint) (*FleetTargetSnapshot, error) {
	q := tx
	if tx.Dialector.Name() == "postgres" {
		q = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var snap FleetTargetSnapshot
	err := q.Where("id = ?", snapshotId).First(&snap).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

// fleetSnapshotWalked is one page of the walk.
type fleetSnapshotWalked struct {
	members []EntityMember
	// cursor is the device row id the next page starts after.
	cursor int64
	// exhausted says the group has no row after cursor.
	exhausted bool
}

// fleetSnapshotPage reads the next page of the group after the snapshot's cursor, on tx.
//
// The group row is read again every chunk. A group deleted while it is being walked would
// otherwise end the walk early with a short page, and the snapshot would be marked complete
// holding part of a group that no longer exists.
//
// 🔴 THE GROUP ROW IS HELD (FOR KEY SHARE) UNTIL THE CHUNK COMMITS, not just read. Read without
// a lock, the check proved only that the group existed at that statement: a delete committing
// between it and the member read below took the member edges with it, the member read came back
// empty, and the empty page was taken for the end of the group, marking the stored prefix
// complete. Held, a group delete (which takes the row FOR UPDATE, after its edge cleanup) waits
// for this chunk, which reads the edges as they were before the delete; the next chunk then finds
// the group gone. A delete that holds the row first makes this read wait, and once it commits the
// read finds no row: SOURCE_GONE. KEY SHARE is the weakest mode a delete conflicts with: an UPDATE
// that leaves the row's key alone (FOR NO KEY UPDATE) does not wait on a walk.
//
// LOCK ORDER: snapshot header (fleetSnapshotLocked), then the group row, then the member inserts
// into this snapshot's own table. No path takes a group row and then a snapshot header, and a
// delete holds nothing this chunk waits for before it asks for the group row (its edge, attribute
// and family locks are rows and keys the walk only reads under MVCC, never locks), so the wait
// is one-way. SQLite has one writer at a time.
func (api *Api) fleetSnapshotPage(ctx context.Context, tx *gorm.DB, snap *FleetTargetSnapshot, limits fleetSnapshotLimits) (*fleetSnapshotWalked, error) {
	limit := limits.chunk
	var group EntityGroup
	read := tx
	if tx.Dialector.Name() == "postgres" {
		read = tx.Clauses(clause.Locking{Strength: "KEY SHARE"})
	}
	err := read.Where("id = ?", snap.GroupId).First(&group).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fleetErr(FleetCodeSnapshotSourceGone, "entity group %q was deleted before the snapshot's walk finished", snap.GroupToken)
	}
	if err != nil {
		return nil, err
	}
	if limits.afterSourceRead != nil {
		limits.afterSourceRead(tx, int(snap.DeviceCount))
	}
	walked := &fleetSnapshotWalked{cursor: snap.WalkCursor}

	if !snap.GroupVersion.Valid {
		// A static group: the distinct devices its member edges name, by keyset on the
		// device's row id. The identity is the device row's own (see staticGroupDevices).
		members, err := staticGroupDevices(tx, &group, uint64(snap.WalkCursor), limit)
		if err != nil {
			return nil, err
		}
		walked.members = members
		walked.exhausted = len(members) < limit
		if n := len(members); n > 0 {
			walked.cursor = int64(members[n-1].Id)
		}
		return walked, nil
	}

	// A dynamic group: the devices satisfying the FROZEN selector of the snapshot's version.
	var frozen EntityGroupVersion
	err = tx.Where("entity_group_id = ? AND version = ?", group.ID, snap.GroupVersion.Int32).First(&frozen).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fleetErr(FleetCodeSnapshotSourceGone, "version %d of entity group %q was deleted before the snapshot's walk finished",
			snap.GroupVersion.Int32, snap.GroupToken)
	}
	if err != nil {
		return nil, err
	}
	frag, args, table, err := api.lowerSelectorSource(ctx, frozen.MemberType, frozen.Selector)
	if err != nil {
		return nil, err
	}
	if err := tx.Model(&Device{}).Where(frag, args...).Where(table+".id > ?", snap.WalkCursor).
		Select(table+".id", table+".token").Order(table + ".id").Limit(limit).
		Find(&walked.members).Error; err != nil {
		return nil, err
	}
	walked.exhausted = len(walked.members) < limit
	if n := len(walked.members); n > 0 {
		walked.cursor = int64(walked.members[n-1].Id)
	}
	return walked, nil
}

// fleetSnapshotRow reads a header by token whatever its expiry, or nil.
func (api *Api) fleetSnapshotRow(ctx context.Context, token string) (*FleetTargetSnapshot, error) {
	var snap FleetTargetSnapshot
	err := api.RDB.DB(ctx).Where("token = ?", token).First(&snap).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

// fleetSnapshotExpired judges expiry on the database's clock, the clock the sweep deletes by.
//
// The clock is read without the caller's scope: it is a statement over no table, and the store
// refuses every already-written statement to a caller limited to part of the tenant, because it
// cannot add that caller's predicate to one.
func (api *Api) fleetSnapshotExpired(ctx context.Context, snap *FleetTargetSnapshot) (bool, error) {
	now, err := fleetDBNow(api.RDB.DB(fleetSnapshotStoreContext(ctx)))
	if err != nil {
		return false, err
	}
	return !snap.ExpiresAt.After(now), nil
}

// fleetSnapshotIsScoped reports whether the caller is limited to part of the tenant.
func fleetSnapshotIsScoped(ctx context.Context) bool {
	_, scoped := auth.ScopeFromContext(ctx)
	return scoped
}

// fleetSnapshotVisibleMembers is the member query of a caller limited to part of the tenant.
//
// It is a read of the DEVICE model joined to the members, not of the members: the store applies
// the device's own scope rule to it, so the caller gets exactly the members whose device it can
// see NOW, never the ones it could see when the snapshot was made. The join is on the device's
// row id, which is the stored incarnation, so replacement hardware registered under a member's
// token is a different row and is not returned; a member whose device is deleted is not returned
// either. A caller with the whole tenant reads the stored set itself (FleetTargetSnapshotMembers).
func (api *Api) fleetSnapshotVisibleMembers(ctx context.Context, snapshotId uint) *gorm.DB {
	return api.RDB.DB(ctx).Model(&Device{}).
		Joins("JOIN fleet_target_snapshot_members AS m ON m.device_id = devices.id AND m.tenant_id = devices.tenant_id").
		Where("m.snapshot_id = ?", snapshotId)
}

// FleetTargetSnapshotByToken returns the live snapshot with this token as the caller may see it,
// or nil: never created, expired, or (for a member limited to part of the tenant) walked from a
// group its scope does not name.
func (api *Api) FleetTargetSnapshotByToken(ctx context.Context, token string) (*FleetTargetSnapshotView, error) {
	snap, err := api.fleetSnapshotRow(ctx, token)
	if err != nil || snap == nil {
		return nil, err
	}
	expired, err := api.fleetSnapshotExpired(ctx, snap)
	if err != nil || expired {
		return nil, err
	}
	view := &FleetTargetSnapshotView{Snapshot: *snap, DeviceCount: snap.DeviceCount}
	if fleetSnapshotIsScoped(ctx) {
		var visible int64
		if err := api.fleetSnapshotVisibleMembers(ctx, snap.ID).Count(&visible).Error; err != nil {
			return nil, err
		}
		view.DeviceCount = int32(visible)
	}
	return view, nil
}

// ParseFleetTargetMemberCursor reads a member page cursor: the ordinal to continue after, as the
// decimal text a previous page returned. Empty is the start.
func ParseFleetTargetMemberCursor(after string) (int32, error) {
	if after == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(after, 10, 32)
	if err != nil || n < 0 {
		return 0, fleetErr(FleetCodeInvalidRequest, "after is not a cursor a member page returned")
	}
	return int32(n), nil
}

// FleetTargetSnapshotMembers returns one keyset page of a COMPLETE snapshot's members after an
// ordinal, at most first of them.
//
// An incomplete snapshot is refused (SNAPSHOT_INCOMPLETE), never paged: its stored members are a
// prefix of the group, and a reader handed a prefix has no way to know it is one. A snapshot that
// expires while it is being read is SNAPSHOT_NOT_FOUND, never a short page: expiry is checked
// again AFTER the members are read, and the sweep deletes nothing before expiry, so a page that
// passes the second check was read from the whole set.
func (api *Api) FleetTargetSnapshotMembers(ctx context.Context, token string, after int32, first int) (*FleetTargetMemberPage, error) {
	if first < 1 || first > MaxFleetTargetMemberPage {
		return nil, fleetErr(FleetCodeInvalidRequest, "first must be 1-%d", MaxFleetTargetMemberPage)
	}
	if after < 0 {
		return nil, fleetErr(FleetCodeInvalidRequest, "after is not a cursor a member page returned")
	}
	notFound := fleetErr(FleetCodeSnapshotNotFound, "no live target snapshot has token %q", token)
	snap, err := api.fleetSnapshotRow(ctx, token)
	if err != nil {
		return nil, err
	}
	if snap == nil {
		return nil, notFound
	}
	if expired, err := api.fleetSnapshotExpired(ctx, snap); err != nil {
		return nil, err
	} else if expired {
		return nil, notFound
	}
	if !snap.Complete() {
		return nil, fleetErr(FleetCodeSnapshotIncomplete,
			"target snapshot %q is still being walked (%d devices so far); create it again with the same token to finish the walk", token, snap.DeviceCount)
	}

	page := &FleetTargetMemberPage{Members: make([]FleetTargetSnapshotMember, 0, first)}
	scoped := fleetSnapshotIsScoped(ctx)
	if scoped {
		err = api.fleetSnapshotVisibleMembers(ctx, snap.ID).Where("m.ordinal > ?", after).
			Select("m.snapshot_id", "m.ordinal", "m.tenant_id", "m.device_id", "m.device_incarnation", "m.device_token").
			Order("m.ordinal").Limit(first).Scan(&page.Members).Error
	} else {
		err = api.RDB.DB(ctx).Where("snapshot_id = ? AND ordinal > ?", snap.ID, after).
			Order("ordinal").Limit(first).Find(&page.Members).Error
	}
	if err != nil {
		return nil, err
	}
	if expired, err := api.fleetSnapshotExpired(ctx, snap); err != nil {
		return nil, err
	} else if expired {
		return nil, notFound
	}

	if n := len(page.Members); n > 0 {
		last := page.Members[n-1].Ordinal
		switch {
		case scoped:
			// The caller's members are sparse in the ordinals, so only a full page says more
			// may follow.
			if n == first {
				page.NextAfter = last
			}
		case last < snap.DeviceCount:
			page.NextAfter = last
		}
	}
	return page, nil
}

// expireFleetTargetSnapshot makes a snapshot expire now. Expiry only ever moves earlier.
func (api *Api) expireFleetTargetSnapshot(ctx context.Context, snapshotId uint) error {
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		snap, err := fleetSnapshotLocked(tx, snapshotId)
		if err != nil || snap == nil {
			return err
		}
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		if !snap.ExpiresAt.After(now) {
			return nil
		}
		return tx.Model(&FleetTargetSnapshot{}).Where("id = ?", snap.ID).Update("expires_at", now).Error
	})
}

// purgeFleetTargetSnapshot deletes an EXPIRED snapshot: its members from the highest ordinal
// down, a chunk a transaction, and the header in the transaction that finds none left. A live
// snapshot is left alone.
//
// Every chunk holds the header's lock, which is the lock a walker stores members under, and a
// walker stores nothing once the header has expired. So no member can be stored behind the purge,
// and the header is never deleted while a member of it exists.
func (api *Api) purgeFleetTargetSnapshot(ctx context.Context, snapshotId uint) error {
	limits := api.fleetSnapshotLimit()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		gone := false
		err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			snap, err := fleetSnapshotLocked(tx, snapshotId)
			if err != nil {
				return err
			}
			if snap == nil {
				gone = true
				return nil
			}
			now, err := fleetDBNow(tx)
			if err != nil {
				return err
			}
			if snap.ExpiresAt.After(now) {
				gone = true // live: not this function's to delete
				return nil
			}
			keep := int(snap.DeviceCount) - limits.purge
			if keep > 0 {
				if err := tx.Where("snapshot_id = ? AND ordinal > ?", snap.ID, keep).
					Delete(&FleetTargetSnapshotMember{}).Error; err != nil {
					return err
				}
				return tx.Model(&FleetTargetSnapshot{}).Where("id = ?", snap.ID).Update("device_count", int32(keep)).Error
			}
			if err := tx.Where("snapshot_id = ?", snap.ID).Delete(&FleetTargetSnapshotMember{}).Error; err != nil {
				return err
			}
			gone = true
			return tx.Where("id = ?", snap.ID).Delete(&FleetTargetSnapshot{}).Error
		})
		if err != nil {
			return err
		}
		if gone {
			return nil
		}
		if limits.afterPurgeChunk != nil {
			limits.afterPurgeChunk()
		}
	}
}

// fleetSnapshotDue is one expired snapshot the sweep found.
type fleetSnapshotDue struct {
	ID       uint
	TenantId string
}

// fleetSnapshotsDue discovers at most twenty expired snapshots across every tenant, oldest expiry
// first. Only each header's id and tenant cross scopes; no member row is read.
func (api *Api) fleetSnapshotsDue(ctx context.Context) ([]fleetSnapshotDue, error) {
	system := core.WithSystemContext(ctx)
	now, err := fleetDBNow(api.RDB.DB(system))
	if err != nil {
		return nil, err
	}
	var due []fleetSnapshotDue
	err = api.RDB.DB(system).Model(&FleetTargetSnapshot{}).Where("expires_at <= ?", now).
		Order("expires_at").Order("id").Limit(fleetTargetSnapshotsPerSweep).Find(&due).Error
	return due, err
}

// SweepExpiredFleetTargetSnapshots deletes at most twenty expired snapshots, oldest expiry first.
// Like the outbox sweeps it runs on one replica at a time through the shared nonblocking
// singleton; overlapping passes would be safe anyway, because every delete is under the header's
// lock. Discovery crosses tenants and reads only ids; each delete runs under its own tenant.
func (api *Api) SweepExpiredFleetTargetSnapshots(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, fleetTargetSnapshotSweepTimeout)
	defer cancel()
	pass := func() error {
		due, err := api.fleetSnapshotsDue(ctx)
		if err != nil {
			return err
		}
		failed := 0
		var lastErr error
		for _, d := range due {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := api.purgeFleetTargetSnapshot(core.WithTenant(ctx, d.TenantId), d.ID); err != nil {
				failed++
				lastErr = err
			}
		}
		return core.PassResult(len(due), failed, lastErr)
	}
	if api.RDB.Database.Dialector.Name() != "postgres" {
		return pass() // SQLite exercises the bounded pass; advisory locks are PostgreSQL-only.
	}
	return api.RDB.SingletonPass(ctx, fleetTargetSnapshotSweepLockName, pass)
}
