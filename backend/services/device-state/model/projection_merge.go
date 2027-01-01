// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The latest-value and last-known-position projections, and the batch merge.
//
// 🔴 THE PROJECTION MUST NOT GO BACKWARDS. The resolved-events stream redelivers (an unacked
// message comes back) and does not guarantee order across the parallel projection writers,
// so "last write wins" would let a redelivered old reading overwrite a newer one, or an old
// fix teleport a device back to where it used to be — silently, and indistinguishably from
// the device actually having reported it. The guard is therefore on the reading's OCCURRED
// time, not on arrival: a stored value is replaced only by one STRICTLY newer, compared at
// stored precision (storedTime), which makes redelivery of the current value a no-op, and
// leaves the first-stored of two readings with equal times in place.
//
// Both are written as ONE conditional upsert per transaction —
// INSERT … ON CONFLICT (key) DO UPDATE … WHERE stored.occurred_time < excluded.occurred_time
// — rather than a locked read and a write per key. A conditional upsert is atomic per row, so
// there is no read-then-write window for a concurrent writer to land in and nothing to lock
// in advance; and the same statement serves one event (MergeLatestMeasurements /
// MergeLatestLocations) and a whole batch (MergeProjectionBatch), so both paths apply one rule.
// The device rows a batch has locked and folded are written back the same way, as one
// INSERT … ON CONFLICT DO UPDATE per tenant (writeFoldedStates). A batch with no presence claim
// goes further and skips the lock read altogether: its device rows are ONE such upsert whose
// update arm is the data-event rule in SQL (mergeHeartbeats).
//
// Soft delete: the upsert would update a soft-deleted row and leave it deleted. Nothing
// soft-deletes these rows (the tenant purge hard-deletes with raw SQL), so that state is not
// reachable today. An ownership fact that precedes the first report is kept in a table of its
// own (PendingOwnership), never as a row here, so that no writer — of this release or the one
// before it — can collide with it; the transaction that creates a device's row takes it over
// (settlePendingOwnership), and only that transaction pays for it.

// upsertChunk is the most rows one dropped_measurements insert carries (the column-array
// upserts bind arrays and need no chunking). 500 rows of the widest row
// (latest_locations, fourteen columns) is 7000 parameters, far below either database's limit.
const upsertChunk = 500

// deviceStateKey is device_states' conflict key: the columns every one of the batch's
// device-row statements arbitrates on (the heartbeat upsert, lockOrCreate, writeFoldedStates'
// write-back), and therefore the columns the write-back never rewrites. One definition for every use.
var deviceStateKey = []string{"tenant_id", "device_token"}

// notFolded excludes columns from the batch conflict arm: the soft-delete marker,
// updated_at (stamped separately), and incarnation (inserted or explicitly reset under
// lock). foldSelect reads incarnation separately so an ordinary write-back cannot stamp
// a pre-existing NULL row or overwrite an identity learned by the sweep.
var notFolded = map[string]bool{"deleted_at": true, "updated_at": true, "incarnation": true}

// foldedStateColumns is every column of device_states a batch may write over a row it has
// folded: all of them but the row's identity — its primary key, created_at, and
// deviceStateKey. It is derived from the model and not listed, so that a column added to
// DeviceState is in it without anyone remembering to say so. A column gorm would not insert
// (not Creatable) is left out, because its excluded.<col> would be the column's default rather
// than the folded value.
//
// It is the set tx.Save writes on the per-event path (MergeDeviceState, which updates every
// field), and a SUPERSET of foldColumns — see there for what a batch actually reads and writes.
func foldedStateColumns(db *gorm.DB) ([]string, error) {
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&DeviceState{}); err != nil {
		return nil, err
	}
	key := map[string]bool{}
	for _, k := range deviceStateKey {
		key[k] = true
	}
	cols := make([]string, 0, len(stmt.Schema.DBNames))
	for _, name := range stmt.Schema.DBNames {
		f := stmt.Schema.FieldsByDBName[name]
		if f == nil || f.PrimaryKey || f.AutoCreateTime > 0 || !f.Updatable || !f.Creatable || key[name] {
			continue
		}
		cols = append(cols, name)
	}
	return cols, nil
}

// foldColumns is the columns applyEvent and newDeviceState read or write: foldedStateColumns
// less notFolded. It is the ONE list a batch uses for both halves of a locked merge — the
// lock read selects exactly these (plus the row's id and token), and the write-back overwrites
// exactly these (plus updated_at) — so a column applyEvent learns to touch is read AND written
// or neither, and a column the fold does not touch is never overwritten with a value the read
// did not carry.
// notFolded is an opt-out list: a new column is folded until someone says otherwise.
func foldColumns(db *gorm.DB) ([]string, error) {
	all, err := foldedStateColumns(db)
	if err != nil {
		return nil, err
	}
	cols := make([]string, 0, len(all))
	for _, c := range all {
		if !notFolded[c] {
			cols = append(cols, c)
		}
	}
	return cols, nil
}

// foldSelect is the lock read's column list: foldColumns, the key the rows are matched on, and
// the primary key, plus incarnation to decide whether to drop or reset under lock.
// The column-array write-back omits id, so each row it writes draws a value
// from device_states' bigint sequence even though it always conflicts; that costs a gap in the
// sequence and nothing else.
func foldSelect(db *gorm.DB) ([]string, error) {
	cols, err := foldColumns(db)
	if err != nil {
		return nil, err
	}
	return append([]string{"id", "device_token", "incarnation"}, cols...), nil
}

// zeroUnderDefault names the first written column in which a row holds its type's zero while
// the model declares a different default (a `default:` tag). A gorm Create replaces such a zero
// with the default, where Save wrote the zero — so writing that row back would persist a value
// the fold never produced. No column can do that today: PresenceSource's default is INFERRED and
// every writer sets it, and SessionId's default is its zero. A column that later could is
// refused loudly here instead of written wrong in batches only.
func zeroUnderDefault(db *gorm.DB, cols []string, rows []DeviceState) error {
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&DeviceState{}); err != nil {
		return err
	}
	ctx := db.Statement.Context
	for _, name := range cols {
		f := stmt.Schema.FieldsByDBName[name]
		if f == nil || f.DefaultValueInterface == nil {
			continue
		}
		zero := reflect.Zero(f.FieldType).Interface()
		if reflect.DeepEqual(f.DefaultValueInterface, zero) {
			continue
		}
		for i := range rows {
			if _, isZero := f.ValueOf(ctx, reflect.ValueOf(&rows[i]).Elem()); isZero {
				return fmt.Errorf("device %s: column %s holds its zero value, which a batch write-back "+
					"would replace with the declared default %v", rows[i].DeviceToken, name, f.DefaultValueInterface)
			}
		}
	}
	return nil
}

// writeFoldedStates writes back every existing row the batch has locked and folded for one
// tenant, as ONE column-array INSERT … ON CONFLICT (tenant_id, device_token) DO UPDATE
// (deviceStateFolded): one statement for any batch the processor forms, where a Save per device
// was one each. Every row in rows was read FOR UPDATE by this transaction, so for every one the
// conflict arm is taken — it is an UPDATE of a row the transaction already holds, the statement
// Save would have sent, and it takes no lock that was not already held. The id is never
// inserted: the table omits it and the sequence applies, to a row that conflicts and so is never
// stored.
//
// The column table does what Save did through the callbacks: the erasure fence is read at the
// transaction's first write for the tenant, the tenant is stamped from the context, and
// DeviceState is exempt from the audit journal. UpdatedAt is set (upsertDeviceStates) because
// the table reads no clock and Save stamped it on every write; the GraphQL updatedAt shows it.
func writeFoldedStates(tdb *gorm.DB, rows []DeviceState) error {
	if len(rows) == 0 {
		return nil
	}
	cols, err := foldColumns(tdb)
	if err != nil {
		return err
	}
	if err := zeroUnderDefault(tdb, cols, rows); err != nil {
		return err
	}
	_, err = upsertDeviceStates(tdb, deviceStateFolded, rows)
	return err
}

// coalesceMeasurements reduces one device's readings, in arrival order, to one row per name:
// the reading with the latest time at stored precision, and among readings with equal times
// the one that ARRIVED FIRST. That is exactly what applying them one at a time under
// latestMeasurementGuard leaves behind, and it is required rather than an optimisation:
// PostgreSQL refuses an INSERT … ON CONFLICT DO UPDATE that touches one row twice. Rows are
// returned sorted by name, so every writer takes the rows' locks in the same order. TenantId
// is left empty: the tenant-scope callback stamps it from the statement's context, and
// refuses a row naming any other tenant.
func coalesceMeasurements(deviceToken string, inputs []LatestMeasurementInput) []LatestMeasurement {
	byName := make(map[string]int, len(inputs))
	rows := make([]LatestMeasurement, 0, len(inputs))
	for _, in := range inputs {
		at := storedTime(in.OccurredTime)
		if i, ok := byName[in.Name]; ok {
			if at.After(rows[i].OccurredTime) {
				rows[i].Value, rows[i].TextValue, rows[i].Classifier, rows[i].Unit, rows[i].DataType = in.Value, in.TextValue, in.Classifier, in.Unit, in.DataType
				rows[i].OccurredTime = at
			}
			continue
		}
		byName[in.Name] = len(rows)
		rows = append(rows, LatestMeasurement{
			DeviceToken:  deviceToken,
			Name:         in.Name,
			Value:        in.Value,
			TextValue:    in.TextValue,
			Classifier:   in.Classifier,
			Unit:         in.Unit,
			DataType:     in.DataType,
			OccurredTime: at,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}

// coalesceLocations is coalesceMeasurements for fixes: one row per device, the latest fix,
// the first-arriving among equals. nil when there are none. Every field of the kept fix is
// kept together — a fix is one atomic observation, so carrying one fix's speed beside
// another's position would synthesize a reading no device ever reported.
func coalesceLocations(deviceToken string, inputs []LatestLocationInput) *LatestLocation {
	var row *LatestLocation
	for _, in := range inputs {
		at := storedTime(in.OccurredTime)
		if row != nil && !at.After(row.OccurredTime) {
			continue
		}
		row = &LatestLocation{
			DeviceToken:        deviceToken,
			Latitude:           in.Latitude,
			Longitude:          in.Longitude,
			Elevation:          in.Elevation,
			Accuracy:           in.Accuracy,
			Speed:              in.Speed,
			Heading:            in.Heading,
			OccurredTime:       at,
			VerticalAccuracy:   storedVerticalAccuracy(in.VerticalAccuracy, in.Elevation),
			VerticalAccuracyAt: sql.NullTime{Time: at, Valid: in.VerticalAccuracy.Valid},
		}
	}
	return row
}

// upsertLatestMeasurements writes rows — one tenant's, sorted by device token then name,
// each (device, name) at most once — under latestMeasurementGuard, then writes the long text
// of the readings it accepted to the sibling, in a second column-array statement in the SAME
// transaction, so no reader ever sees one without the other.
//
// Text longer than latestTextInlineBytes is stored OFF-ROW (the contract half of the
// expand/contract change whose readers shipped a release earlier): the hot row carries the
// tenant-scoped digest and a NULL text_value, and LatestMeasurementText carries the text.
// Shorter text and numeric readings carry no digest. During a rolling upgrade, v1.12
// pods hydrate the sibling when the inline copy is NULL (hydrateLatestText).
//
// The sibling statement locks in the main statement's order (byte order of device token,
// then name), and the main row's lock is held until commit, so every sibling writer of a
// reading is serialized behind its main row: SourceMatch then admits exactly the digest the
// main row was left with, and refuses the text of a reading the monotonic guard refused.
func upsertLatestMeasurements(tx *gorm.DB, rows []LatestMeasurement) error {
	if len(rows) == 0 {
		return nil
	}
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok {
		return core.ErrNoTenant
	}
	now := tx.NowFunc()
	texts := make([]LatestMeasurementText, 0)
	for i := range rows {
		stampLatest(now, &rows[i].CreatedAt, &rows[i].UpdatedAt)
		rows[i].TextDigest = nil
		if text := rows[i].TextValue; text != nil && len(*text) > latestTextInlineBytes {
			digest := latestTextDigest(tenant, *text)
			rows[i].TextDigest = digest
			texts = append(texts, LatestMeasurementText{DeviceToken: rows[i].DeviceToken, Name: rows[i].Name,
				TextDigest: digest, TextValue: *text, CreatedAt: now, UpdatedAt: now})
			// Off-row: the hot row keeps no copy. Its update arm then leaves a NULL text_value
			// NULL, so a long reading never puts a TOASTed value on this table.
			rows[i].TextValue = nil
		}
	}
	if _, err := latestMeasurementUpsert.Upsert(tx, pointers(rows)); err != nil || len(texts) == 0 {
		return err
	}
	_, err := latestTextUpsert.Upsert(tx, pointers(texts))
	return err
}

// upsertLatestLocations writes rows — one tenant's, sorted by device token, each device at
// most once — under latestLocationGuard, as one column-array statement.
func upsertLatestLocations(tx *gorm.DB, rows []LatestLocation) error {
	if len(rows) == 0 {
		return nil
	}
	now := tx.NowFunc()
	for i := range rows {
		stampLatest(now, &rows[i].CreatedAt, &rows[i].UpdatedAt)
	}
	_, err := latestLocationUpsert.Upsert(tx, pointers(rows))
	return err
}

// MergeLatestMeasurements advances the current value of each named measurement for a device
// from one resolved measurement event: the per-event path, in a transaction of its own (see
// the file comment for the rule).
func (api *Api) MergeLatestMeasurements(ctx context.Context, deviceToken string, inputs []LatestMeasurementInput) error {
	rows := coalesceMeasurements(deviceToken, inputs)
	if len(rows) == 0 {
		return nil
	}
	return api.deviceTransaction(ctx, deviceToken, func(tx *gorm.DB) error {
		return upsertLatestMeasurements(tx, rows)
	})
}

// MergeLatestLocations advances a device's last-known position from the fixes carried by one
// resolved location event: one row per (tenant, device), so every fix in the event contends
// for the same row and the newest one wins. The per-event path, in a transaction of its own.
func (api *Api) MergeLatestLocations(ctx context.Context, deviceToken string, inputs []LatestLocationInput) error {
	row := coalesceLocations(deviceToken, inputs)
	if row == nil {
		return nil
	}
	return api.deviceTransaction(ctx, deviceToken, func(tx *gorm.DB) error {
		return upsertLatestLocations(tx, []LatestLocation{*row})
	})
}

// ProjectionUpdate is everything one resolved event contributes to the projection.
type ProjectionUpdate struct {
	Incarnation uint64
	LatestOnly  bool // a delayed calculation contributes children without a heartbeat
	// Waiting is set for a LatestOnly update alone. The merge writes to it whether the update was left
	// out because the device's row is not known to be this incarnation's.
	Waiting      *bool
	Tenant       string
	DeviceToken  string
	OccurredAt   time.Time
	Presence     *PresenceTransition // nil for a plain data event
	Identity     DeviceIdentity
	Measurements []LatestMeasurementInput  // measurement events only
	Locations    []LatestLocationInput     // location events only
	Dropped      []DroppedMeasurementInput // measurement events only: entries the resolver discarded
}

// BatchRefusal is MergeProjectionBatch's error when a statement written for one tenant
// failed. The transaction is rolled back, and Tenant is the smallest unit the failure can be
// pinned on, because every statement in the batch is one tenant's.
type BatchRefusal struct {
	Tenant string
	Err    error
}

func (e *BatchRefusal) Error() string { return fmt.Sprintf("tenant %s: %v", e.Tenant, e.Err) }
func (e *BatchRefusal) Unwrap() error { return e.Err }

// MergeProjectionEvent uses the batch transaction for a delivery retried on its
// own, so the incarnation check also governs every child write.
func (api *Api) MergeProjectionEvent(ctx context.Context, update ProjectionUpdate) error {
	return api.MergeProjectionBatch(core.WithTenant(ctx, ""), []ProjectionUpdate{update})
}

// MergeProjectionBatch merges updates in ONE transaction, each device's in arrival order:
// the same projection as running MergeProjectionEvent for each update. Either all of it
// commits or none does.
//
// ctx must carry NO tenant. Each tenant's statements bind core.WithTenant(ctx, tenant), so a
// statement that forgot to would fail closed with core.ErrNoTenant rather than write under a
// batch-mate's tenant. A statement that fails is returned as a *BatchRefusal naming its
// tenant; any other error (BEGIN, COMMIT, a lost connection) blames nothing.
//
// Per tenant, in sorted order, and per device within it, in sorted order, one of two paths.
//
// A tenant batch that carries NO presence claim (the common case: plain data events) takes
// the HEARTBEAT path, mergeHeartbeats — one INSERT … ON CONFLICT DO UPDATE writes every device
// row, with no lock read and no first-sight insert; see there. Only a device an inferred-dead
// row is waiting to resurrect needs more (a lock read and a write-back, in that function).
//
// A tenant batch that carries any claim takes the LOCKED path, mergeWithLocks:
//
//  1. ONE statement takes every device row of the batch, in token order: an INSERT … ON
//     CONFLICT DO UPDATE … WHERE 1 = 0 (lockOrCreate) that inserts the blank row
//     (blankDeviceState) for a device with none and, for a device with one, takes the conflict
//     arm, which LOCKS the row and changes nothing.
//  2. One statement reads those rows back (SELECT … FOR UPDATE, in token order), reading only
//     the columns the fold touches (foldSelect). Every row is already held, so it takes no lock.
//  3. Each device's updates are folded into its row in arrival order with applyEvent — a blank
//     row included, since applyEvent over it leaves what newDeviceState would.
//  4. The rows are written back in one statement (writeFoldedStates), then the readings, then
//     the positions, as one upsert each. The write-back takes no lock step 1 did not take.
//
// The two shapes are never mixed inside one tenant batch.
//
// 🔴 THE LOCK ORDER. A transaction that waits for a lock while holding another can deadlock
// only with one that acquires the same two in the opposite order. Every batch therefore takes
// device_states row locks in ONE statement and in ascending (tenant, token) order, whether
// the row exists or not: the heartbeat upsert and lockOrCreate both insert their rows in token
// order (VALUES on SQLite, the unnested arrays on Postgres), and an INSERT … ON CONFLICT takes a new row (its own insert, which a second
// inserter waits on until commit) and an existing one (the conflict arm's row lock) at the
// SAME point of that walk. Everything after it touches only rows already held, then
// latest_measurements in (token, name) order, then latest_locations in token order, each one
// statement (or ordered chunks of one) — so in (tenant, table, key) order throughout.
//
// The locked path used to lock the rows that EXISTED first, in one read, and insert the new
// ones after it. That order is token order only among existing rows: a new device whose token
// sorts below an existing one was locked after it, which the heartbeat upsert's single walk does
// the other way round — a claim batch held B and waited to insert A while a heartbeat batch had
// inserted A and waited for B, and PostgreSQL aborted one (40P01). Two such locked batches could
// meet the same way when a third writer created a row between one's read and its inserts.
// lockOrCreate is the cure for both: there is no "existing first" any more.
//
// The inactivity sweep is a party to this order too. It locks its candidates FOR UPDATE SKIP
// LOCKED and leaves a row a batch holds for its next pass, but SKIP LOCKED does not keep it
// from ever waiting: when the batch it saw holding a row commits just as it tries the lock,
// PostgreSQL follows the row's update chain and waits for whoever holds the newest version.
// So SweepInactive takes its rows in this same ascending (tenant, token) order, bytewise
// (COLLATE "C", as sort.Strings compares), and a wait it does make cannot close a cycle. In
// heap order it closed one with a batch, rarely, as 40P01 on either side. It used to be one
// UPDATE over a sequential scan that waited for any row a batch held, which closed a cycle
// with ANY batch of more than one device; that stayed cheap while batches held one or two
// events and stalled every writer for deadlock_timeout once they held tens.
//
// One shape outside the batch can still meet a batch in a deadlock: during a rolling upgrade
// an older writer locks in its own order. A batch that loses is a *BatchRefusal; one that lost
// a transaction conflict is run again once, unchanged (mergeBatch), and a second loss merges
// its tenant's updates again one at a time, which costs transactions. That one-event write is
// a transaction too and can lose in its turn: the processor retries it in place a few times,
// and an event that still loses is left unacknowledged for the broker to redeliver, not
// applied.
func (api *Api) MergeProjectionBatch(ctx context.Context, updates []ProjectionUpdate) error {
	if api.AffinityMutationsEnabled() {
		return fmt.Errorf("projection affinity requires a bucket transaction and checkpoint for resolved deliveries")
	}
	tenants, byTenant := groupProjectionBatch(updates)
	ctx, ev := withEvictions(ctx)
	var parentRows int64
	if api.OnProjectionParentWrites != nil {
		ctx = context.WithValue(ctx, projectionParentWritesKey{}, &parentRows)
	}
	if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		return mergeProjectionBatchTx(tx, tenants, byTenant, updates)
	}); err != nil {
		return err
	}
	api.reportEvictions(ev)
	if api.OnProjectionParentWrites != nil {
		api.OnProjectionParentWrites(parentRows)
	}
	return nil
}

// MergeProjectionBatchTx folds a batch through the caller's transaction on the API's
// database handle. Affinity callers use it after taking the bucket fence.
func (api *Api) MergeProjectionBatchTx(tx *gorm.DB, updates []ProjectionUpdate) error {
	tenants, byTenant := groupProjectionBatch(updates)
	return mergeProjectionBatchTx(tx, tenants, byTenant, updates)
}

func groupProjectionBatch(updates []ProjectionUpdate) ([]string, map[string]map[string][]int) {
	byTenant := map[string]map[string][]int{}
	for i, u := range updates {
		devices := byTenant[u.Tenant]
		if devices == nil {
			devices = map[string][]int{}
			byTenant[u.Tenant] = devices
		}
		devices[u.DeviceToken] = append(devices[u.DeviceToken], i)
	}
	tenants := make([]string, 0, len(byTenant))
	for t := range byTenant {
		tenants = append(tenants, t)
	}
	sort.Strings(tenants)
	return tenants, byTenant
}

func mergeProjectionBatchTx(tx *gorm.DB, tenants []string, byTenant map[string]map[string][]int, updates []ProjectionUpdate) error {
	for _, t := range tenants {
		tdb := tx.WithContext(core.WithTenant(tx.Statement.Context, t))
		if err := mergeTenantBatch(tdb, byTenant[t], updates); err != nil {
			return &BatchRefusal{Tenant: t, Err: err}
		}
	}
	return nil
}

type projectionParentWritesKey struct{}

func noteProjectionParentWrites(ctx context.Context, rows int64) {
	if count, ok := ctx.Value(projectionParentWritesKey{}).(*int64); ok {
		*count += rows
	}
}

// mergeTenantBatch is MergeProjectionBatch for one tenant, on a handle bound to it. devices
// maps each device token to the indexes of its updates, in arrival order.
func mergeTenantBatch(tdb *gorm.DB, devices map[string][]int, updates []ProjectionUpdate) error {
	tokens := make([]string, 0, len(devices))
	claims := false
	for tok, idx := range devices {
		tokens = append(tokens, tok)
		for _, i := range idx {
			if err := ValidateProjectionIncarnation(updates[i].Incarnation); err != nil {
				return err
			}
			if updates[i].Incarnation != updates[idx[0]].Incarnation {
				claims = true // mixed incarnations must fold in arrival order
			}
			if updates[i].Presence != nil || updates[i].LatestOnly {
				claims = true
			}
		}
	}
	sort.Strings(tokens)
	if claims {
		return mergeWithLocks(tdb, tokens, devices, updates)
	}
	return mergeHeartbeats(tdb, tokens, devices, updates)
}

// latestRows folds one tenant's updates to its latest-value rows, in token order and, within a
// device, name order. A device with one update in the batch, nearly every device, is folded
// from that update's own inputs, which folding only reads.
func latestRows(tokens []string, devices map[string][]int, updates []ProjectionUpdate) ([]LatestMeasurement, []LatestLocation) {
	readingCount := 0
	for _, tok := range tokens {
		for _, i := range devices[tok] {
			readingCount += len(updates[i].Measurements)
		}
	}
	measurements := make([]LatestMeasurement, 0, readingCount)
	var locations []LatestLocation
	for _, tok := range tokens {
		var readings []LatestMeasurementInput
		var fixes []LatestLocationInput
		if idx := devices[tok]; len(idx) == 1 {
			readings, fixes = updates[idx[0]].Measurements, updates[idx[0]].Locations
		} else {
			for _, i := range idx {
				readings = append(readings, updates[i].Measurements...)
				fixes = append(fixes, updates[i].Locations...)
			}
		}
		if len(readings) > 0 {
			measurements = append(measurements, coalesceMeasurements(tok, readings)...)
		}
		if fix := coalesceLocations(tok, fixes); fix != nil {
			locations = append(locations, *fix)
		}
	}
	return measurements, locations
}

// writeLatest writes one tenant's latest-value rows after its device rows (table order).
func writeLatest(tdb *gorm.DB, tokens []string, devices map[string][]int, updates []ProjectionUpdate) error {
	measurements, locations := latestRows(tokens, devices, updates)
	if err := upsertLatestMeasurements(tdb, measurements); err != nil {
		return err
	}
	if err := upsertLatestLocations(tdb, locations); err != nil {
		return err
	}
	// Last, so the table order stays (tenant, table, key): the drop record is the newest table.
	return writeDroppedEvents(tdb, tokens, devices, updates)
}

// mergeWithLocks is mergeTenantBatch's locked path (steps 1-4 above), for a tenant batch that
// carries a presence claim. tokens is sorted.
func mergeWithLocks(tdb *gorm.DB, tokens []string, devices map[string][]int, updates []ProjectionUpdate) error {
	fresh, err := lockOrCreateInputs(tdb, tokens, devices, updates)
	if err != nil {
		return err
	}
	sel, err := foldSelect(tdb)
	if err != nil {
		return err
	}
	var rows []DeviceState
	if err := tdb.Clauses(clause.Locking{Strength: "UPDATE"}).Select(sel).
		Where("device_token IN ?", tokens).Order("device_token").Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) != len(tokens) {
		// lockOrCreate left a row for every token, so a short read is a row the read cannot
		// see (a soft-deleted one). Refuse it rather than drop those devices' events.
		return fmt.Errorf("the batch's lock read found %d device rows of the %d it had just locked or created",
			len(rows), len(tokens))
	}
	began, err := writeLockedStates(tdb, rows, devices, updates, fresh)
	if err != nil {
		return err
	}
	if _, err := settlePendingOwnership(tdb, began); err != nil {
		return err
	}
	return writeLatest(tdb, tokens, devices, updates)
}

// lockOrCreate takes every device row of a locked-path tenant batch in ONE statement, walking
// tokens (sorted) in order: a device with no row gets the blank row (blankDeviceState), and a
// device with one takes the conflict arm, which locks the row and, by lockOrCreateNever,
// changes nothing. It is the heartbeat upsert's walk with a different row and update arm, so
// the two paths take the same locks in the same order — see "THE LOCK ORDER" on
// MergeProjectionBatch. A row another writer is inserting is waited for and then locked, so
// first sight has no lost race to recover from.
//
// The blank row is never committed as it is: the caller folds the device's events into it and
// writes it back in the same transaction, and no other transaction can see it before then.
func lockOrCreate(tdb *gorm.DB, tokens []string) error {
	devices := make(map[string][]int, len(tokens))
	updates := make([]ProjectionUpdate, len(tokens))
	for i, tok := range tokens {
		devices[tok] = []int{i}
	}
	// The blank rows it creates stay unstamped, and an unstamped row takes no pending fact.
	_, err := lockOrCreateInputs(tdb, tokens, devices, updates)
	return err
}

// lockOrCreateInputs is lockOrCreate's statement, each new row stamped with its device's
// first incarnation. It returns the devices whose rows it CREATED.
func lockOrCreateInputs(tdb *gorm.DB, tokens []string, devices map[string][]int, updates []ProjectionUpdate) (map[string]bool, error) {
	rows := make([]DeviceState, len(tokens))
	for i, tok := range tokens {
		rows[i] = *blankDeviceState(tok)
		rows[i].Incarnation = eventIncarnation(updates[devices[tok][0]].Incarnation)
	}
	_, fresh, err := upsertDeviceStatesFresh(tdb, deviceStateLock, rows)
	return fresh, err
}

// foldInto folds a device's updates into row, in arrival order.
func foldInto(row *DeviceState, idx []int, updates []ProjectionUpdate) {
	for _, i := range idx {
		u := updates[i]
		applyEvent(row, storedTime(u.OccurredAt), storedTransition(u.Presence), u.Identity)
	}
}

// ValidateProjectionIncarnation rejects wire IDs that would wrap in the signed
// database column. Zero is the legacy unstamped case.
func ValidateProjectionIncarnation(id uint64) error {
	if id > math.MaxInt64 {
		return fmt.Errorf("device projection incarnation exceeds bigint")
	}
	return nil
}

func eventIncarnation(e uint64) sql.NullInt64 {
	return sql.NullInt64{Int64: int64(e), Valid: e != 0}
}

// An unstamped event cannot identify a known incarnation. A legacy NULL row
// remains eligible for either kind of event until the orphan sweep verifies it.
func staleIncarnation(stored sql.NullInt64, incoming uint64) bool {
	return stored.Valid && (incoming == 0 || incoming < uint64(stored.Int64))
}

// foldIncarnations runs only after ALL parent locks have been acquired. Filter the
// child inputs too: a stale event must leave no reading, fix or drop record behind.
// Report parent changes separately, since an event may only contribute children.
//
// reset reports whether the row was reset to a new incarnation: the reset begins a live view
// as a first insert does, and its caller settles the device's pending ownership.
func foldIncarnations(tdb *gorm.DB, row *DeviceState, devices map[string][]int, updates []ProjectionUpdate) (dirty, reset bool, err error) {
	before := *row
	var accepted []int
	for _, i := range devices[row.DeviceToken] {
		u := updates[i]
		if staleIncarnation(row.Incarnation, u.Incarnation) {
			continue
		}
		if u.LatestOnly {
			// The independent stream may beat the first report after a replacement: that report
			// resets the live view first. A row without an incarnation may still be the previous
			// device's, with its owners, until a report or the orphan sweep settles whose it is.
			*u.Waiting = row.Incarnation != eventIncarnation(u.Incarnation)
			if !*u.Waiting {
				accepted = append(accepted, i)
			}
			continue
		}
		if row.Incarnation.Valid && u.Incarnation > uint64(row.Incarnation.Int64) {
			// A late event after deletion can create a row stamped 17. An
			// event stamped 23 resets it even if its clock is older. IDs are
			// not commit-ordered; the sweep repairs any mismatch, including
			// when the live device has a smaller ID whose events are dropped.
			if _, err := deleteProjectionChildren(tdb, row.DeviceToken, true, time.Time{}); err != nil {
				return false, false, err
			}
			blank := blankDeviceState(row.DeviceToken)
			blank.Model, blank.TenantId = row.Model, row.TenantId
			blank.Incarnation = eventIncarnation(u.Incarnation)
			*row = *blank
			// Conflict arms never change a stamp. This is the sole event
			// reset path, protected by the parent's existing row lock.
			result := tdb.Model(&DeviceState{}).Where("device_token = ?", row.DeviceToken).
				UpdateColumn("incarnation", row.Incarnation)
			if result.Error != nil {
				return false, false, result.Error
			}
			noteProjectionParentWrites(tdb.Statement.Context, result.RowsAffected)
			reset = true
			accepted = nil // earlier updates in this batch belonged to the old row
		}
		applyEvent(row, storedTime(u.OccurredAt), storedTransition(u.Presence), u.Identity)
		accepted = append(accepted, i)
	}
	devices[row.DeviceToken] = accepted
	return !reflect.DeepEqual(before, *row), reset, nil
}

// writeLockedStates folds and writes back the locked rows, and returns the devices whose live
// view this transaction began — fresh names the rows it created — with the incarnation each
// row commits with (settlePendingOwnership).
func writeLockedStates(tdb *gorm.DB, rows []DeviceState, devices map[string][]int, updates []ProjectionUpdate,
	fresh map[string]bool) (map[string]sql.NullInt64, error) {
	var began map[string]sql.NullInt64
	changed := rows[:0]
	for i := range rows {
		dirty, reset, err := foldIncarnations(tdb, &rows[i], devices, updates)
		if err != nil {
			return nil, err
		}
		if reset || fresh[rows[i].DeviceToken] {
			if began == nil {
				began = map[string]sql.NullInt64{}
			}
			began[rows[i].DeviceToken] = rows[i].Incarnation
		}
		if dirty {
			changed = append(changed, rows[i])
		}
	}
	return began, writeFoldedStates(tdb, changed)
}

// foldNew is the row a device with no row ends up with: its first update creates it
// (newDeviceState) and the rest fold into it (applyEvent).
func foldNew(tok string, idx []int, updates []ProjectionUpdate) *DeviceState {
	first := updates[idx[0]]
	row := newDeviceState(tok, storedTime(first.OccurredAt), storedTransition(first.Presence), first.Identity)
	row.Incarnation = eventIncarnation(first.Incarnation)
	foldInto(row, idx[1:], updates)
	return row
}

// mergeHeartbeats is mergeTenantBatch's path for a tenant batch with NO presence claim: ONE
// INSERT … ON CONFLICT DO UPDATE writes every device's row.
//
//   - A device with no row is inserted as foldNew builds it, in Go: the insert arm IS
//     newDeviceState and applyEvent, so first sight needs no lock read and no per-device insert,
//     and two writers racing to create a row fold into each other instead of one losing.
//   - A device with a row takes deviceStateHeartbeat's SET — unless heartbeatGuard excludes it, in which
//     case the statement locks the row and leaves it alone.
//
// The statement takes each row in token order (the VALUES order) — a new row by inserting it,
// an existing one by its conflict arm's lock, at the same point of the walk — exactly as the
// locked path's lockOrCreate does, so the two paths take device_states in one order (see "THE
// LOCK ORDER" on MergeProjectionBatch). A redelivered event changes nothing (the activity
// advance is monotone and the identity already equal).
//
// When the statement wrote fewer rows than it was given, some device was excluded: it is an
// inferred-dead device or an incarnation mismatch. All batch parents are already locked
// by this transaction. The fallback reads all of them, filters stale updates and resets
// older incarnations before folding. Re-folding rows SQL already handled is idempotent.
//
// A soft-deleted row would be updated and left deleted, as the latest-value upserts would;
// nothing soft-deletes these rows.
//
// Every VALUES row evaluates the id default, so a row that takes the conflict arm still consumes
// a value of device_states' own sequence (one per device per batch; the latest-value upserts
// already do the same). Nothing reads the ids as dense — they are row identities and a keyset
// cursor, both gap-tolerant — and a bigint sequence outlasts any event rate. Naming the id in
// VALUES would avoid it only for rows already known, which is the read this path exists to skip.
func mergeHeartbeats(tdb *gorm.DB, tokens []string, devices map[string][]int, updates []ProjectionUpdate) error {
	rows := make([]DeviceState, len(tokens))
	for i, tok := range tokens {
		rows[i] = *foldNew(tok, devices[tok], updates)
	}
	written, fresh, err := upsertDeviceStatesFresh(tdb, deviceStateHeartbeat, rows)
	if err != nil {
		return err
	}
	var began map[string]sql.NullInt64
	if written < int64(len(rows)) {
		if began, err = foldSkipped(tdb, tokens, devices, updates, fresh); err != nil {
			return err
		}
	} else if len(fresh) != 0 {
		// Every device of a heartbeat batch has one incarnation, so a row it created
		// commits with its first update's.
		began = make(map[string]sql.NullInt64, len(fresh))
		for tok := range fresh {
			began[tok] = eventIncarnation(updates[devices[tok][0]].Incarnation)
		}
	}
	if _, err := settlePendingOwnership(tdb, began); err != nil {
		return err
	}
	return writeLatest(tdb, tokens, devices, updates)
}

// foldSkipped is mergeHeartbeats' fallback for resurrection and incarnation mismatches.
// Read all batch parents, already held by the upsert, so this acquires no new locks.
// The filtered device indexes also govern writeLatest: stale events write no children.
func foldSkipped(tdb *gorm.DB, tokens []string, devices map[string][]int, updates []ProjectionUpdate,
	fresh map[string]bool) (map[string]sql.NullInt64, error) {
	sel, err := foldSelect(tdb)
	if err != nil {
		return nil, err
	}
	var skipped []DeviceState
	if err := tdb.Clauses(clause.Locking{Strength: "UPDATE"}).Select(sel).
		Where("device_token IN ?", tokens).
		Order("device_token").Find(&skipped).Error; err != nil {
		return nil, err
	}
	return writeLockedStates(tdb, skipped, devices, updates, fresh)
}

// storedVerticalAccuracy is the vertical error a row states. The columns keep four decimals:
// the error is rounded up to them and first takes in how far rounding moves the elevation, so
// the stored range always covers the reported one.
func storedVerticalAccuracy(vertical, elevation sql.NullFloat64) sql.NullFloat64 {
	if !vertical.Valid {
		return vertical
	}
	units := func(v float64) *big.Rat { // Exact from the decimal spelling, as numeric reads it.
		r, ok := new(big.Rat).SetString(strconv.FormatFloat(v, 'f', -1, 64))
		if !ok {
			return new(big.Rat) // Not reached: the decoder refuses what is not finite.
		}
		return r.Mul(r, big.NewRat(10_000, 1))
	}
	floor := func(r *big.Rat) *big.Rat { return new(big.Rat).SetInt(new(big.Int).Div(r.Num(), r.Denom())) }

	total := units(vertical.Float64)
	if elevation.Valid {
		// The distance to the nearest unit; which way a half goes does not matter.
		e := units(elevation.Float64)
		moved := e.Sub(e, floor(e))
		if other := new(big.Rat).Sub(big.NewRat(1, 1), moved); other.Cmp(moved) < 0 {
			moved = other
		}
		total.Add(total, moved)
	}
	up := floor(total)
	if up.Cmp(total) < 0 {
		up.Add(up, big.NewRat(1, 1))
	}
	stored, _ := up.Quo(up, big.NewRat(10_000, 1)).Float64()
	return sql.NullFloat64{Float64: stored, Valid: true}
}
