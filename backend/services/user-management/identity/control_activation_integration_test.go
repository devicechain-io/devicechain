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
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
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
	left, right := connect(), connect()
	cfg := rootKeyConfig(t)
	lm, ls := keysTestManager(t, left.Database, cfg)
	rm, rs := keysTestManager(t, right.Database, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// Queue both replicas behind a third session's lock while the table is
	// empty. The second must see the first replica's committed key.
	sys := left.DB(core.WithSystemContext(ctx))
	blocker := sys.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec("LOCK TABLE iam_control_activation_signing_keys IN SHARE ROW EXCLUSIVE MODE").Error)
	results := make(chan error, 2)
	go func() {
		_, err := OpenActivationSigner(ctx, lm.db, ls)
		results <- err
	}()
	go func() {
		_, err := OpenActivationSigner(ctx, rm.db, rs)
		results <- err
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

	checkActivationWrongRoot(t, lm.db, rows[0].KeyID)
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
	signer, err := OpenActivationSigner(ctx, upgraded, store)
	require.NoError(t, err)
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
	signer, err = OpenActivationSigner(ctx, upgraded, store)
	require.NoError(t, err)
	payload, err := signer.Verify(signer.database(ctx), controljournal.PurposeStoredReceipt, evidence)
	require.NoError(t, err)
	require.Equal(t, "statement", string(payload))
	var keys, active int64
	require.NoError(t, signer.database(ctx).Model(&activationSigningKey{}).Count(&keys).Error)
	require.NoError(t, signer.database(ctx).Model(&activationSigningKey{}).Where("active").Count(&active).Error)
	require.EqualValues(t, 2, keys)
	require.EqualValues(t, 1, active)
	require.Equal(t, 2, len(storedSecrets(t, signer.database(ctx))), "one sealed half for each signer")
}
