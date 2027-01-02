// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/model/identity"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"

	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// relationshipSourceDevices returns the distinct device source ids of the tracked
// relationships matching cond — the devices whose cached relationship set turns
// stale once those edges change (ADR-044 F2). A read error is logged, not surfaced:
// eviction is best-effort, and a missed eviction is a bounded stale-cache window
// (the entry expires at its TTL and, for a delete, the sweep cleans any resulting
// orphan).
func (api *Api) relationshipSourceDevices(ctx context.Context, cond string, args ...interface{}) []uint {
	ids := make([]uint, 0)
	err := api.RDB.DB(ctx).Model(&EntityRelationship{}).
		Where("source_type = ?", string(entity.TypeDevice)).Where(cond, args...).
		Distinct().Pluck("source_id", &ids).Error
	if err != nil {
		log.Warn().Err(err).Msg("Unable to resolve relationship source devices for cache eviction")
	}
	return ids
}

// This file holds the registry delete API. Deletes are uniform across the device
// management entity families, so the shared mechanics live here rather than being
// copy-pasted across the per-area api_*.go files.
//
// Semantics (greenfield, pre-GA — see CLAUDE.md "decisive cutovers"):
//
//   - All deletes are HARD deletes (Unscoped). Registry entities are addressed by
//     a unique token; a soft delete would keep that token occupying the unique
//     index, so a deleted token could never be reused (the same footgun the iam
//     identity delete hit). Hard delete frees the token immediately.
//   - Tenant scoping still applies: the global gorm delete callback injects the
//     tenant predicate even under Unscoped (Unscoped only disables the soft-delete
//     scope), so a delete can never cross a tenant boundary.
//   - Referential integrity is fail-closed. An entity that is a relationship edge
//     endpoint (ADR-013) has its dangling edges cascade-removed in the same
//     transaction — this is the "unassign on delete" behavior, since an assignment
//     is itself an edge. An entity still referenced by a hard foreign key (a type
//     in use by its instances, a relationship type in use by edges) is refused
//     with ErrEntityInUse rather than orphaning the reference or surfacing a raw
//     database constraint error.
//
// Every Delete* returns whether a row was removed (false + nil error when the
// token names nothing, mirroring DeleteEntityAttribute).

// ErrEntityInUse is returned when a delete is refused because other rows still
// reference the entity. It carries REFERENCE_VIOLATION on the wire — the code a
// foreign-key violation gets when the database refuses the delete instead (after a
// concurrent change) — so a client sees one code for both.
var ErrEntityInUse = integrity.NewRefusal(integrity.ClassReference, "entity is still referenced and cannot be deleted")

// hardDeleteResolved is the final write after reference checks or cleanup.
// A token can already name another row. Even under a system context, restrict
// the write to the original tenant and ID. A miss must roll back any cleanup.
func hardDeleteResolved(db *gorm.DB, model any, id uint, tenant, token string) error {
	result := db.Unscoped().Where("id = ? AND tenant_id = ? AND token = ?", id, tenant, token).Delete(model)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errEntityGoneBeforeDelete
	}
	return nil
}

// A concurrent delete that won the race is an ordinary miss.
func typeDeleteResult(err error) (bool, error) {
	if errors.Is(err, errEntityGoneBeforeDelete) {
		return false, nil
	}
	return err == nil, err
}

// hardDeleteKeyedByToken keeps each removed row's key and label in the journal.
// Pin the live and historical rows together before any attempt takes locks.
func hardDeleteKeyedByToken[T any](ctx context.Context, api *Api, token string) (bool, error) {
	db := api.RDB.DB(ctx)
	var ids []uint
	if err := db.Unscoped().Model(new(T)).Where("token = ?", token).Pluck("id", &ids).Error; err != nil {
		return false, err
	}
	if len(ids) == 0 {
		return false, nil
	}
	deleted := false
	err := retryUnitWrite(ctx, false, func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			deleted = false
			rows, err := rdb.LoadByKeyBatches(ids, func(batch []uint) ([]T, error) {
				var rows []T
				err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("token = ? AND id IN ?", token, batch).Find(&rows).Error
				return rows, err
			})
			if err != nil {
				return err
			}
			for i := range rows {
				result := tx.Unscoped().Where("token = ?", token).Delete(&rows[i])
				if result.Error != nil {
					return result.Error
				}
				deleted = deleted || result.RowsAffected > 0
			}
			return nil
		})
	})
	if errors.Is(err, errDevicesBusy) {
		return false, rdb.NewStaleWriteError("definition")
	}
	if err != nil {
		return false, err
	}
	return deleted, nil
}

// errProfileRowsBusy refuses a device-profile delete whose dependent rows stayed held. Nothing
// was deleted; the delete can be retried.
var errProfileRowsBusy = rdb.NewStaleWriteError("device profile")

// deleteProfileChildrenByKey preserves one attributable journal row per child. The caller holds
// the profile, and a tenant purge takes the definitions before it, so a held child is never
// waited for.
func deleteProfileChildrenByKey[T any](tx *gorm.DB, profileID uint) error {
	var rows []T
	if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("device_profile_id = ?", profileID).Order("id").Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		if err := tx.Unscoped().Where("device_profile_id = ?", profileID).Delete(&rows[i]).Error; err != nil {
			return err
		}
	}
	return nil
}

// countReferencingOnTx is countReferencing on a transaction.
func countReferencingOnTx(tx *gorm.DB, refModel interface{}, column string, id uint) (int64, error) {
	var n int64
	err := tx.Unscoped().Model(refModel).Where(column+" = ?", id).Count(&n).Error
	return n, err
}

// countReferencing counts rows of refModel whose column equals id. The count is
// Unscoped so it includes soft-deleted children — matching what a database
// foreign key constraint sees — but remains tenant-scoped via the query callback.
func (api *Api) countReferencing(ctx context.Context, refModel interface{}, column string, id uint) (int64, error) {
	var n int64
	err := api.RDB.DB(ctx).Unscoped().Model(refModel).Where(column+" = ?", id).Count(&n).Error
	return n, err
}

// deleteEdgeEntity hard-deletes an edge-participating entity (one of the ADR-013
// entity-type registry types) by token, first removing every relationship edge in
// which it is the source or target so no dangling edge is left behind, and every
// EntityAttribute owned by it (ADR-012/044) so no attribute outlives its entity.
// An optional cascade removes further owned child rows (e.g. a device's
// credentials) in the same transaction, and names any further devices whose owners it
// moved (an access scope's members, for a group): their ownership facts are queued with
// those of the devices that tracked the entity, in ONE statement, as the transaction's
// last — never by the cascade itself, which would take outbox rows and then go on to
// take more (queueOwnershipOnTx). Returns false (no error) when the token names no
// entity. A caller that already resolved the entity passes its ID.
func deleteEdgeEntity[T any](api *Api, ctx context.Context, etype entity.Type, model *T,
	token string, id uint, cascade func(tx *gorm.DB, id uint) ([]uint, error)) (bool, error) {
	var err error
	if id == 0 {
		id, err = api.ResolveEntityToken(ctx, string(etype), token)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, err
		}
	}
	var trackingSources ownershipQueued
	var deletedTenant string
	deleteTx := func(tx *gorm.DB) error {
		var quotaLocked, diagnostics bool
		trackingSources = ownershipQueued{}
		// LOCK ORDER: creation holds the gateway before family/membership work.
		// Device deletion must therefore take that row before shared cleanup too:
		// otherwise Create holds G waiting F, an attribute writer holds F waiting
		// M(G), and Delete holds M(G) waiting G. Do not apply this to groups:
		// their family must precede their row, after edge/attribute cleanup (#2920).
		if etype == entity.TypeDevice {
			// SQLite also runs partial schemas. Service databases always
			// require the migrated bookkeeping tables, even while disabled.
			diagnostics = tx.Dialector.Name() == "postgres" || tx.Migrator().HasTable(&DiagnosticQuota{})
			if diagnostics {
				quotaLocked, err = lockDiagnosticDelete(tx, id)
				if err != nil {
					return err
				}
			}
			parent, err := lockPlacementParent(tx, id)
			if err != nil {
				return err
			}
			if err := lockDeviceAttributes(ctx, tx, id); err != nil {
				return err
			}
			if err := refuseDeleteOfGateway(tx, id); err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return errEntityGoneBeforeDelete
				}
				return err
			}
			if err := deleteDevicePlacement(tx, id, parent); err != nil {
				return err
			}
			// Prepare takes the same device row. Once it wins, leave the
			// device intact until both owners have acknowledged release.
			if api.Replacement != nil {
				if err := requireReleased(tx, id); err != nil {
					return err
				}
			}
		}
		// Fence even an empty group before the first edge scan. The tenant read
		// below rechecks existence without moving the family or row lock up.
		if etype == entity.TypeGroup {
			if err := lockRelationshipGroup(tx, id); err != nil {
				return err
			}
		}
		// The deletion fact names the entity's own tenant (entityTenantOnTx), read before the
		// row is gone.
		tenant, err := entityTenantOnTx(tx, model, id)
		if err != nil {
			return err
		}
		deletedTenant = tenant
		// Before the delete removes the relationship edges, capture the devices that
		// track this entity as a target — their cached tracked-relationship set turns
		// stale once the edge is gone (ADR-044 F2), and each may have lost an owner, so
		// its ownership fact is queued below, last in this transaction.
		sources, err := sourceDevicesOnTx(tx, "target_type = ? AND target_id = ?", string(etype), id)
		if err != nil {
			return err
		}
		if _, err := removeRelationshipsWithGenerationTx(tx,
			"(source_type = ? AND source_id = ?) OR (target_type = ? AND target_id = ?)",
			string(etype), id, string(etype), id); err != nil {
			return err
		}
		// Cascade the entity's attributes: they address their owner by
		// (entity_type, entity_id) with no DB foreign key, so nothing else removes
		// them (ADR-044 same-service RI gap).
		if err := api.deleteEntityAttributesOnTx(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context), etype, id); err != nil {
			return err
		}
		// Capture exactly the alarms removed by the cascade, including any raised
		// after earlier reads in this transaction, so every deleted open alarm clears.
		var alarms []*Alarm
		if err := tx.Clauses(clause.Returning{}).Unscoped().Where(
			"originator_type = ? AND originator_id = ?", string(etype), id).Delete(&alarms).Error; err != nil {
			return err
		}
		var device *Device
		if len(alarms) > 0 && etype == entity.TypeDevice {
			device = &Device{}
			if err := tx.Preload("DeviceType").First(device, id).Error; err != nil {
				return err
			}
		}
		// Cascade the entity's group memberships (ADR-062 S2): its membership rows address
		// it by (entity_type, entity_id) with no DB foreign key, mirroring the attribute
		// cascade, so a deleted member must not leave a dangling membership row.
		if err := api.purgeEntityMemberships(tx, string(etype), id); err != nil {
			return err
		}
		if cascade != nil {
			moved, err := cascade(tx, id)
			if err != nil {
				return err
			}
			sources = append(sources, moved...)
		}
		// 🔴 THE ROW IS LOCKED BEFORE THE DELETION IS STAMPED, and the stamp is taken only now.
		// Consumers order the deletion against other times this service stamps on the entity —
		// a device's roster fact (ExpectedSince) above all, which event-management reads, when it
		// is newer than the deletion, as proof the token was re-created. Stamped before the row
		// was held, a writer that changed the row in between (a disable, a re-type, a type
		// re-point) committed a time later than the deletion of an entity nobody re-created.
		// Held first, a concurrent writer either committed before the lock was granted, so before
		// the stamp, or waits for this delete and then finds no row.
		//
		// Devices already hold their row from the gateway check. Other entities keep
		// the late lock, especially groups: putting a group row ahead of its family
		// inverts access-scope switches and pointer moves. Taking its family before
		// edge cleanup instead closes the edge/attribute/family cycle fixed in #2920.
		target := tx.Unscoped().Select("id").Where("tenant_id = ? AND token = ?", tenant, token)
		if _, err := rdb.LockPinned[T](target, id, "UPDATE"); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errEntityGoneBeforeDelete
			}
			return fmt.Errorf("locking the entity being deleted: %w", err)
		}
		if etype == entity.TypeArea {
			if err := refuseBuildingAreaUse(tx, id); err != nil {
				return err
			}
		}
		deletedTime := api.deletionNow()
		if etype == entity.TypeDevice {
			if diagnostics {
				if err := eraseDeviceDiagnostics(tx, tenant, id, quotaLocked); err != nil {
					return err
				}
			}
			if err := api.recordDeviceTokenDeletion(tx, tenant, token, deletedTime); err != nil {
				return err
			}
		}
		var alarmEvents []*AlarmStateChangeEvent
		for _, alarm := range alarms {
			if alarm.State == "CLEARED" {
				continue
			}
			alarm.State = "CLEARED"
			event := newAlarmStateChangeEvent(alarm, AlarmEventCleared, "", deletedTime)
			event.ClearReason = AlarmClearReasonOriginatorDeleted
			if device != nil {
				describeAlarmDevice(event, device)
			}
			alarmEvents = append(alarmEvents, event)
		}
		if err := hardDeleteResolved(tx, model, id, tenant, token); err != nil {
			return err
		}
		// Commit the deletion fact with the delete; ownership queueing must stay last.
		if err := queueEntityDeletedOnTx(tx, tenant, etype, id, token, deletedTime, alarmEvents); err != nil {
			return err
		}
		trackingSources, err = queueOwnershipOnTx(tx, sources)
		return err
	}
	run := func() error { return api.runAttributeEntityTx(ctx, string(etype), "delete", deleteTx) }
	if etype == entity.TypeArea {
		// refuseBuildingAreaUse must see the drafts committed while this delete waited for the row.
		run = func() error {
			db := api.RDB.DB(ctx)
			return db.Transaction(deleteTx, readCommittedTx(db)...)
		}
	}
	switch etype {
	case entity.TypeDevice, entity.TypeArea, entity.TypeCustomer, entity.TypeGroup, entity.TypeAsset:
		// Retry below token resolution, keeping the original entity ID.
		err = retryUnitWrite(ctx, false, run)
	default:
		err = run()
	}
	if errors.Is(err, errEntityGoneBeforeDelete) {
		// A concurrent delete of the same entity committed first: this one deleted nothing.
		return false, nil
	}
	if etype != entity.TypeDevice && errors.Is(err, errDevicesBusy) {
		return false, rdb.NewStaleWriteError(string(etype))
	}
	if err != nil {
		return false, err
	}
	if etype == entity.TypeDevice {
		api.invalidateDeviceGeneration(deletedTenant, token)
	}
	// Drop the hot-path caches this delete invalidated so ingest stops resolving the
	// removed entity and re-creating its anchors within the cache TTL (ADR-044 F2).
	api.evictEntityDelete(ctx, etype, id, token, trackingSources)
	// Drop the deleted entity's own membership cache (ADR-062): its rows were purged in
	// the cascade above, so a stale positive stamp must not survive. A no-op for an entity
	// that was never a member.
	api.evictMemberships(ctx, string(etype), []uint{id})
	if etype == entity.TypeDevice && api.TokenQuarantine != nil {
		// The token is quarantined now. Read the retention window here, outside every lock, so a
		// create refused on this replica can name when the token is available without asking the
		// broker under its own locks.
		api.tokenWindow.get(ctx, api.TokenQuarantine, deletedTenant, true)
	}
	return true, nil
}

// deleteEntityAttributesOnTx acquires write locks in the same bytewise key order
// as configuration restore/copy, then scope and ID to break ties. An unordered
// multi-row DELETE can lock b before a while restore holds a and waits for b.
// Sort in Go so database collation cannot disagree with restore's sort.Strings.
// The initial read takes no row locks; each hard delete acquires just its own row.
func (api *Api) deleteEntityAttributesOnTx(tx *gorm.DB, route rdb.EvidencePlacement, etype entity.Type, id uint) error {
	var rows []EntityAttribute
	if err := tx.Unscoped().Where("entity_type = ? AND entity_id = ?", string(etype), id).Find(&rows).Error; err != nil {
		return err
	}
	if etype == entity.TypeDevice && slices.ContainsFunc(rows, func(row EntityAttribute) bool {
		return row.Scope == string(AttributeScopeShared)
	}) {
		if err := api.markAttributeCleanup(tx, route); err != nil {
			return err
		}
	}
	slices.SortFunc(rows, func(a, b EntityAttribute) int {
		return cmp.Or(strings.Compare(a.AttrKey, b.AttrKey), strings.Compare(a.Scope, b.Scope), cmp.Compare(a.ID, b.ID))
	})
	for i := range rows {
		if err := tx.Unscoped().Delete(&rows[i]).Error; err != nil {
			return err
		}
	}
	if etype == entity.TypeDevice {
		return tx.Where("device_id = ?", id).Delete(&AttributeGeneration{}).Error
	}
	return nil
}

// deleteParentType deletes a "type" parent by token, refusing with ErrEntityInUse
// while any child row references it. byToken/keyOf resolve the parent ID and tenant from
// the token; childModel + childFk identify the referencing instances.
func deleteParentType[T any](ctx context.Context, api *Api,
	byToken func(*Api, context.Context, []string) ([]*T, error),
	keyOf func(*T) (uint, string), token string,
	childModel interface{}, childFk string) (bool, error) {
	matches, err := byToken(api, ctx, []string{token})
	if err != nil {
		return false, err
	}
	if len(matches) == 0 {
		return false, nil
	}
	id, tenant := keyOf(matches[0])
	n, err := api.countReferencing(ctx, childModel, childFk, id)
	if err != nil {
		return false, err
	}
	if n > 0 {
		return false, fmt.Errorf("%w: %d row(s) reference %q", ErrEntityInUse, n, token)
	}
	return typeDeleteResult(hardDeleteResolved(api.RDB.DB(ctx), new(T), id, tenant, token))
}

// --- Devices (ADR-013) ---------------------------------------------------------

// DeleteDeviceType deletes a device type. Refused while any device references it.
// The metric/command/alarm definitions belong to the type's DeviceProfile now
// (ADR-045 slice b), which is independent (possibly shared), so deleting a type no
// longer touches them — the profile and its definitions survive.
//
// 🔴 THE COUNTS ARE TAKEN UNDER THE TYPE'S ROW LOCK, in the transaction that deletes it. A
// provisioning profile names its type in a column with no foreign key, so a count is the only
// thing that keeps a profile from outliving its type. A profile write holds the type FOR SHARE
// (lockDeviceTypeForReference) from its check to its commit, which this FOR NO KEY UPDATE waits
// out; each count is then a new READ COMMITTED statement and sees that profile. A profile write
// that comes second finds the type gone. Counted before the lock, a profile committed between
// the count and the delete would be left naming a type that no longer exists, and its
// registrations would fail PROVISIONING_MISCONFIGURED.
//
// The lock is NO KEY UPDATE, not UPDATE: it does not conflict with the KEY SHARE a foreign-key
// check takes, so a device or integration-scope insert (of this release or the previous one)
// never waits on it, and no such transaction can hold that lock and wait on this one. Those rows
// are kept by their foreign keys: the DELETE itself waits for them and is refused if one
// committed.
//
// Only once no pod of the previous release is left: a v1.18 profile write takes no lock, and a
// v1.18 delete counts before it locks, so either can still leave a profile naming a deleted
// type while both releases run (ACTIVATION_CONTRACT.md gives the query that finds one).
func (api *Api) DeleteDeviceType(ctx context.Context, token string) (bool, error) {
	db := api.RDB.DB(ctx)
	var target DeviceType
	if err := db.Select("id").Where("token = ?", token).Take(&target).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	deleted := false
	err := unitTransaction(db, func(tx *gorm.DB) error {
		deleted = false
		dt, err := rdb.LockPinned[DeviceType](tx, target.ID, "NO KEY UPDATE")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if dt.Token != token {
			return rdb.NewStaleWriteError("device type")
		}
		n, err := countReferencingOnTx(tx, &Device{}, "device_type_id", dt.ID)
		if err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w: %d device(s) reference device type %q", ErrEntityInUse, n, token)
		}
		// A provisioning profile stamps this type onto the devices it registers, so deleting the
		// type would leave it unable to register anything (PROVISIONING_MISCONFIGURED). The column
		// carries no foreign key, so this count, under the lock above, is the only guard.
		n, err = countReferencingOnTx(tx, &ProvisioningProfile{}, "device_type_id", dt.ID)
		if err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w: %d provisioning profile(s) reference device type %q", ErrEntityInUse, n, token)
		}
		// An inbound integration is scoped to device types: it resolves only devices of those
		// types, so deleting one would silently narrow what the integration can reach. The scope
		// row's foreign key to the type carries no cascade, so it is also the backstop for a
		// scoping that lands after this count.
		n, err = countReferencingOnTx(tx, &IntegrationDeviceType{}, "device_type_id", dt.ID)
		if err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w: %d integration(s) are scoped to device type %q", ErrEntityInUse, n, token)
		}
		result := tx.Unscoped().Where("id = ?", dt.ID).Delete(&DeviceType{})
		if result.Error != nil {
			return inUseOn(result.Error, fmt.Sprintf("device type %q is still referenced", token))
		}
		deleted = result.RowsAffected > 0
		return nil
	}, readCommittedTx(db)...)
	if errors.Is(err, errDevicesBusy) {
		return false, rdb.NewStaleWriteError("device type")
	}
	if err != nil {
		return false, err
	}
	return deleted, nil
}

// lockDeviceTypeForReference holds a device type FOR SHARE until the transaction ends, for a
// write that makes a row name the type in a column with no foreign key (a provisioning
// profile's). It conflicts with DeleteDeviceType's FOR NO KEY UPDATE, so it orders the write
// against a delete; it also holds off a type update for as long as the write runs, and it never
// conflicts with a foreign-key check. A type deleted, or deleted and created again under its
// token, since it was read is not found.
func lockDeviceTypeForReference(tx *gorm.DB, id uint, token string) error {
	return lockParentForReference[DeviceType](tx, id, "device type", token)
}

// lockDeviceProfileForReference is lockDeviceTypeForReference for a device profile, which a
// command, metric or detection-rule definition names with no foreign key. It conflicts with
// lockProfile's FOR NO KEY UPDATE, which DeleteDeviceProfile takes before it deletes the
// profile's definitions.
func lockDeviceProfileForReference(tx *gorm.DB, id uint, token string) error {
	return lockParentForReference[DeviceProfile](tx, id, "device profile", token)
}

// ErrDeviceProfileBusy is a profile delete that could not take its profile within
// profileDeleteLockWait because definition or type writes kept it held. Nothing was deleted;
// the delete can be retried.
var ErrDeviceProfileBusy = errors.New("the device profile is being written by other requests; nothing was deleted, retry the delete")

// profileDeleteLockWait bounds how long a profile delete waits for its profile row, in total.
const profileDeleteLockWait = "5s"

// lockProfileForDelete is lockProfile with a bounded wait. Writers that name the profile hold it
// FOR SHARE (lockDeviceProfileForReference), and PostgreSQL grants a new FOR SHARE on a row that
// is already share-locked without queueing it behind a waiting FOR NO KEY UPDATE. A steady stream
// of overlapping writers could therefore hold the delete off indefinitely. Past the bound the
// delete gives up with ErrDeviceProfileBusy, having written nothing, instead of waiting without
// end.
//
// The bound is statement_timeout, not lock_timeout: the lock statement waits on one holder at a
// time, and lock_timeout restarts with each, so under overlapping writers every single wait stays
// short while the statement never returns. Only statement_timeout is changed, transaction-locally,
// and it is restored once the lock is held, so the rest of the delete keeps the connection's own
// (an error rolls the transaction back, which ends the local setting too).
func lockProfileForDelete(tx *gorm.DB, id uint, token string) (*DeviceProfile, error) {
	if tx.Dialector.Name() != "postgres" {
		return lockProfile(tx, id)
	}
	var prior string
	if err := tx.Raw(`SELECT current_setting('statement_timeout')`).Scan(&prior).Error; err != nil {
		return nil, err
	}
	if err := tx.Exec(`SELECT set_config('statement_timeout', ?, true)`, profileDeleteLockWait).Error; err != nil {
		return nil, err
	}
	locked, err := lockProfile(tx, id)
	if err != nil {
		// A caller's own cancellation is also a canceled statement, so it is not busy. Anything
		// else that ends the wait while the caller is still there is reported busy: this bound, a
		// lock_timeout the connection carries, or a server-side cancel (pg_cancel_backend), which
		// PostgreSQL reports with the same SQLSTATE as the bound and deletes nothing either.
		if (rdb.IsStatementCanceled(err) || rdb.IsLockNotAvailable(err)) && tx.Statement.Context.Err() == nil {
			return nil, fmt.Errorf("device profile %q: %w", token, ErrDeviceProfileBusy)
		}
		return nil, err
	}
	if err := tx.Exec(`SELECT set_config('statement_timeout', ?, true)`, prior).Error; err != nil {
		return nil, err
	}
	return locked, nil
}

func lockParentForReference[T any](tx *gorm.DB, id uint, kind, token string) error {
	var held []T
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").Where("id = ?", id).Find(&held).Error; err != nil {
		return err
	}
	if len(held) == 0 {
		return fmt.Errorf("%s %q: %w", kind, token, gorm.ErrRecordNotFound)
	}
	return nil
}

// Refusals of a write that found its own row held while it held the parent the row names
// (lockHeldParentRow). Nothing was written; reread and retry.
var (
	errDeviceBusy            = rdb.NewStaleWriteError("device")
	errCommandDefinitionBusy = rdb.NewStaleWriteError("command definition")
	errMetricDefinitionBusy  = rdb.NewStaleWriteError("metric definition")
	errDetectionRuleBusy     = rdb.NewStaleWriteError("detection rule")
	errDeviceOfTypeBusy      = rdb.NewStaleWriteError("a device of this type")
)

// staleOnConflict reports a transaction PostgreSQL aborted for another one (a deadlock victim)
// as the retryable refusal stale: nothing was written, and the same call can succeed once the
// other writer is done. A type re-point locks profiles by id, while a tenant sweep can delete
// them in a different order. Older pods can also take locks in a different order during a
// rolling upgrade.
func staleOnConflict(err error, stale *rdb.StaleWriteError) error {
	if !rdb.IsTransactionConflict(err) {
		return err
	}
	log.Warn().Err(err).Msg("A write was aborted for a concurrent one and is refused as stale.")
	return stale
}

// lockHeldParentRow takes an existing row for a write that already holds a parent lock, and
// refuses with busy instead of waiting. The order parent then child is not every writer's: a
// tenant purge locks the devices and deletes the definitions first and their types and profiles
// after, so a write that waited for the child while it held the parent could close a cycle with
// it. Rolling back releases the parent, and the other writer goes on.
func lockHeldParentRow[T any](tx *gorm.DB, id uint, strength string, busy *rdb.StaleWriteError) error {
	var row T
	err := tx.Clauses(clause.Locking{Strength: strength, Options: "NOWAIT"}).Select("id").First(&row, id).Error
	if rdb.IsLockNotAvailable(err) {
		return busy
	}
	return err
}

// readCommittedTx opens a PostgreSQL transaction at READ COMMITTED whatever the database
// default, so a statement after a row lock sees what the lock waited for. Nested and
// other-dialect transactions keep theirs.
func readCommittedTx(db *gorm.DB) []*sql.TxOptions {
	return attributeActivationTx(db, true)
}

// DeleteDeviceProfile deletes an unprotected device profile (ADR-045). Consumed
// reviews and break-glass history survive; inactive policies, proposals and
// unconsumed reviews are removed. Protected profiles must lose protection first.
// Refused while any device
// type references it — a shared capability contract must not vanish out from under
// the types that adopt it (fail closed). Its owned metric (ADR-016), command
// (ADR-043), and detection-rule (ADR-051) definitions are cascade-removed — the cascade
// the device type used to own before the definitions moved onto the profile (slice b).
func (api *Api) DeleteDeviceProfile(ctx context.Context, token string) (bool, error) {
	matches, err := api.DeviceProfilesByToken(ctx, []string{token})
	if err != nil {
		return false, err
	}
	if len(matches) == 0 {
		return false, nil
	}
	dp := matches[0]
	var evictions []membershipEviction
	var changed bool
	db := api.RDB.DB(ctx)
	err = unitTransaction(db, func(tx *gorm.DB) error {
		locked, err := lockProfileForDelete(tx, dp.ID, token)
		if err != nil {
			return err
		}
		dp = locked
		// The deletes below have no NOWAIT form, and a purge can hold any of their rows while it
		// waits for this profile. The bound lasts to the end of the transaction.
		if _, err := boundUnitWaits(tx); err != nil {
			return err
		}
		if !api.skipReviewGuardForOldPodTest {
			if err = applyMaturedPolicyChange(tx, dp.ID, reviewNow()); err != nil {
				return err
			}
			view, err := reviewPolicyView(tx, dp.ID, reviewNow())
			if err != nil {
				return err
			}
			if view.Effective.Required {
				return reviewRefusal("PROFILE_PROTECTED", "a protected device profile cannot be deleted; remove its protection first")
			}
			if err = tx.Where("device_profile_id = ?", dp.ID).Delete(&AutomationReviewPolicyChange{}).Error; err != nil {
				return err
			}
			if err = tx.Where("device_profile_id = ?", dp.ID).Delete(&AutomationReviewPolicy{}).Error; err != nil {
				return err
			}
		}

		var references int64
		if err = tx.Model(&DeviceType{}).Where("profile_id = ?", dp.ID).Count(&references).Error; err != nil {
			return err
		}
		if references > 0 {
			return fmt.Errorf("%w: %d device type(s) reference device profile %q", ErrEntityInUse, references, token)
		}

		// Drop this profile's live scope references and GC any group@v whose last live
		// reference this profile held (ADR-062 S4): a desired-empty re-sync deregisters the
		// read-model for those group@versions, in the same transaction as the delete so no
		// orphan enrollment (or stale AnyScopedGroups gate) survives the profile.
		evictions, changed, err = api.syncProfileScopeRefsAndEnroll(ctx, tx, dp.ID, nil)
		if err != nil {
			return err
		}
		if err := deleteProfileChildrenByKey[MetricDefinition](tx, dp.ID); err != nil {
			return err
		}
		if err := deleteProfileChildrenByKey[CommandDefinition](tx, dp.ID); err != nil {
			return err
		}
		if err := deleteProfileChildrenByKey[DetectionRule](tx, dp.ID); err != nil {
			return err
		}
		// The profile's published version history (ADR-045 slice c) goes with it.
		if err := tx.Unscoped().Where("device_profile_id = ?", dp.ID).Delete(&DeviceProfileVersion{}).Error; err != nil {
			return err
		}
		reviews := tx.Where("device_profile_id = ?", dp.ID)
		if !api.skipReviewGuardForOldPodTest {
			reviews = reviews.Where("state <> ?", ReviewStateConsumed)
		}
		if err := reviews.Delete(&AutomationReview{}).Error; err != nil {
			return err
		}
		if err := tx.Where("device_profile_id = ?", dp.ID).Delete(&DeviceProfileActivation{}).Error; err != nil {
			return err
		}
		return tx.Unscoped().Delete(dp).Error
		// READ COMMITTED whatever the default: the definitions are deleted in statements after
		// lockProfile, and must see one a writer holding the profile FOR SHARE committed while
		// this waited (lockDeviceProfileForReference).
	}, readCommittedTx(db)...)
	if errors.Is(err, errDevicesBusy) {
		return false, errProfileRowsBusy
	}
	if err != nil {
		return false, mapAutomationReviewGuard(err)
	}
	api.fireScopingEvictions(ctx, evictions, changed)
	return true, nil
}

// DeleteDevice deletes a device, cascade-removing its credentials (ADR-014), its
// replacement journal (ADR-074) and every relationship edge it participates in (its
// assignments, ADR-013).
//
// 🔴 THE REPLACEMENT JOURNAL IS PART OF THE CASCADE, AND LEAVING IT OUT DID NOT LOOK
// LIKE A BUG. device_replacements carries a foreign key to devices, so without this
// a device that has ever been replaced could not be deleted at all: Postgres refuses
// the parent delete with a foreign-key violation, which reaches the caller as the
// neutral REFERENCE_VIOLATION sentence rather than as ErrEntityInUse's account of
// what refers to it — a device permanently undeletable for a reason the API cannot
// explain. (The boundary logs the constraint at WARN; the caller never sees it.)
//
// It went unnoticed because every fixture in this package ran sqlite with foreign
// keys OFF, where the same sequence passes. That is the "fixture more permissive than
// production" shape again; replacementTestApi now sets PRAGMA foreign_keys = ON so the
// harness sees what Postgres enforces.
//
// The journal goes WITH the device rather than holding it back. It is a record ABOUT
// this device — it names no other entity, and the tenant purge already erases it with
// the tenant — so there is nothing for it to outlive.
//
// The credentials it removes are evicted from the credential cache after the commit, by
// the tenant and device each row RETURNED, so a device with no credential evicts nothing.
func (api *Api) DeleteDevice(ctx context.Context, token string) (bool, error) {
	lock := api.replayDeviceLock.Load()
	if lock == nil {
		return api.deleteDevice(ctx, token)
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return false, core.ErrNoTenant
	}
	var deleted bool
	err := (*lock)(ctx, messaging.ReplayDeviceLock(tenant, token), func(locked context.Context) error {
		var err error
		deleted, err = api.deleteDevice(locked, token)
		return err
	})
	return deleted, err
}

func (api *Api) deleteDevice(ctx context.Context, token string) (bool, error) {
	var credentials []DeviceCredential
	// kickTenant is the tenant the device's row names, read inside the transaction: a system
	// context carries no tenant of its own, and the kick must name the one that owns the device.
	kickTenant := ""
	deleted, err := deleteEdgeEntity(api, ctx, entity.TypeDevice, &Device{}, token, 0,
		func(tx *gorm.DB, id uint) ([]uint, error) {
			// The gateway refusal and row lock precede shared cleanup in deleteEdgeEntity.
			credentials = credentials[:0]
			kickTenant = ""
			var pins []uint
			if err := tx.Unscoped().Model(&DeviceCredential{}).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
				Where("device_id = ?", id).Order("id").Pluck("id", &pins).Error; err != nil {
				return nil, err
			}
			if err := boundedUnitWrite(tx, func() error {
				return deleteCredentialsReturningOwners(tx.Unscoped().Where("device_id = ?", id), &credentials)
			}); err != nil {
				return nil, err
			}
			// The kick is recorded with the delete, in this transaction: the device row is about to
			// be gone, and a retry could not rediscover it. Cleared only by a confirmed kick.
			if api.SessionKicker != nil {
				var tenants []string
				if err := tx.Unscoped().Model(&Device{}).Where("id = ?", id).Pluck("tenant_id", &tenants).Error; err != nil {
					return nil, err
				}
				if len(tenants) == 1 && tenants[0] != "" {
					kickTenant = tenants[0]
					if api.TokenQuarantine == nil {
						if err := api.queueSessionKicksOnTx(tx, kickTenant, kickOriginDeviceDeleted, []string{token}); err != nil {
							return nil, err
						}
					}
				}
			}
			if err := clearESIMOnTx(tx, id); err != nil {
				return nil, err
			}
			if err := tx.Unscoped().Where("device_id = ?", id).Delete(&DeviceReplacement{}).Error; err != nil {
				return nil, err
			}
			// The device's aliases go with it, which frees them for another device at once.
			if err := deleteAliasesOnTx(tx, id); err != nil {
				return nil, err
			}
			// The configuration revisions and reported state are records ABOUT this
			// device; they go with it.
			if err := deleteDeviceConfigurationOnTx(tx, id); err != nil {
				return nil, err
			}
			// The line locks follow the device's owned-row cleanup, under K_dev.
			if !api.skipFleetErasureForOldPodTest {
				return nil, redactFleetDeviceOnTx(tx, id)
			}
			return nil, nil
		})
	if err == nil && deleted {
		api.evictCredentialOwners(ctx, credentials)
	}
	if err == nil {
		// The device is gone and so is every credential it held: end whatever sessions it still has.
		// Run whether or not THIS call deleted anything, so repeating a delete whose kick could not
		// be confirmed asks again instead of reporting success for a session that may live on.
		tenant := kickTenant
		for _, c := range credentials {
			if tenant == "" {
				tenant = c.TenantId
			}
		}
		if tenant == "" {
			tenant, _ = core.TenantFromContext(ctx)
		}
		tenants := []string{tenant}
		if tenant == "" && api.SessionKicker != nil && core.IsSystemContext(ctx) {
			// A system caller names no tenant and a repeated delete finds no device, so the tenants
			// that owe this device's kick are read from the debts themselves. Only a genuine system
			// context gets here; a tenant-facing call always carries its tenant, and a context with
			// neither is refused before this point.
			var perr error
			if tenants, perr = api.tenantsOwingKicks(ctx, func(db *gorm.DB) *gorm.DB {
				return db.Where("origin = ? AND device_token = ?", kickOriginDeviceDeleted, token)
			}); perr != nil {
				return deleted, fmt.Errorf("%w: could not read the pending session kicks: %v", ErrSessionsNotEnded, perr)
			}
			if len(tenants) > 1 {
				// A token alone does not name one tenant's device. Draining every owner would end
				// sessions in tenants this call was never about, so refuse and leave the debts to the
				// per-tenant background drain.
				return deleted, fmt.Errorf("%w: the token %q owes a kick in %d tenants; repeat the delete under one tenant",
					ErrSessionsNotEnded, token, len(tenants))
			}
		}
		for _, t := range tenants {
			if t == "" {
				continue
			}
			if api.TokenQuarantine != nil && api.SessionKicker != nil {
				if err := api.confirmFirstTokenSweep(ctx, t, token); err != nil {
					return deleted, err
				}
			}
			if kerr := api.drainSessionKicks(ctx, t, 0, func(db *gorm.DB) *gorm.DB {
				return db.Where("origin = ? AND device_token = ?", kickOriginDeviceDeleted, token)
			}); kerr != nil {
				return deleted, kerr
			}
		}
	}
	return deleted, inUseOn(err, fmt.Sprintf("device %q is still referenced", token))
}

// DeleteDeviceCredential deletes a single device credential by token (ADR-014), and after
// the commit evicts it from the credential cache under the device and tenant the deleted
// row names. Lock every affected device before its credentials.
func (api *Api) DeleteDeviceCredential(ctx context.Context, token string) (bool, error) {
	var credentials []DeviceCredential
	// The credentials the token names are resolved ONCE: a retry (a move committed while this
	// waited on the old owner) acts on the new owner of THOSE rows, never on a credential created
	// under the token since. The exact IDs are pinned, not an id bound: sequence order is not
	// commit order, so a lower id can become visible after this read.
	var pinnedIDs []uint
	if err := api.RDB.DB(ctx).Unscoped().Model(&DeviceCredential{}).Where("token = ?", token).
		Order("id").Pluck("id", &pinnedIDs).Error; err != nil {
		return false, err
	}
	if err := retryWithdrawal(ctx, func() error {
		return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			credentials = nil
			if len(pinnedIDs) == 0 {
				return nil
			}
			locked, err := lockWithdrawalByID(tx, pinnedIDs)
			if err != nil {
				return err
			}
			return boundedUnitWrite(tx, func() error {
				anchors := map[uint]struct{}{}
				for _, c := range locked {
					if c.TrustAnchorId != nil && CredentialType(c.CredentialType) == CredentialX509Certificate {
						anchors[*c.TrustAnchorId] = struct{}{}
					}
				}
				for _, id := range slices.Sorted(maps.Keys(anchors)) {
					// FOR SHARE, as a registration takes it: a revocation either committed before this (its
					// marker is visible below) or waits for this commit and then finds the credential gone, as
					// it would have before the marker existed.
					if err := identity.LockTrustAnchorShareByID(tx, id); err != nil {
						return err
					}
				}
				for _, c := range locked {
					if c.TrustAnchorId != nil && CredentialType(c.CredentialType) == CredentialX509Certificate {
						if err := api.widenOwedMarkersOnTx(tx, c.TenantId, *c.TrustAnchorId, c.ID); err != nil {
							return err
						}
						if err := invalidateDeletedX509Successors(tx, c, time.Now().UTC()); err != nil {
							return err
						}
					}
				}
				ids := make([]uint, 0, len(locked))
				for _, c := range locked {
					ids = append(ids, c.ID)
				}
				if err := rdb.ForEachKeyBatch(ids, func(batch []uint) error {
					var gone []DeviceCredential
					if err := deleteCredentialsReturningOwners(tx.Unscoped().Where("id IN ?", batch), &gone); err != nil {
						return err
					}
					credentials = append(credentials, gone...)
					return nil
				}); err != nil {
					return err
				}
				// The kick rows are written in ONE order across everything this call owes (tenant, device token,
				// anchor), so two system deletes that share devices take them in the same order.
				type owed struct {
					tenant, device string
					anchor         uint
				}
				var all []owed
				for _, c := range locked {
					if c.TrustAnchorId == nil || CredentialType(c.CredentialType) != CredentialX509Certificate {
						continue
					}
					var tokens []string
					if err := tx.Unscoped().Model(&Device{}).Where("tenant_id = ? AND id = ?", c.TenantId, c.DeviceId).
						Pluck("token", &tokens).Error; err != nil {
						return err
					}
					for _, t := range tokens {
						all = append(all, owed{c.TenantId, t, *c.TrustAnchorId})
					}
				}
				slices.SortFunc(all, func(a, b owed) int {
					return cmp.Or(strings.Compare(a.tenant, b.tenant), strings.Compare(a.device, b.device), cmp.Compare(a.anchor, b.anchor))
				})
				for _, o := range slices.Compact(all) {
					if err := api.queueOwedRevocationKicksOnTx(tx, o.tenant, o.anchor, []string{o.device}); err != nil {
						return err
					}
				}
				return nil
			})
		})
	}); err != nil {
		return false, err
	}
	api.evictCredentialOwners(ctx, credentials)
	if len(credentials) == 0 {
		return false, nil
	}
	// The credential is gone: end the sessions it opened. They are named by the owning
	// device(s) the DELETE returned, resolved to tokens because the broker knows tokens.
	var errs []error
	owners := map[string][]uint{}
	for _, c := range credentials {
		owners[c.TenantId] = append(owners[c.TenantId], c.DeviceId)
	}
	for tenant, ids := range owners {
		tokens, terr := api.deviceTokensOf(ctx, tenant, ids)
		if terr != nil {
			errs = append(errs, fmt.Errorf("%w: could not name the devices whose sessions to end: %v", ErrSessionsNotEnded, terr))
			continue
		}
		if kerr := api.endDeviceSessions(ctx, tenant, messaging.SessionKickCredentialDeleted, tokens...); kerr != nil {
			errs = append(errs, kerr)
		}
	}
	if len(errs) > 0 {
		return true, errors.Join(errs...)
	}
	return true, nil
}

// deleteCredentialsReturningOwners runs the hard delete scoped by db and fills rows with
// the tenant and device of every credential it removed (DELETE ... RETURNING).
func deleteCredentialsReturningOwners(db *gorm.DB, rows *[]DeviceCredential) error {
	return db.Clauses(clause.Returning{Columns: []clause.Column{{Name: "tenant_id"}, {Name: "device_id"}}}).
		Delete(rows).Error
}

// evictCredentialOwners evicts the cached credentials of each deleted row's device, under
// that row's tenant.
func (api *Api) evictCredentialOwners(ctx context.Context, rows []DeviceCredential) {
	for _, r := range rows {
		api.evictDeviceCredentials(ctx, r.TenantId, r.DeviceId)
	}
}

// --- Assets --------------------------------------------------------------------

// DeleteAssetType deletes an asset type. Refused while any asset references it.
//
// The type's published version history (ADR-072) goes WITH it, in the same
// transaction. asset_type_versions carries a foreign key to asset_types, so without
// this an asset type that has ever been published could not be deleted at all:
// Postgres refuses the parent delete with a foreign-key violation, which reaches the
// caller as the neutral REFERENCE_VIOLATION sentence rather than as ErrEntityInUse —
// the identical shape as the device-replacement journal, and invisible in a fixture
// running sqlite with foreign keys off. assetPropertyTestApi turns them on for exactly that reason.
//
// The versions do not hold the type back the way an asset does. A version is a
// record ABOUT this type, addressed only through it, so there is nothing for it to
// outlive; an ASSET is an independent entity that would be left describing a type
// that no longer exists, which is why that one is still a refusal.
func (api *Api) DeleteAssetType(ctx context.Context, token string) (bool, error) {
	matches, err := api.AssetTypesByToken(ctx, []string{token})
	if err != nil {
		return false, err
	}
	if len(matches) == 0 {
		return false, nil
	}
	at := matches[0]
	n, err := api.countReferencing(ctx, &Asset{}, "asset_type_id", at.ID)
	if err != nil {
		return false, err
	}
	if n > 0 {
		return false, fmt.Errorf("%w: %d asset(s) reference asset type %q", ErrEntityInUse, n, token)
	}
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := deleteAssetTypeVersions(tx, at.ID); err != nil {
			return err
		}
		return hardDeleteResolved(tx, &AssetType{}, at.ID, at.TenantId, token)
	})
	return typeDeleteResult(err)
}

// DeleteAsset deletes an asset and its relationship edges.
func (api *Api) DeleteAsset(ctx context.Context, token string) (bool, error) {
	return deleteEdgeEntity(api, ctx, entity.TypeAsset, &Asset{}, token, 0, nil)
}

// --- Areas ---------------------------------------------------------------------

// DeleteAreaType deletes an area type. Refused while any area references it.
func (api *Api) DeleteAreaType(ctx context.Context, token string) (bool, error) {
	return deleteParentType(ctx, api, (*Api).AreaTypesByToken,
		func(m *AreaType) (uint, string) { return m.ID, m.TenantId }, token, &Area{}, "area_type_id")
}

// DeleteArea deletes an area and its relationship edges.
func (api *Api) DeleteArea(ctx context.Context, token string) (bool, error) {
	return deleteEdgeEntity(api, ctx, entity.TypeArea, &Area{}, token, 0, nil)
}

// --- Customers -----------------------------------------------------------------

// DeleteCustomerType deletes a customer type. Refused while any customer references it.
func (api *Api) DeleteCustomerType(ctx context.Context, token string) (bool, error) {
	return deleteParentType(ctx, api, (*Api).CustomerTypesByToken,
		func(m *CustomerType) (uint, string) { return m.ID, m.TenantId }, token, &Customer{}, "customer_type_id")
}

// DeleteCustomer deletes a customer and its relationship edges, and retires its token: no
// other customer in the tenant may take it (see ErrCustomerTokenRetired).
func (api *Api) DeleteCustomer(ctx context.Context, token string) (bool, error) {
	return deleteEdgeEntity(api, ctx, entity.TypeCustomer, &Customer{}, token, 0,
		func(tx *gorm.DB, _ uint) ([]uint, error) { return nil, retireCustomerToken(tx, token) })
}

// --- Relationships (ADR-013) ---------------------------------------------------

// DeleteEntityRelationshipType deletes a relationship type. Refused while any edge
// still uses it.
func (api *Api) DeleteEntityRelationshipType(ctx context.Context, token string) (bool, error) {
	return deleteParentType(ctx, api, (*Api).EntityRelationshipTypesByToken,
		func(m *EntityRelationshipType) (uint, string) { return m.ID, m.TenantId }, token,
		&EntityRelationship{}, "relationship_type_id")
}

// RemoveEntityRelationship removes a single relationship edge by token. This is
// the explicit "unassign" operation — an assignment is a relationship edge
// (ADR-013), so removing the edge unassigns the source from the target.
func (api *Api) RemoveEntityRelationship(ctx context.Context, token string) (bool, error) {
	return api.RemoveEntityRelationships(ctx, []string{token})
}

// --- Metrics & provisioning ----------------------------------------------------

// DeleteMetricDefinition deletes a single metric definition by token (ADR-016).
func (api *Api) DeleteMetricDefinition(ctx context.Context, token string) (bool, error) {
	return hardDeleteKeyedByToken[MetricDefinition](ctx, api, token)
}

// DeleteCommandDefinition deletes a single command definition by token (ADR-043).
func (api *Api) DeleteCommandDefinition(ctx context.Context, token string) (bool, error) {
	return hardDeleteKeyedByToken[CommandDefinition](ctx, api, token)
}

// DeleteDetectionRule deletes a single detection rule by token (ADR-051 slice 4b). Deleting a
// DRAFT rule does not touch read-model enrollment (ADR-062 S4): enrollment follows the
// published active-version scope-ref set, reconciled at the next publish/rollback — a deleted
// draft simply drops out of the next snapshot. The published-reference row (if this rule was
// live) is GC'd when its profile's active version is re-synced, or on profile delete.
func (api *Api) DeleteDetectionRule(ctx context.Context, token string) (bool, error) {
	return hardDeleteKeyedByToken[DetectionRule](ctx, api, token)
}

// DeleteProvisioningProfile deletes a single provisioning profile by token (ADR-012), and
// refuses with ErrEntityInUse while any credential it issued still exists.
//
// The delete is a HARD delete, so a credential's provisioning_profile_id would otherwise dangle
// and the provenance would be gone: which profile registered a device, and what its revoke
// reaches. Revoked (disabled) and expired credentials count too. An operator removes them
// with ResetDeviceProvisioning or by deleting the device, after which the delete goes through.
// Earmarks do NOT block it: devices earmarked for the profile fall back to "no earmark" (the
// foreign key's ON DELETE SET NULL) and are refused by every other profile from then on.
//
// The count runs under the profile's row lock, the lock a registration takes first, so a
// registration cannot issue a credential between the count and the delete; the foreign key is
// the backstop for anything that still slips past (a 23503 is answered as ErrEntityInUse too).
func (api *Api) DeleteProvisioningProfile(ctx context.Context, token string) (bool, error) {
	deleted := false
	var profileID uint
	err := unitTransaction(api.RDB.DB(ctx), func(tx *gorm.DB) error {
		deleted = false
		var locked *ProvisioningProfile
		var err error
		if profileID == 0 {
			locked, err = lockProfileByToken(tx, token)
		} else {
			locked, err = rdb.LockPinned[ProvisioningProfile](tx, profileID, "UPDATE")
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		profileID = locked.ID
		// Unscoped, to count what the foreign key counts.
		var n int64
		if err := tx.Unscoped().Model(&DeviceCredential{}).
			Where("provisioning_profile_id = ?", locked.ID).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w: %d credential(s) were issued by provisioning profile %q; revoke the profile's devices first, then reset their provisioning or delete them",
				ErrEntityInUse, n, token)
		}
		// The delete's ON DELETE SET NULL updates every device earmarked for the profile, in
		// whatever order the cascade scans them. A unit writer locks devices in ascending id
		// order, so lock the earmarked devices here first, in that order (ORDER BY id: rows are
		// locked as the sorted scan returns them), at the unit lock strength, which the cascade's
		// non-key update then already holds.
		var earmarked []uint
		if err := tx.Unscoped().Model(&Device{}).Clauses(clause.Locking{Strength: unitLockStrength, Options: "NOWAIT"}).
			Where("expected_provisioning_profile_id = ?", locked.ID).Order("id").Pluck("id", &earmarked).Error; err != nil {
			return err
		}
		return boundedUnitWrite(tx, func() error {
			result := tx.Unscoped().Delete(locked)
			deleted = result.RowsAffected > 0
			return result.Error
		})
	})
	if err != nil {
		return false, inUseOn(err, fmt.Sprintf("provisioning profile %q still has credentials issued by it", token))
	}
	return deleted, nil
}
