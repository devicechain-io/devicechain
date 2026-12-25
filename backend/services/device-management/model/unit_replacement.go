// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReplacementBoundary is deliberately unwired until closure and rollout
// qualification ship. ClearMQTT checks the
// outgoing unit on the brokers, using the supplied fence check before each
// kick. Exchanges and both drains run outside DM transactions.
//
// While it is nil, a slow, locked or missing unit_replacements must not affect
// a connect with an existing credential or a service start. (Adopting a device
// and renewing its certificate read the table either way.)
//
// Owed before any build wires it:
//   - Both owners close admission, commands are reissued, and rollout
//     supplies authoritative installation and historical writer evidence.
//   - Command writes take the authoritative generation in their transaction,
//     and replacements recorded before closure existed are reconciled.
//   - Rollout qualification excludes overlapping pods that have no boundary.
//   - A build without the boundary refuses to start once any tenant has a
//     qualified operation (unit_replacements.generation set): its connects and
//     moves would ignore that unit. The refusal must already be in every
//     build that could run after the first qualified operation. It is not
//     checked today, because nothing can qualify one and the read would make
//     startup depend on this table.
type ReplacementBoundary interface {
	ReplacementOwners
	ClearMQTT(context.Context, unitswap.Binding, string, func(context.Context) error) error
}

type ReplacementOwners interface {
	// RouteProof must pin local rollout/owner evidence for this tenant incarnation
	// and locked device through tx. Never call another service under these locks.
	RouteProof(*gorm.DB, *Device) (ReplacementProof, error)
	Exchange(context.Context, string, unitswap.Binding, uint) (unitswap.Receipt, error)
	// Admit runs before anything is prepared or closed. It returns the claims
	// activation that Drain and Qualify must find unchanged, zero for a tenant that
	// does not enforce claims.
	Admit(*gorm.DB) (control.PolicyStamp, error)
	// Drain refuses while an earlier command send to the outgoing unit, named by its
	// device token, has not ended. It returns the firmware publications that have not.
	Drain(context.Context, unitswap.Binding, string, control.PolicyStamp) ([]unitswap.OpenUpdate, error)
	// Qualify reads the activation again inside the swap and pins it through commit.
	Qualify(*gorm.DB, unitswap.Binding, control.PolicyStamp) error
}

// UnitReplacement doubles as the outbox. NULL generation requests closure,
// a committed generation requests release. Each missing receipt is retryable.
// Never persist the incoming credential material in this record.
type UnitReplacement struct {
	TenantId                          string `gorm:"primaryKey;uniqueIndex:uix_unit_expected"`
	Operation                         string `gorm:"primaryKey"`
	NextGeneration                    uint
	TenantEpoch                       *time.Time
	DeviceID                          uint `gorm:"uniqueIndex:uix_unit_expected"`
	Expected                          uint `gorm:"uniqueIndex:uix_unit_expected"`
	Actor                             string
	PreparedAt                        time.Time
	CommandsClosed, UpdatesClosed     *time.Time
	QualifiedXid                      *string
	Generation                        *uint
	CommandsReleased, UpdatesReleased *time.Time
	// activation is what Admit returned for this attempt. A resume reads its own.
	activation control.PolicyStamp
	// notice is what an operator must read before confirming, for a tenant that does not enforce claims.
	notice string
}

// AuditLabel names the device and operation in the audit journal.
func (op UnitReplacement) AuditLabel() string {
	return fmt.Sprintf("device #%d replacement %s", op.DeviceID, op.Operation)
}

func (op UnitReplacement) binding() unitswap.Binding {
	b := unitswap.Binding{Tenant: op.TenantId, DeviceID: op.DeviceID, Expected: op.Expected, Next: op.NextGeneration, Operation: op.Operation}
	if op.TenantEpoch != nil {
		b.Incarnation = rdb.TenantIncarnation{Known: true, Epoch: *op.TenantEpoch}
	}
	return b
}

// Read the ID and generation in ONE statement, before any preload, proof
// verification, or lock wait. Never resolve a token again on a retry.
type unitDevice struct {
	Device
	UnitGeneration uint
	UnitSince      *time.Time `gorm:"->"`
}

type unitCredential struct {
	DeviceCredential
	UnitGeneration uint
}

// Historical replacements did not close admission. Keep their operator
// semantics until reconciliation. After a qualified swap, only credentials
// proven to belong to this generation may acquire authority.
func requireCurrentCredential(tx *gorm.DB, c *DeviceCredential, generation uint) error {
	if currentCredential(c, generation) {
		return nil
	}
	return refuseQualifiedUnit(tx, c.DeviceId, generation)
}

func currentCredential(c *DeviceCredential, generation uint) bool {
	return !c.PriorUnit && c.ReplacementGeneration != nil && *c.ReplacementGeneration == generation
}

// Called with the owner locked and generation rechecked after the wait.
// Generation zero is the original unit, never a journal entry.
func refuseQualifiedUnit(tx *gorm.DB, deviceID, generation uint) error {
	if generation == 0 {
		return nil
	}
	qualified, err := hasQualifiedUnit(tx, deviceID, generation)
	if err != nil {
		return err
	}
	if qualified {
		return unitswap.ErrBlocked
	}
	return nil
}

func hasQualifiedUnit(tx *gorm.DB, deviceID, generation uint) (bool, error) {
	var governed int64
	err := tx.Model(&UnitReplacement{}).Where("device_id = ? AND generation = ?", deviceID, generation).Count(&governed).Error
	return governed != 0, err
}

// ConnectUnit is the transient admission snapshot carried on a connect's credential copy.
// Checked distinguishes generation zero from the legacy path, which has no snapshot.
type ConnectUnit struct {
	Generation uint
	Prior      bool
	Pending    bool
	Checked    bool
	Bound      bool // credential proves this exact generation
}

// CheckConnectUnit is called only after proof of the password or token. MQTT
// grants use the resulting snapshot, including the prepared-operation fence.
func (api *Api) CheckConnectUnit(ctx context.Context, device *Device) error {
	if api.Replacement == nil {
		return nil
	}
	_, err := api.connectUnit(ctx, device)
	return err
}

// Read the matched credential and owner, generation, qualification and fence in
// one statement. Renewal also needs the generation for historical units.
// Like lockedGeneration include all journal rows. Adding zero keeps MAX
// from walking the primary key backwards for a never-replaced device.
func (api *Api) connectUnit(ctx context.Context, d *Device) (uint, error) {
	// Each subquery is a typed, tenant-scoped read. Join the aggregate
	// by tenant and owner, preserving credentials with no journal row.
	db := api.RDB.DB(ctx)
	matched := db.Model(&DeviceCredential{}).Select("tenant_id, device_id, prior_unit, replacement_generation").
		Where("id = ? AND device_id = ?", d.ConnectCredentialID, d.ID)
	latest := db.Unscoped().Model(&DeviceReplacement{}).
		Select("tenant_id, device_id, MAX(id + 0) AS generation").Where("device_id = ?", d.ID).
		Group("tenant_id, device_id")
	qualified := db.Model(&UnitReplacement{}).Select("1").
		Where("tenant_id = matched.tenant_id AND device_id = matched.device_id AND generation = latest.generation")
	pending := db.Model(&UnitReplacement{}).Select("1").
		Where("tenant_id = matched.tenant_id AND device_id = matched.device_id AND generation IS NULL")
	var row struct {
		DeviceCredential
		UnitGeneration uint
		Qualified      bool
		Pending        bool
	}
	result := db.Raw(`SELECT matched.prior_unit, matched.replacement_generation,
 COALESCE(latest.generation, 0) AS unit_generation, EXISTS (?) AS qualified, EXISTS (?) AS pending
 FROM (?) AS matched LEFT JOIN (?) AS latest
 ON latest.tenant_id = matched.tenant_id AND latest.device_id = matched.device_id`,
		qualified, pending, matched, latest).Scan(&row)
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, ErrCredentialNotResolved
	}
	if row.Qualified && !currentCredential(&row.DeviceCredential, row.UnitGeneration) {
		return 0, ErrCredentialNotResolved
	}
	d.ConnectUnit = ConnectUnit{Generation: row.UnitGeneration, Prior: row.PriorUnit, Pending: row.Pending, Checked: true,
		Bound: !row.Pending && (currentCredential(&row.DeviceCredential, row.UnitGeneration) ||
			row.UnitGeneration == 0 && !row.PriorUnit && row.ReplacementGeneration == nil)}
	return row.UnitGeneration, nil
}

func unitGenerationQuery(db *gorm.DB, owner string) *gorm.DB {
	return db.Unscoped().Model(&DeviceReplacement{}).
		Select("COALESCE(MAX(id), 0)").Where("device_id = " + owner)
}

// unitServiceMargin is added to the release time of the swap that put a unit in service. A
// detection with no source unit is bound to that unit only if it was triggered after the sum: the
// trigger time is a broker's clock and the release time a database's, and a reading the old unit
// sent can reach the broker as the swap releases.
const unitServiceMargin = time.Minute

// unitSinceQuery reads when the swap that put the unit at the journal head in service released
// command delivery, or NULL when that is not known: the original unit, a release not yet
// recorded, or a later replacement still pending.
func unitSinceQuery(db *gorm.DB, owner string) *gorm.DB {
	return db.Model(&UnitReplacement{}).Select("commands_released").
		Where("device_id = "+owner).
		Where("generation = (?)", unitGenerationQuery(db, owner)).
		Where("NOT EXISTS (?)", db.Model(&UnitReplacement{}).Select("1").
			Where("device_id = "+owner+" AND generation IS NULL"))
}

type CommandUnitVerdict struct {
	DeviceToken string
	CommandEnqueueVerdict
	Unit *unitswap.ResolvedUnit
}

// CommandUnits resolves each target, its current journal head, ownership and
// published vocabulary in a single tenant-scoped snapshot.
func (api *Api) CommandUnits(ctx context.Context, tokens []string, key string, payload []byte) ([]CommandUnitVerdict, error) {
	return api.unitTargets(ctx, tokens, &key, payload)
}

// DeviceUnits returns the same unit snapshot used for command admission.
func (api *Api) DeviceUnits(ctx context.Context, tokens []string) ([]CommandUnitVerdict, error) {
	return api.unitTargets(ctx, tokens, nil, nil)
}

func (api *Api) unitTargets(ctx context.Context, tokens []string, key *string, payload []byte) ([]CommandUnitVerdict, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if api.Replacement == nil || !ok || core.IsSystemContext(ctx) {
		return nil, unitswap.ErrUnavailable
	}
	out := make([]CommandUnitVerdict, 0, min(len(tokens), rdb.MaxLookupKeys))
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
		var devices []unitDevice
		query := tx.Model(&Device{}).Select("devices.id, devices.tenant_id, devices.token, devices.device_type_id, devices.disabled_at, (?) AS unit_generation, (?) AS unit_since",
			unitGenerationQuery(tx, "devices.id"), unitSinceQuery(tx, "devices.id"))
		if err := rdb.FindByKeys(query, &devices, "token", tokens); err != nil {
			return err
		}
		byToken := make(map[string]unitDevice, len(devices))
		ids := make([]uint, 0, len(devices))
		tokenOf := make(map[uint]string, len(devices))
		types := make([]uint, 0, len(devices))
		for _, device := range devices {
			if device.TenantId != tenant || deviceidentity.ValidateID(uint64(device.ID)) != nil {
				return unitswap.ErrUnavailable
			}
			byToken[device.Token] = device
			tokenOf[device.ID] = device.Token
			ids = append(ids, device.ID)
			if key != nil && !device.IsDisabled() && !slices.Contains(types, device.DeviceTypeId) {
				types = append(types, device.DeviceTypeId)
			}
		}
		anchors, err := deviceScopeAnchorsFor(tx, ids, tokenOf)
		if err != nil {
			return err
		}
		var decisions map[uint]vocabularyDecision
		var freeForm vocabularyDecision
		if key != nil {
			decisions, err = commandUnitDecisions(tx, types, *key, payload)
			if err != nil {
				return err
			}
			freeForm = decideAgainstVocabulary(vocabularyOf(nil), *key, payload)
		}
		for _, token := range dedupeTokens(tokens) {
			row := CommandUnitVerdict{DeviceToken: token}
			device, found := byToken[token]
			if !found {
				row.CommandEnqueueVerdict = *rejectedVerdict(RejectDeviceNotFound, "%s", deviceNotFoundReason(token))
			} else {
				row.Unit = &unitswap.ResolvedUnit{Tenant: tenant, DeviceID: device.ID, Generation: device.UnitGeneration, Anchors: anchors[token]}
				if device.UnitSince != nil {
					row.Unit.Since = device.UnitSince.Add(unitServiceMargin)
				}
				if key == nil {
					out = append(out, row)
					continue
				}
				decision, ok := decisions[device.DeviceTypeId]
				if !ok {
					decision = freeForm
				}
				row.CommandEnqueueVerdict = *decision.verdictFor(token)
				if device.IsDisabled() {
					row.CommandEnqueueVerdict = *rejectedVerdict(RejectDeviceDisabled, "%s", deviceDisabledReason(token))
				}
			}
			out = append(out, row)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func commandUnitDecisions(tx *gorm.DB, types []uint, key string, payload []byte) (map[uint]vocabularyDecision, error) {
	decisions := make(map[uint]vocabularyDecision)
	if len(types) == 0 {
		return decisions, nil
	}
	version := tx.Model(&DeviceProfileVersion{}).Select("snapshot").
		Where("device_profile_id = device_profiles.id AND version = device_profiles.active_version")
	profile := tx.Model(&DeviceProfile{}).Select("(?)", version).Where("id = device_types.profile_id")
	var rows []struct {
		ID       uint
		Snapshot datatypes.JSON
	}
	if err := rdb.FindByKeys(tx.Model(&DeviceType{}).Select("id, (?) AS snapshot", profile), &rows, "id", types); err != nil {
		return nil, err
	}
	for _, row := range rows {
		snapshot, err := parseProfileSnapshot(row.Snapshot)
		if err != nil {
			return nil, err
		}
		decisions[row.ID] = decideAgainstVocabulary(vocabularyOf(snapshot.Commands), key, payload)
	}
	return decisions, nil
}

func deviceUnit(db *gorm.DB, token string) (*unitDevice, error) {
	var d unitDevice
	err := db.Model(&Device{}).Select("devices.*, (?) AS unit_generation", unitGenerationQuery(db, "devices.id")).
		Preload("DeviceType").Where("token = ?", token).Take(&d).Error
	if err != nil {
		return nil, err
	}
	if err := loadESIM(db, &d.Device); err != nil {
		return nil, err
	}
	return &d, nil
}

// unitLockStrength is the row lock every unit writer takes on a device. It is NO KEY
// UPDATE, never UPDATE: it excludes every other unit writer (NO KEY UPDATE conflicts with
// itself and with UPDATE), but NOT the KEY SHARE a foreign-key check takes on the
// referenced device. A v1.18 pod overlapping this release during a rolling upgrade inserts
// a credential, or re-points one with a plain UPDATE of device_id, holding only the
// credential row; its foreign-key check then takes KEY SHARE on the device. A FOR UPDATE
// here, taken before the credential, closed a cycle with that writer (40P01) on the same
// device. Nothing a unit writer protects is a key column of devices.
const unitLockStrength = "NO KEY UPDATE"

// lockWithdrawal pins all owners before taking any credential lock.
// Re-read under lock and refuse an owner outside that set. The caller
// writes only returned IDs, never a fresh match by token or profile.
// Anchor-first withdrawals yield to device-first moves.
func lockWithdrawal(tx, query *gorm.DB) ([]DeviceCredential, error) {
	// Both callers hold a parent (anchor or provisioning profile).
	lock := clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}
	ownerLock := clause.Locking{Strength: unitLockStrength, Options: "NOWAIT"}
	var owners []uint
	if err := query.Session(&gorm.Session{}).Model(&DeviceCredential{}).Distinct().Pluck("device_id", &owners).Error; err != nil {
		return nil, err
	}
	if len(owners) == 0 {
		return nil, nil
	}
	pinned, err := lockOwners(tx, owners, ownerLock)
	if err != nil {
		return nil, err
	}
	var locked []DeviceCredential
	if err := query.Clauses(lock).Order("id").Find(&locked).Error; err != nil {
		return nil, err
	}
	return requirePinnedOwners(locked, pinned)
}

// lockWithdrawalByID is lockWithdrawal over an exact set of credential IDs the caller read
// once, before its first attempt: a retry refreshes the owners of THOSE rows only, and a
// credential that became visible since (whatever its id) is never touched. A pinned row
// deleted since is simply not returned. Both reads and the lock run in bounded batches.
func lockWithdrawalByID(tx *gorm.DB, credentialIDs []uint) ([]DeviceCredential, error) {
	var owners []uint
	if err := rdb.ForEachKeyBatch(credentialIDs, func(batch []uint) error {
		var part []uint
		if err := tx.Unscoped().Model(&DeviceCredential{}).Where("id IN ?", batch).Distinct().Pluck("device_id", &part).Error; err != nil {
			return err
		}
		owners = append(owners, part...)
		return nil
	}); err != nil {
		return nil, err
	}
	if len(owners) == 0 {
		return nil, nil
	}
	pinned, err := lockOwners(tx, owners, clause.Locking{Strength: unitLockStrength})
	if err != nil {
		return nil, err
	}
	var locked []DeviceCredential
	if err := rdb.ForEachKeyBatch(credentialIDs, func(batch []uint) error {
		var part []DeviceCredential
		if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id IN ?", batch).Order("id").Find(&part).Error; err != nil {
			return err
		}
		locked = append(locked, part...)
		return nil
	}); err != nil {
		return nil, err
	}
	return requirePinnedOwners(locked, pinned)
}

// lockOwners locks the owning devices in ascending id order. Only the FIRST device is waited
// for; every later one is taken NOWAIT, so this writer never holds one
// device while waiting for another. A v1.18 pod has writers that take several devices in no
// particular order (a provisioning profile's ON DELETE SET NULL cascade, a device type's bulk
// expected_since update); an ascending writer that waited on its second device could close a
// cycle with them. With ownerLock NOWAIT (a parent-first withdrawal) every device is NOWAIT
// and a 55P03 is returned as it is.
func lockOwners(tx *gorm.DB, owners []uint, ownerLock clause.Locking) (map[uint]bool, error) {
	owners = slices.Clone(owners)
	slices.Sort(owners)
	owners = slices.Compact(owners)
	pinned := make(map[uint]bool, len(owners))
	collect := func(lock clause.Locking, batch []uint) error {
		var ids []uint
		if err := tx.Model(&Device{}).Clauses(lock).Where("id IN ?", batch).Order("id").Pluck("id", &ids).Error; err != nil {
			return err
		}
		for _, id := range ids {
			pinned[id] = true
		}
		return nil
	}
	if ownerLock.Options == "NOWAIT" {
		if err := rdb.ForEachKeyBatch(owners, func(batch []uint) error { return collect(ownerLock, batch) }); err != nil {
			return nil, err
		}
		return pinned, nil
	}
	if len(owners) == 0 {
		return pinned, nil
	}
	if err := collect(ownerLock, owners[:1]); err != nil {
		return nil, err
	}
	later := clause.Locking{Strength: ownerLock.Strength, Options: "NOWAIT"}
	if err := rdb.ForEachKeyBatch(owners[1:], func(batch []uint) error {
		return devicesBusy(collect(later, batch))
	}); err != nil {
		return nil, err
	}
	return pinned, nil
}

// lockLaterDevice takes a writer's second or later device lock, at the unit strength, NOWAIT
// (see lockOwners): a device another transaction holds is errDevicesBusy, never a wait.
func lockLaterDevice(tx *gorm.DB, id uint) error {
	var d Device
	return devicesBusy(tx.Clauses(clause.Locking{Strength: unitLockStrength, Options: "NOWAIT"}).Select("id").First(&d, id).Error)
}

// admitLaterUnit is AdmitUnit for a writer's second or later device.
func admitLaterUnit(tx *gorm.DB, id, expected uint) error {
	if err := lockLaterDevice(tx, id); err != nil {
		return err
	}
	return admitLockedUnit(tx, id, expected)
}

func devicesBusy(err error) error {
	if rdb.IsLockNotAvailable(err) {
		return errDevicesBusy
	}
	return err
}

// requirePinnedOwners refuses (retryably) when a locked credential's owner moved outside
// the pinned set between the owner read and the credential lock.
func requirePinnedOwners(locked []DeviceCredential, pinned map[uint]bool) ([]DeviceCredential, error) {
	for _, c := range locked {
		if !pinned[c.DeviceId] {
			return nil, errOwnersMoved
		}
	}
	return locked, nil
}

// ownersMovedError is the refusal when a credential changed owner between a writer's owner
// read and its credential lock (a concurrent move committed). It is served as the existing
// retryable stale-write refusal (code STALE_WRITE, "device credential was modified by another
// writer; reload and try again"), and it is also a unitswap.ErrBlocked, so a caller that does
// not retry still fails closed. A withdrawal retries its whole transaction (retryWithdrawal)
// against the identity it pinned on its first attempt.
type ownersMovedError struct{ *rdb.StaleWriteError }

func (e ownersMovedError) Unwrap() []error { return []error{e.StaleWriteError, unitswap.ErrBlocked} }

var errOwnersMoved error = ownersMovedError{rdb.NewStaleWriteError("device credential")}

// devicesBusyError is the retryable STALE_WRITE refusal after bounded
// lock contention. The entire failed attempt has rolled back.
type devicesBusyError struct{ *rdb.StaleWriteError }

var errDevicesBusy error = devicesBusyError{rdb.NewStaleWriteError("device")}

// devicesBusyBackoff is the pause before a retry after errDevicesBusy: long enough for a
// short writer holding the device to commit.
const devicesBusyBackoff = 25 * time.Millisecond

const withdrawalAttempts = 3

// Only withdrawals can safely follow a moved credential to its new owner.
// The caller pins credential IDs or the issuing profile ID across attempts.
var onWithdrawalAttempt func(attempt int)

func retryWithdrawal(ctx context.Context, run func() error) error {
	return retryUnitWrite(ctx, true, run)
}

// Retry only whole transactions. Identity and generation precede this
// loop, mutable attempt state is reset inside it, effects follow commit.
// A unique violation is final. A timeout waiting on that index is not.
func retryUnitWrite(ctx context.Context, withdrawal bool, run func() error) error {
	var err error
	for attempt := 0; attempt < withdrawalAttempts; attempt++ {
		if withdrawal && onWithdrawalAttempt != nil {
			onWithdrawalAttempt(attempt)
		}
		if attempt > 0 && !errors.Is(err, errOwnersMoved) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * devicesBusyBackoff):
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = run()
		if withdrawal && errors.Is(err, errOwnersMoved) {
			continue
		}
		switch {
		case errors.Is(err, ErrDeviceRouteBusy):
			return err // it has its own code, and waited its own bound already
		case errors.Is(err, errDevicesBusy), errors.Is(err, errDeviceBusy), errors.Is(err, errDeviceOfTypeBusy):
		case rdb.IsLockContention(err):
			err = errDevicesBusy
		default:
			return err
		}
	}
	return err
}

func unitTransaction(db *gorm.DB, run func(*gorm.DB) error, opts ...*sql.TxOptions) error {
	return retryUnitWrite(db.Statement.Context, false, func() error { return db.Transaction(run, opts...) })
}

// Unique indexes and FK/trigger writes have no NOWAIT clause. Bound
// each implicit wait after admission, preserving stricter caller limits.
// An error must roll back the transaction, including the local setting.
func boundedUnitWrite(tx *gorm.DB, write func() error) error {
	previous, err := boundUnitWaits(tx)
	if err != nil {
		return err
	}
	if err := write(); err != nil || previous == "" {
		return err
	}
	return fleetSetLockTimeout(tx, previous)
}

// unitWaitLimit is that bound. A variable for tests.
var unitWaitLimit = "100ms"

// boundUnitWaits applies that bound to the rest of the transaction and returns the setting it
// replaced (empty where the database has none).
func boundUnitWaits(tx *gorm.DB) (previous string, err error) {
	if tx.Dialector.Name() != "postgres" {
		return "", nil
	}
	if err := tx.Raw("SELECT current_setting('lock_timeout')").Scan(&previous).Error; err != nil {
		return "", err
	}
	return previous, tx.Exec(`SELECT set_config('lock_timeout', ?, true)
 WHERE current_setting('lock_timeout')::interval = interval '0'
    OR current_setting('lock_timeout')::interval > ?::interval`, unitWaitLimit, unitWaitLimit).Error
}

// Lock hierarchy (containment) or profiles (by ID) first, then devices
// by ID, operation (including INSERT), then writer rows. Read generation
// after the device wait. Anchor-first enrollment must yield on contention.
func lockUnit(tx *gorm.DB, id uint) (uint, error) {
	if _, err := rdb.LockPinned[Device](tx, id, "UPDATE"); err != nil {
		return 0, err
	}
	return lockedGeneration(tx, id)
}

func lockedGeneration(tx *gorm.DB, id uint) (uint, error) {
	var generation uint
	err := tx.Unscoped().Model(&DeviceReplacement{}).Where("device_id = ?", id).Select("COALESCE(MAX(id), 0)").Scan(&generation).Error
	return generation, err
}

// AdmitUnit is the transaction-local admission point for enrollment and
// other device-owned work. The device lock also protects a missing operation.
func AdmitUnit(tx *gorm.DB, id, expected uint) error {
	if _, err := rdb.LockPinned[Device](tx, id, unitLockStrength); err != nil {
		return err
	}
	return admitLockedUnit(tx, id, expected)
}

// Anchor-first enrollment must lock the device NOWAIT (unitLockStrength).
// Its callers already hold that lock.
func admitLockedUnit(tx *gorm.DB, id, expected uint) error {
	gen, err := lockedGeneration(tx, id)
	if err != nil {
		return err
	}
	if gen != expected {
		return unitswap.ErrBlocked
	}
	return requireReleased(tx, id)
}

func requireReleased(tx *gorm.DB, id uint) error {
	var n int64
	if err := tx.Model(&UnitReplacement{}).Where("device_id = ? AND (commands_released IS NULL OR updates_released IS NULL)", id).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return unitswap.ErrBlocked
	}
	return nil
}

// DeviceReplacementOperation reads the latest operation, or the named operation
// if supplied, for the current device. A reused device token cannot find old work.
func (api *Api) DeviceReplacementOperation(ctx context.Context, deviceToken, operation string) (*UnitReplacement, error) {
	if _, ok := core.TenantFromContext(ctx); !ok || core.IsSystemContext(ctx) {
		return nil, unitswap.ErrUnavailable
	}
	db := api.RDB.DB(ctx)
	device := db.Model(&Device{}).Select("id").Where("token = ?", deviceToken)
	query := db.Where("device_id IN (?)", device)
	if operation != "" {
		query = query.Where("operation = ?", operation)
	}
	var op UnitReplacement
	err := query.Order("expected DESC").Take(&op).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &op, err
}

func (api *Api) prepareUnit(ctx context.Context, d *Device, actor string, resume *unitswap.Binding, confirm *ReplacementConfirmation) (UnitReplacement, error) {
	var op UnitReplacement
	if api.Replacement == nil {
		return op, unitswap.ErrUnavailable
	}
	db := api.RDB.DB(ctx)
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return op, gorm.ErrInvalidTransaction
	}
	var stamp control.PolicyStamp
	var notice string
	err := db.Transaction(func(tx *gorm.DB) error {
		incarnation, err := unitswap.ReadIncarnation(tx, d.TenantId)
		if err != nil {
			return err
		}
		if !incarnation.Known {
			return unitswap.ErrBlocked
		}
		if stamp, err = api.Replacement.Admit(tx); err != nil {
			return err
		}
		gen, err := lockUnit(tx, d.ID)
		if err != nil {
			return err
		}
		if stamp != (control.PolicyStamp{}) {
			err = api.requireUnitMQTT(tx, d.ID)
		} else {
			notice, err = api.unenforcedNotice(tx, d.ID)
		}
		if err != nil {
			return err
		}
		if resume == nil {
			if err := confirm.check(stamp, notice); err != nil {
				return err
			}
		}
		if resume != nil {
			if actor == "" {
				return errors.New("a replacement can only be resumed by a named operator")
			}
			if resume.Validate(ctx) != nil || resume.DeviceID != d.ID || !resume.Incarnation.Epoch.Equal(incarnation.Epoch) {
				return unitswap.ErrBlocked
			}
			if err := operationRow(tx, *resume).Take(&op).Error; err != nil {
				return err
			}
			// Any operator with the device permission may resume, so a device is
			// never left blocked by the absence of the one who prepared it. The
			// row keeps the preparer. This unchanged write gives the audit journal
			// the resumer, in this transaction, before any owner or broker is called.
			if err := tx.WithContext(rdb.WithAuditActor(ctx, actor)).Model(&op).UpdateColumn("actor", op.Actor).Error; err != nil {
				return err
			}
			if op.Generation != nil {
				return nil
			}
			if op.Expected != gen {
				return unitswap.ErrBlocked
			}
		}
		if gen != 0 {
			qualified, err := hasQualifiedUnit(tx, d.ID, gen)
			if err != nil {
				return err
			}
			if !qualified {
				return errors.New("this device was replaced before unit records were kept, so it cannot be replaced again yet")
			}
		}
		if resume != nil {
			return nil
		}
		if err := requireReleased(tx, d.ID); err != nil {
			return err
		}
		at, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		const journal = "device_replacements"
		var next uint
		if tx.Dialector.Name() == "sqlite" {
			// SQLite fixtures also reserve from the journal's own counter.
			if err := tx.Exec(`INSERT INTO sqlite_sequence(name, seq)
				SELECT ?, 0 WHERE NOT EXISTS (
					SELECT 1 FROM sqlite_sequence WHERE name = ?)`, journal, journal).Error; err != nil {
				return err
			}
			if err := tx.Raw(`UPDATE sqlite_sequence SET seq = seq + 1
				WHERE name = ? RETURNING seq`, journal).Scan(&next).Error; err != nil {
				return err
			}
		} else if err := tx.Raw(`SELECT nextval(pg_get_serial_sequence(?, 'id'))`, `"device-management".`+journal).Scan(&next).Error; err != nil {
			return err
		}
		op = UnitReplacement{TenantId: d.TenantId, Operation: uuid.NewString(), DeviceID: d.ID, Expected: gen,
			NextGeneration: next, TenantEpoch: &incarnation.Epoch, Actor: actor, PreparedAt: at}
		if err := op.binding().Validate(ctx); err != nil {
			return err
		}
		return tx.Create(&op).Error
	}, readCommittedTx(db)...)
	op.activation, op.notice = stamp, notice
	return op, err
}

func operationRow(tx *gorm.DB, b unitswap.Binding) *gorm.DB {
	return tx.Model(&UnitReplacement{}).Where("tenant_id = ? AND operation = ? AND device_id = ? AND expected = ? AND next_generation = ? AND tenant_epoch = ?",
		b.Tenant, b.Operation, b.DeviceID, b.Expected, b.Next, b.Incarnation.Epoch)
}

// An older deleter can leave a prepared row behind, even after discovery
// or between two owner replies. Re-pin the original ID before each close
// and drain. Release the locks before calling out. Only replacement-aware
// deleters respect the outstanding operation across that gap, so rollout
// qualification must still exclude older writers before enablement.
func (api *Api) checkPreparedUnit(ctx context.Context, b unitswap.Binding) error {
	return checkPreparedUnitOn(api.RDB.DB(ctx), b)
}

func checkPreparedUnitOn(db *gorm.DB, b unitswap.Binding) error {
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return gorm.ErrInvalidTransaction
	}
	return db.Transaction(func(tx *gorm.DB) error {
		_, err := lockPreparedUnit(tx, b)
		return err
	}, readCommittedTx(db)...)
}

// Record each reply separately. A lost response replays the same owner
// operation. Concurrent outbox drivers may only fill the same empty slot.
func (api *Api) exchangeUnit(ctx context.Context, op UnitReplacement) error {
	b := op.binding()
	if err := b.Validate(ctx); err != nil {
		return err
	}
	if api.Replacement == nil {
		return unitswap.ErrUnavailable
	}
	var generation uint
	if op.Generation != nil {
		generation = *op.Generation
		if generation != b.Next {
			return unitswap.ErrBlocked
		}
	}
	store := api.RDB.DB(ctx)
	if _, nested := store.Statement.ConnPool.(gorm.TxCommitter); nested {
		return gorm.ErrInvalidTransaction
	}
	var failures error
	for _, owner := range []string{unitswap.Commands, unitswap.Updates} {
		column, stamp := "commands_closed", op.CommandsClosed
		if owner == unitswap.Updates {
			column, stamp = "updates_closed", op.UpdatesClosed
		}
		if generation != 0 {
			column, stamp = "commands_released", op.CommandsReleased
			if owner == unitswap.Updates {
				column, stamp = "updates_released", op.UpdatesReleased
			}
		}
		if stamp != nil {
			continue
		}
		if generation == 0 {
			if err := api.checkPreparedUnit(ctx, b); err != nil {
				return err
			}
		}
		ack, err := api.Replacement.Exchange(ctx, owner, b, generation)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if err := unitswap.VerifyReceipt(ctx, ack, b, owner, generation); err != nil {
			return err
		}
		if err := store.Transaction(func(tx *gorm.DB) error {
			if err := unitswap.CheckIncarnation(tx, b); err != nil {
				return err
			}
			db := operationRow(tx, b)
			if generation == 0 {
				db = db.Where("generation IS NULL")
			} else {
				db = db.Where("generation = ?", generation)
			}
			result := db.Where(column+" IS NULL").Update(column, rdb.WallNowExpr(db, time.Now))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return unitswap.ErrBlocked
			}
			return nil
		}, readCommittedTx(store)...); err != nil {
			return err
		}
	}
	return failures
}

// RecoverReplacements redelivers unacknowledged owner requests for one
// tenant. A prepared swap still needs an explicit retry with credential
// input. A committed one only reopens owners, never remints the credential.
func (api *Api) RecoverReplacements(ctx context.Context) error {
	if _, ok := core.TenantFromContext(ctx); !ok {
		return core.ErrNoTenant
	}
	if api.Replacement == nil {
		return unitswap.ErrUnavailable
	}
	// Leave orphaned preparations as history without retrying them forever.
	// Committed releases still belong to the original owner gates.
	db := api.RDB.DB(ctx)
	live := db.Model(&Device{}).Select("id")
	var pending []UnitReplacement
	if err := db.Where("((commands_closed IS NULL OR updates_closed IS NULL) AND device_id IN (?)) OR (generation IS NOT NULL AND (commands_released IS NULL OR updates_released IS NULL))", live).Find(&pending).Error; err != nil {
		return err
	}
	var failures error
	for _, op := range pending {
		failures = errors.Join(failures, api.exchangeUnit(ctx, op))
	}
	return failures
}

func lockPreparedUnit(tx *gorm.DB, b unitswap.Binding) (UnitReplacement, error) {
	var op UnitReplacement
	if err := unitswap.CheckIncarnation(tx, b); err != nil {
		return op, err
	}
	gen, err := lockUnit(tx, b.DeviceID)
	if err != nil {
		return op, err
	}
	if gen != b.Expected {
		return op, unitswap.ErrBlocked
	}
	if err := operationRow(tx, b).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&op).Error; err != nil {
		return op, err
	}
	if op.Generation != nil {
		return op, unitswap.ErrBlocked
	}
	return op, nil
}

func (api *Api) qualifyUnit(tx *gorm.DB, b unitswap.Binding, active control.PolicyStamp) error {
	op, err := lockPreparedUnit(tx, b)
	if err != nil {
		return err
	}
	if op.CommandsClosed == nil || op.UpdatesClosed == nil {
		return unitswap.ErrBlocked
	}
	// Without enforcement the operator's confirmation covers the routes.
	if active != (control.PolicyStamp{}) {
		if err := api.requireUnitMQTT(tx, b.DeviceID); err != nil {
			return err
		}
	}
	if err := api.Replacement.Qualify(tx, b, active); err != nil {
		return err
	}
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("SELECT set_config('devicechain.replacement_operation', ?, true)", b.Operation).Error; err != nil {
			return err
		}
		return operationRow(tx, b).Update("qualified_xid", gorm.Expr("pg_current_xact_id()::text")).Error
	}
	return nil
}

// Hold one session from the outgoing-unit check through installation. A
// concurrent resume must not start another kick walk once the unit can connect.
func (api *Api) installClearedUnit(ctx context.Context, b unitswap.Binding, token string, install func(*gorm.DB) error) error {
	run := func(db *gorm.DB) error {
		check := func(ctx context.Context) error {
			return checkPreparedUnitOn(db.WithContext(ctx), b)
		}
		if err := check(ctx); err != nil {
			return err
		}
		if err := api.Replacement.ClearMQTT(ctx, b, token, check); err != nil {
			return fmt.Errorf("replacement %s remains pending: %w", b.Operation, err)
		}
		// One transaction per proof. An operator retry starts a fresh broker walk.
		return db.Transaction(install, readCommittedTx(db)...)
	}
	db := api.RDB.DB(ctx)
	if db.Dialector.Name() != "postgres" {
		return retryUnitWrite(ctx, false, func() error { return run(db) })
	}
	key := rdb.AdvisoryLockKey(fmt.Sprintf("device-management/replacement/%d", b.DeviceID))
	ran, err := api.RDB.TryAdvisoryLockSession(ctx, key, func(pinned *gorm.DB) error {
		return retryUnitWrite(ctx, false, func() error { return run(pinned) })
	})
	if err == nil && !ran {
		return fmt.Errorf("%w: replacement %s is being cleared. Resume after the current attempt ends", unitswap.ErrBlocked, b.Operation)
	}
	return err
}

func commitUnit(tx *gorm.DB, b unitswap.Binding, generation uint) error {
	if generation != b.Next {
		return unitswap.ErrBlocked
	}
	result := operationRow(tx, b).Where("generation IS NULL").Update("generation", generation)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return unitswap.ErrBlocked
	}
	return nil
}
