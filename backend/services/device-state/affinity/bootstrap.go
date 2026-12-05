// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// ProtocolVersion is the affinity protocol a marker binds. A pod refuses a marker of another
// protocol, so a later protocol cannot be served by a build that does not speak it.
const ProtocolVersion = 1

// OwnerRoleName is the login the affinity bootstrap job migrates as: the device-state schema's
// owner on an affinity instance. It is neither the instance login (which v1.12 and `off` pods
// use, with access limited to tenant purge writes) nor the runtime login, and its
// credential is mounted only into the bootstrap job, never into a serving pod. It is
// <instance>_device-state-owner: an area-login name (rdb.AreaRoleName) whose suffix holds no
// underscore, so dcctl provisions, sizes, admits and drops it with the instance's other area logins,
// and its Secret, dci-<instance>-rdb-device-state-owner, is a valid object name.
func OwnerRoleName(instance string) string { return rdb.AreaRoleName(instance, OwnerLoginKey) }

// OwnerLoginKey is the owner login's key among the instance's area logins: in its role name, its
// Secret's name, and instance.areaDatabaseSecrets.
const OwnerLoginKey = Schema + "-owner"

// RuntimeRoleName is the login an `on` pod serves as: rdb.AreaRoleName, verify-only, owning
// nothing and holding exactly RuntimeGrants.
func RuntimeRoleName(instance string) string { return rdb.AreaRoleName(instance, Schema) }

var (
	readWrite  = []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate, rdb.PrivDelete}
	readUpsert = []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate}
)

// RuntimeGrants is the manifest of what an `on` pod's runtime login may do, table by table. The
// bootstrap job applies it after the chain (rdb.RunMigrate); the pod verifies it at startup and
// refuses anything more.
//
//   - the three every verify-only area needs: the migration table (SELECT), the audit journal
//     (INSERT, SELECT, its sequence) and the erasure fence (SELECT);
//   - the projection tables: row access, with their sequences;
//   - the bootstrap marker: SELECT ONLY. The marker is the owner's word about the instance, and a
//     login that could rewrite it could make a pod bind to whatever it wrote;
//   - the lease, progress and checkpoint tables: SELECT, INSERT, UPDATE (a lease is released by
//     clearing it, and its generation must never restart, so there is no DELETE);
//   - the two tenant ledgers: SELECT, INSERT, and DELETE on the dedup ledger for its pruning.
//
// 🔴 A table the chain adds needs its entry in the same change: a table with none gets no grant,
// so it fails at first use rather than running over-privileged. And an existing table's grants
// change over two releases, never one, because a newer job re-grants under older pods.
var RuntimeGrants = []rdb.Grant{
	{Table: rdb.MigrationTableName(Schema), Privs: []rdb.Priv{rdb.PrivSelect}},
	{Table: "audit_events", Privs: []rdb.Priv{rdb.PrivInsert, rdb.PrivSelect}, Sequences: true},
	{Table: rdb.FenceTable, Privs: []rdb.Priv{rdb.PrivSelect}},
	{Table: "device_states", Privs: readWrite, Sequences: true},
	{Table: "dropped_measurements", Privs: readWrite, Sequences: true},
	{Table: "latest_locations", Privs: readWrite, Sequences: true},
	{Table: "latest_measurements", Privs: readWrite, Sequences: true},
	{Table: "latest_measurement_texts", Privs: readWrite},
	{Table: "projection_affinity_bootstrap", Privs: []rdb.Priv{rdb.PrivSelect}},
	{Table: "projection_affinity_worker_leases", Privs: readWrite},
	{Table: "projection_affinity_bucket_leases", Privs: readUpsert},
	{Table: "projection_affinity_relay_leases", Privs: readUpsert},
	{Table: "projection_affinity_relay_progress", Privs: readUpsert},
	{Table: "projection_affinity_bucket_checkpoints", Privs: readUpsert},
	{Table: "projection_affinity_source_dedup", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivDelete}},
	{Table: "projection_affinity_source_dispositions", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert}},
}

const markerTable = `"device-state".projection_affinity_bootstrap`

// Marker is the owner-written row that makes an instance an affinity instance. It binds the
// instance, the protocol, the routing and the topology and initial source positions the relay
// starts from. Topology and SourcePositions are JSON objects; their contents are the relay's.
type Marker struct {
	Instance        string
	Topology        json.RawMessage
	SourcePositions json.RawMessage
}

var (
	// ErrNotBootstrapped: the instance has no affinity bootstrap marker.
	ErrNotBootstrapped = errors.New("the affinity bootstrap marker is missing")
	// ErrMarkerMismatch: a marker exists and binds something other than what was asked.
	ErrMarkerMismatch = errors.New("the affinity bootstrap marker does not match")
)

func jsonObject(name string, raw json.RawMessage) (json.RawMessage, error) {
	var obj map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if !json.Valid(raw) || decoder.Decode(&obj) != nil || obj == nil {
		return nil, fmt.Errorf("affinity: the marker's %s must be a JSON object", name)
	}
	return json.Marshal(obj)
}

type markerRow struct {
	InstanceID      string
	ProtocolVersion int
	RoutingVersion  int
	BucketCount     int
	Topology        string
	SourcePositions string
	Database        string
}

func readMarker(db *gorm.DB) ([]markerRow, error) {
	var rows []markerRow
	err := db.Raw(`SELECT instance_id, protocol_version, routing_version, bucket_count, topology::text AS topology, ` +
		`source_positions::text AS source_positions, current_database() AS database FROM ` + markerTable).Scan(&rows).Error
	return rows, err
}

// mismatch names the first field of the row that is not this build's or this instance's.
func (r markerRow) mismatch(instance string) string {
	switch {
	case r.InstanceID != instance:
		return fmt.Sprintf("it binds instance %q, not %q", r.InstanceID, instance)
	case r.Database != instance:
		return fmt.Sprintf("it lives in database %q, not the instance's own %q", r.Database, instance)
	case r.ProtocolVersion != ProtocolVersion:
		return fmt.Sprintf("it binds protocol version %d; this build speaks %d", r.ProtocolVersion, ProtocolVersion)
	case r.RoutingVersion != RoutingVersion || r.BucketCount != BucketCount:
		return fmt.Sprintf("it binds routing v%d with %d buckets; this build routes v%d with %d",
			r.RoutingVersion, r.BucketCount, RoutingVersion, BucketCount)
	}
	return ""
}

// WriteMarker records m as the instance's marker, as the schema owner (the bootstrap job). It is
// idempotent: a marker that already binds exactly m is accepted, and one that binds anything else
// is refused (ErrMarkerMismatch), never rewritten.
func WriteMarker(ctx context.Context, owner *gorm.DB, m Marker) error {
	if m.Instance == "" {
		return errors.New("affinity: the marker needs the instance id")
	}
	topology, err := jsonObject("topology", m.Topology)
	if err != nil {
		return err
	}
	positions, err := jsonObject("source positions", m.SourcePositions)
	if err != nil {
		return err
	}
	db := owner.WithContext(ctx)
	if err := db.Exec(`INSERT INTO `+markerTable+` (instance_id, protocol_version, routing_version, bucket_count, `+
		`topology, source_positions) VALUES (?, ?, ?, ?, ?::jsonb, ?::jsonb) ON CONFLICT (singleton) DO NOTHING`,
		m.Instance, ProtocolVersion, RoutingVersion, BucketCount, string(topology), string(positions)).Error; err != nil {
		return fmt.Errorf("affinity: writing the bootstrap marker: %w", err)
	}
	rows, err := readMarker(db)
	if err != nil {
		return fmt.Errorf("affinity: reading back the bootstrap marker: %w", err)
	}
	if len(rows) != 1 {
		return fmt.Errorf("affinity: the bootstrap marker read back %d rows", len(rows))
	}
	if why := rows[0].mismatch(m.Instance); why != "" {
		return fmt.Errorf("%w: %s; the bootstrap job does not rewrite a marker", ErrMarkerMismatch, why)
	}
	if !jsonEqual(rows[0].Topology, topology) || !jsonEqual(rows[0].SourcePositions, positions) {
		if err := verifyRelaySourcePositions(rows[0].SourcePositions, positions); errors.Is(err, ErrRelaySourceRecreated) {
			return fmt.Errorf("%w: %w", ErrMarkerMismatch, err)
		}
		return fmt.Errorf("%w: it binds another topology or other source positions; the bootstrap job does "+
			"not rewrite a marker", ErrMarkerMismatch)
	}
	return nil
}

func jsonEqual(stored string, want json.RawMessage) bool {
	norm, err := jsonObject("stored", json.RawMessage(stored))
	return err == nil && bytes.Equal(norm, want)
}

// VerifyMarker refuses unless the instance's marker exists and binds this instance, its own
// database, this build's protocol and this build's routing, and unless db's login cannot change
// it: the marker is the owner's word, and a pod that could rewrite it could bind to anything.
func VerifyMarker(ctx context.Context, db *gorm.DB, instance string) error {
	db = db.WithContext(ctx)
	rows, err := readMarker(db)
	if err != nil {
		return fmt.Errorf("projection.deviceAffinity=on refused: cannot read the affinity bootstrap marker: %w", err)
	}
	if len(rows) == 0 {
		return fmt.Errorf("projection.deviceAffinity=on refused: %w: run the affinity bootstrap job, as %s, "+
			"before any device-state pod starts", ErrNotBootstrapped, OwnerRoleName(instance))
	}
	if why := rows[0].mismatch(instance); why != "" {
		return fmt.Errorf("projection.deviceAffinity=on refused: %w: %s", ErrMarkerMismatch, why)
	}
	var writable []string
	if err := db.Raw(`SELECT priv FROM (VALUES (?::regclass)) AS marker(relid) `+
		`CROSS JOIN unnest(ARRAY['INSERT', 'UPDATE', 'DELETE', 'TRUNCATE']) AS priv `+
		`WHERE CASE WHEN priv IN ('INSERT', 'UPDATE') THEN has_any_column_privilege(current_user, marker.relid, priv) `+
		`ELSE has_table_privilege(current_user, marker.relid, priv) END ORDER BY priv`, markerTable).Scan(&writable).Error; err != nil {
		return fmt.Errorf("projection.deviceAffinity=on refused: cannot read this login's access to the marker: %w", err)
	}
	if len(writable) > 0 {
		return fmt.Errorf("projection.deviceAffinity=on refused: this pod's own login can %v the bootstrap marker, "+
			"which only its owner, %s, may write", writable, OwnerRoleName(instance))
	}
	return nil
}

// VerifyStartup is everything an `on` pod checks in the database before it binds a reader,
// starts a mutator or becomes ready, and again whenever it reconnects: the marker, then the
// exclusion of the legacy role. The runtime login's own privileges are verified before this, by
// the verify-only relational manager.
func VerifyStartup(ctx context.Context, db *gorm.DB, instance, legacy string) error {
	if err := VerifyMarker(ctx, db, instance); err != nil {
		return err
	}
	return VerifyExclusion(ctx, db, legacy)
}

// Bootstrap is the affinity bootstrap job's body. Run as the schema owner (OwnerRoleName): migrate
// runs the chain and applies RuntimeGrants to the runtime login (rdb.RunMigrate); open then
// returns a connection as the same owner, on which the job confirms it owns the schema, writes
// the marker and, last, proves the exclusion, so a mis-provisioned instance fails here, in the
// job, rather than at its first pod.
//
// login is the job's own login. Bootstrap refuses, BEFORE migrating, when it is the legacy role
// or the runtime login: a schema the instance login owns is a schema every v1.12 pod can write,
// and one the runtime login owns is one an `on` pod can rewrite the marker of.
func Bootstrap(ctx context.Context, migrate func(context.Context) error, open func(context.Context) (*gorm.DB, func(), error),
	m Marker, login, legacy string) error {
	if m.Instance == "" || login == "" || legacy == "" {
		return errors.New("affinity bootstrap: the instance, the job's login and the legacy role must all be named")
	}
	if login == legacy {
		return fmt.Errorf("affinity bootstrap: refusing to run as the legacy instance login %q; the job runs as %s",
			legacy, OwnerRoleName(m.Instance))
	}
	if login == RuntimeRoleName(m.Instance) {
		return fmt.Errorf("affinity bootstrap: refusing to run as the runtime login %q; the job runs as %s",
			login, OwnerRoleName(m.Instance))
	}
	if err := migrate(ctx); err != nil {
		return fmt.Errorf("affinity bootstrap: migrating as the schema owner: %w (a schema another role "+
			"already owns, such as the instance login's on a legacy-written instance, is not bootstrapped "+
			"by this job: that is the live cutover)", err)
	}
	db, done, err := open(ctx)
	if err != nil {
		return fmt.Errorf("affinity bootstrap: %w", err)
	}
	defer done()
	db = db.WithContext(ctx)
	var who []struct {
		Login string
		Owner string
	}
	if err := db.Raw(`SELECT current_user AS login, pg_get_userbyid(n.nspowner) AS owner `+
		`FROM pg_namespace n WHERE n.nspname = ?`, Schema).Scan(&who).Error; err != nil {
		return fmt.Errorf("affinity bootstrap: reading the schema's owner: %w", err)
	}
	if len(who) != 1 {
		return fmt.Errorf("affinity bootstrap: schema %q does not exist after the migration", Schema)
	}
	if who[0].Login != login || who[0].Owner != login {
		return fmt.Errorf("affinity bootstrap: schema %q is owned by %q and this session is %q; both must be "+
			"the job's login %q", Schema, who[0].Owner, who[0].Login, login)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := rdb.InstallAffinityPurge(tx, legacy); err != nil {
			return err
		}
		if err := WriteMarker(ctx, tx, m); err != nil {
			return err
		}
		return VerifyExclusion(ctx, tx, legacy)
	}); err != nil {
		return fmt.Errorf("affinity bootstrap: %w", err)
	}
	return nil
}
