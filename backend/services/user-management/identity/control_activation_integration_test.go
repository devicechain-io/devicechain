// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package identity

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	dispatchidentity "github.com/devicechain-io/dc-microservice/handoff/identity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func activationPostgres(t *testing.T) func() *rdb.RdbManager {
	t.Helper()
	connect := activationPostgresChain(t)
	return func() *rdb.RdbManager { return connect(schema.Migrations) }
}

func activationPostgresChain(t *testing.T) func([]*gormigrate.Migration) *rdb.RdbManager {
	t.Helper()
	host := "127.0.0.1"
	if configured := os.Getenv("DC_IT_PGHOST"); configured != "" {
		host = configured
	}
	port := 5432
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		var err error
		port, err = strconv.Atoi(raw)
		require.NoError(t, err)
	}
	instance := fmt.Sprintf("umact%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, "postgres", "postgres", instance, ""))
	return func(chain []*gormigrate.Migration) *rdb.RdbManager {
		mgr := &rdb.RdbManager{
			Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "user-management"},
			Migrations:   chain,
			InstanceConfig: config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]any{
				"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
			}},
		}
		require.NoError(t, mgr.ExecuteInitialize(t.Context()))
		pool, err := mgr.Database.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = pool.Close() })
		var major int
		require.NoError(t, mgr.Database.Raw("SELECT current_setting('server_version_num')::int / 10000").Scan(&major).Error)
		require.Contains(t, []int{16, 17}, major)
		if want := os.Getenv("DC_IT_PGMAJOR"); want != "" {
			require.Equal(t, want, strconv.Itoa(major))
		}
		return mgr
	}
}

func TestClaimsV20ActivationSignerFirstKeyPostgres(t *testing.T) {
	connect := activationPostgres(t)
	// Under repeatable read the second replica would look for a key in a snapshot from
	// before the first one's commit, so the signer must not inherit this default.
	var name string
	first := connect().Database
	require.NoError(t, first.Raw("SELECT current_database()").Scan(&name).Error)
	require.NoError(t, first.Exec(`ALTER DATABASE "`+name+`" SET default_transaction_isolation = 'repeatable read'`).Error)
	left, right := connect(), connect()
	var isolation string
	require.NoError(t, left.Database.Raw("SHOW default_transaction_isolation").Scan(&isolation).Error)
	require.Equal(t, "repeatable read", isolation)
	cfg := rootKeyConfig(t)
	lm, ls := keysTestManager(t, left.Database, cfg)
	rm, rs := keysTestManager(t, right.Database, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	// Queue both replicas behind a third session's lock while the table is
	// empty. The second must see the first replica's committed key.
	sys := left.DB(core.WithSystemContext(ctx))
	blocker := sys.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec("LOCK TABLE iam_control_activation_signing_keys IN SHARE ROW EXCLUSIVE MODE").Error)
	results := make(chan error, 2)
	inventory := func(context.Context) (map[string][]claimreadiness.Writer, error) {
		writers := thisRelease().Writers
		writers[controljournal.CommandDelivery] = []claimreadiness.Writer{{Name: "cd-unready", ExpectedArea: true}}
		return writers, nil
	}
	go func() {
		results <- claimreadiness.BootstrapSigner(ctx, inventory, NewActivationSigner(lm.db, ls).Mint)
	}()
	go func() {
		results <- claimreadiness.BootstrapSigner(ctx, inventory, NewActivationSigner(rm.db, rs).Mint)
	}()
	require.Eventually(t, func() bool {
		var waiting int
		return blocker.Raw(`SELECT count(*) FROM pg_locks
			WHERE relation = 'iam_control_activation_signing_keys'::regclass
			AND mode = 'ShareRowExclusiveLock' AND NOT granted`).Scan(&waiting).Error == nil && waiting == 2
	}, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, blocker.Commit().Error)
	require.NoError(t, <-results)
	require.NoError(t, <-results)
	var rows []activationSigningKey
	require.NoError(t, sys.Find(&rows).Error)
	require.Equal(t, 1, len(rows)) // a count only: never print the rows
	require.True(t, rows[0].Active)
	require.Len(t, storedSecrets(t, sys), 1)
	restarted := NewActivationSigner(rm.db, rs)
	require.NoError(t, claimreadiness.BootstrapSigner(ctx, func(context.Context) (map[string][]claimreadiness.Writer, error) {
		return nil, fmt.Errorf("Kubernetes unavailable on restart")
	}, restarted.Mint))
	require.EqualValues(t, 1, keyCount(t, restarted))

	checkActivationWrongRoot(t, lm.db, func(s *ActivationSigner) error {
		err := s.Check(ctx)
		require.ErrorContains(t, err, rows[0].KeyID)
		return err
	})

	// The wait for the registry lock is bounded, and a lock let go within it is retried.
	signer := NewActivationSigner(lm.db, ls)
	for name, hold := range map[string]time.Duration{"kept": time.Minute, "let go": activationKeyLockWait + activationKeyLockWait/2} {
		holder := sys.Begin()
		require.NoError(t, holder.Error)
		require.NoError(t, holder.Exec("LOCK TABLE iam_control_activation_signing_keys IN SHARE ROW EXCLUSIVE MODE").Error)
		released := time.AfterFunc(hold, func() { holder.Rollback() })
		_, err := signer.Rotate(ctx)
		if name == "kept" {
			require.True(t, rdb.IsLockNotAvailable(err), "want a lock timeout, got %v", err)
			require.NoError(t, signer.Check(ctx), "a reader never waits for the writer's lock")
			require.True(t, released.Stop())
			require.NoError(t, holder.Rollback().Error)
			continue
		}
		require.NoError(t, err)
	}
}

// The database keeps every published key, and replaying the migration neither waits long for
// a lock nor follows the session's search path.
func TestClaimsV20ActivationSignerRegistryPostgres(t *testing.T) {
	connect := activationPostgres(t)
	mgr := connect()
	_, store := keysTestManager(t, mgr.Database, rootKeyConfig(t))
	signer := mintedSigner(t, mgr, store)
	db := registry(t.Context(), signer)
	for _, stmt := range []string{
		"DELETE FROM iam_control_activation_signing_keys", "TRUNCATE iam_control_activation_signing_keys",
		"UPDATE iam_control_activation_signing_keys SET key_id = repeat('a', 64)",
		"UPDATE iam_control_activation_signing_keys SET public_key = decode(repeat('ab', 32), 'hex')",
		"INSERT INTO iam_control_activation_signing_keys (key_id, public_key, active) VALUES (repeat('a', 63), decode(repeat('ab', 32), 'hex'), FALSE)",
		"INSERT INTO iam_control_activation_signing_keys (key_id, public_key, active) VALUES (repeat('a', 64), decode(repeat('ab', 31), 'hex'), FALSE)",
		"INSERT INTO iam_control_activation_signing_keys VALUES (repeat('b', 64), decode(repeat('ab', 32), 'hex'), FALSE, 'acme')",
	} {
		require.Equal(t, "23514", rdb.SQLState(db.Exec(stmt).Error), stmt)
	}

	// A tenant purge runs this statement on every table with a tenant column.
	require.NoError(t, db.Exec("DELETE FROM iam_control_activation_signing_keys WHERE tenant_id = 'acme'").Error)

	holder := db.Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	require.NoError(t, holder.Exec("LOCK TABLE iam_control_activation_signing_keys IN ACCESS EXCLUSIVE MODE").Error)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err := schema.NewControlSignerV20().Migrate(registry(ctx, signer))
	require.True(t, rdb.IsLockNotAvailable(err), "want a lock timeout, got %v", err)
	require.NoError(t, holder.Rollback().Error)

	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		if err := conn.Exec("SET search_path = public").Error; err != nil {
			return err
		}
		defer conn.Exec("RESET search_path")
		return schema.NewControlSignerV20().Migrate(conn)
	}))
	var stray bool
	require.NoError(t, db.Raw("SELECT to_regclass('public.iam_control_activation_signing_keys') IS NOT NULL").Scan(&stray).Error)
	require.False(t, stray)
	require.NoError(t, signer.Check(t.Context()))
}

func TestClaimsV20ActivationSignerJournalPostgres(t *testing.T) {
	connect := activationPostgres(t)
	db := connect().Database
	sys := db.WithContext(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec(`INSERT INTO iam_control_activation_requests
		(tenant_id,incarnation,placement_group,placement_epoch,epoch,revision,request_id,target,
		expected_revision,expected_effective_revision,request_hash,actor,reason,phase,proof_round,
		lease_generation,created_at,updated_at)
		VALUES ('signer-fixture',1,0,0,1,2,'replay','SHADOW',0,1,decode(repeat('ab',32),'hex'),
		'operator','test','RELEASE',1,0,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`).Error)
	journal := func(db *gorm.DB, evidence []byte, purpose controljournal.ActivationPurpose) []byte {
		kind, owner, floor := "ACK", "device-management", any(0)
		if purpose == controljournal.PurposeReleaseAuthorization {
			kind, owner, floor = "RELEASE", "user-management", nil
		}
		if evidence != nil {
			digest := sha256.Sum256(evidence)
			require.NoError(t, db.Exec(`INSERT INTO iam_control_activation_receipts
				(tenant_id,incarnation,placement_group,placement_epoch,epoch,revision,request_id,target,
				proof_round,owner,subject,kind,erasure_epoch,census_hash,evidence_hash,evidence,observed_at,created_at)
				VALUES ('signer-fixture',1,0,0,1,2,'replay','SHADOW',1,?,'store',?,?,
				decode(repeat('ab',32),'hex'),?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`,
				owner, kind, floor, digest[:], evidence).Error)
			return nil
		}
		var persisted struct {
			Evidence, EvidenceHash []byte
		}
		require.NoError(t, db.Table("iam_control_activation_receipts").
			Select("evidence, evidence_hash").Where("tenant_id = ? AND epoch = ? AND kind = ?", "signer-fixture", 1, kind).
			Take(&persisted).Error)
		digest := sha256.Sum256(persisted.Evidence)
		require.Equal(t, digest[:], persisted.EvidenceHash)
		return persisted.Evidence
	}
	checkActivationKeyEscrowRestart(t, db, func(db *gorm.DB) *gorm.DB {
		pool, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, pool.Close())
		return connect().Database
	}, journal)
}

// A v1.18 pod restarts beside this schema and rotates its JWT key. Its chain ends before the
// first claims journal migration. Its JWT key and secret store code is this build's, which is
// unchanged since v1.18.0. It must start, and must leave the activation key alone; this build
// must leave its JWT key alone.
func TestClaimsV20ActivationSignerOldPodPostgres(t *testing.T) {
	connect := activationPostgresChain(t)
	end := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270405000101" })
	require.Positive(t, end)
	cfg, ctx := rootKeyConfig(t), t.Context()
	released := schema.Migrations[:end]
	oldPod, _ := keysTestManager(t, connect(released).Database, cfg)
	jwt, err := oldPod.loadSigningKeysLocked(ctx)
	require.NoError(t, err)

	upgraded := connect(schema.Migrations)
	_, store := keysTestManager(t, upgraded.Database, cfg)
	// This build starts beside the old pod and leaves the registry empty.
	signer := NewActivationSigner(upgraded, store)
	require.NoError(t, signer.Check(ctx))
	require.ErrorIs(t, signer.Active(ctx), claimreadiness.ErrNoKey)
	require.Zero(t, keyCount(t, signer))
	require.NoError(t, signer.Mint(ctx, thisRelease()))
	require.NoError(t, signer.Active(ctx))
	evidence, err := signer.Sign(ctx, controljournal.PurposeStoredReceipt, []byte("statement"))
	require.NoError(t, err)
	_, err = signer.Rotate(ctx)
	require.NoError(t, err)

	oldPod, _ = keysTestManager(t, connect(released).Database, cfg)
	loaded, err := oldPod.loadSigningKeysLocked(ctx)
	require.NoError(t, err)
	require.True(t, jwt.active.Equal(loaded.active), "the old pod signs with the key it had")
	now := time.Now().UTC()
	for range 2 {
		now = now.Add(2 * time.Hour)
		oldPod.now = func() time.Time { return now }
		_, err = oldPod.rotateSigningKeyLocked(ctx, time.Hour)
		require.NoError(t, err)
	}

	_, store = keysTestManager(t, upgraded.Database, cfg)
	signer = NewActivationSigner(upgraded, store)
	require.NoError(t, signer.Check(ctx))
	payload, err := signer.Verify(registry(ctx, signer), controljournal.PurposeStoredReceipt, evidence)
	require.NoError(t, err)
	require.Equal(t, "statement", string(payload))
	var keys, active int64
	require.NoError(t, registry(ctx, signer).Model(&activationSigningKey{}).Count(&keys).Error)
	require.NoError(t, registry(ctx, signer).Model(&activationSigningKey{}).Where("active").Count(&active).Error)
	require.EqualValues(t, 2, keys)
	require.EqualValues(t, 1, active)
	require.Equal(t, 2, len(storedSecrets(t, registry(ctx, signer))), "one sealed half for each signer")
}

func TestDispatchTenantLockPostgres(t *testing.T) {
	db := activationPostgres(t)().Database
	f := dispatchOn(t, db)
	grant, req, _ := f.registered(t, f.boot)
	q := controljournal.DispatchRequest{DispatchTenant: controljournal.DispatchTenant{Tenant: f.scope.Tenant, Incarnation: f.scope.Incarnation, Audience: f.scope.Audience}, Operations: []handoff.Operation{f.scope.Operation}, Producer: req.Producer, Endorsement: grant.Endorsement}
	issue := func() error {
		_, err := f.manager.IssueReviewedDispatch(t.Context(), q, grant.Boot, grant.ValidUntil)
		return err
	}
	require.NoError(t, issue())
	tx := db.WithContext(core.WithSystemContext(t.Context())).Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Exec("UPDATE iam_tenants SET enabled=false WHERE id=?", q.Incarnation).Error)
	result := make(chan error, 1)
	go func() { result <- issue() }()
	require.Eventually(t, func() bool {
		var blocked bool
		return tx.Raw("SELECT EXISTS (SELECT FROM pg_stat_activity WHERE pg_backend_pid()=ANY(pg_blocking_pids(pid)))").Scan(&blocked).Error == nil && blocked
	}, time.Second, 10*time.Millisecond)
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, <-result, dispatchidentity.ErrWorkload)
}
