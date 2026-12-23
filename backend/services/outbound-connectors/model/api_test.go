// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
	"github.com/devicechain-io/dc-outbound-connectors/schema"
	"github.com/glebarez/sqlite"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func strp(s string) *string { return &s }

// testRootKey is a fixed 32-byte instance root key for the secret store in unit tests
// (never a real key). It only has to be 256-bit and stable across the test.
var testRootKey = []byte("0123456789abcdef0123456789abcdef")

// newTestApi spins up an in-memory sqlite database with the tenant-scope + token-grammar
// callbacks registered, the connector tables + the shared secrets table migrated, and an
// envelope-encrypting secret store over the same DB, so the CRUD path (including the
// credential round-trip) is exercised exactly as production does. It also creates the
// per-tenant partial unique token index the real migration creates (ADR-042 P1), so the
// token-uniqueness behavior runs against the real constraint, not a bare table.
func newTestApi(t *testing.T) *Api {
	t.Helper()
	return newTestApiDSN(t, ":memory:")
}

func newTestApiDSN(t *testing.T, dsn string) *Api {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, db.AutoMigrate(&Connector{}, &ConnectorVersion{}))
	require.NoError(t, rdb.CreateTenantTokenIndex(db, &Connector{}))
	require.NoError(t, schema.NewConnectorRenameSchema().Migrate(db))
	require.NoError(t, schema.NewConnectorRenameSchema().Migrate(db))
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	kek, err := secrets.NewInstanceKeyProvider(testRootKey)
	require.NoError(t, err)
	return NewApi(&rdb.RdbManager{Database: db}, secrets.NewStore(db, kek))
}

// secretValue resolves a connector's stored credential (looked up by token to get its
// immutable id, the secret's key) in the test's tenant context, or "" when none.
func secretValue(t *testing.T, api *Api, ctx context.Context, token string) string {
	t.Helper()
	found, err := api.ConnectorsByToken(ctx, []string{token})
	require.NoError(t, err)
	require.Len(t, found, 1)
	ref, err := ConnectorSecretRef(ctx, found[0].ID)
	require.NoError(t, err)
	value, err := api.Secrets.Resolve(ctx, ref)
	if errors.Is(err, secrets.ErrSecretNotFound) {
		return ""
	}
	require.NoError(t, err)
	return string(value)
}

const mqttConfig = `{"urls":["tcp://broker:1883"],"topic":"alerts"}`

// connectorEdit builds an update naming a new type and config and NOTHING else. Every
// other field — name, description, the write-only secret — is ABSENT, which under the
// three-state semantic means "leave it alone".
//
// 🔴 IT EXISTS TO KEEP WHAT A TEST LEAVES ABSENT VISIBLE. Under the full-replace input
// these call sites restated `token` and every field they were not exercising, because
// omitting one CLEARED it. The two readings now differ, and a helper naming the one
// shape that dominates this file means a call site doing anything more has to spell the
// literal out — so the extra field is the thing that stands out.
func connectorEdit(connectorType ConnectorType, config string) *ConnectorUpdateRequest {
	return &ConnectorUpdateRequest{
		Type:   dcgraphql.OptionalStringOf(string(connectorType)),
		Config: dcgraphql.OptionalStringOf(config),
	}
}

// TestConnectorCrud exercises create -> read -> update -> delete.
func TestConnectorCrud(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	created, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token:  "pager",
		Name:   strp("Ops pager"),
		Type:   string(ConnectorTypeMQTT),
		Config: mqttConfig,
	})
	require.NoError(t, err)
	assert.Equal(t, "pager", created.Token)
	assert.Equal(t, "mqtt", created.Type)

	found, err := api.ConnectorsByToken(ctx, []string{"pager"})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.JSONEq(t, mqttConfig, string(found[0].Config))

	// A partial update naming type + config re-points the draft.
	_, err = api.UpdateConnector(ctx, "pager",
		connectorEdit(ConnectorTypeKafka, `{"addresses":["k:9092"],"topic":"t"}`), nil)
	require.NoError(t, err)
	found, err = api.ConnectorsByToken(ctx, []string{"pager"})
	require.NoError(t, err)
	assert.Equal(t, "kafka", found[0].Type)

	deleted, err := api.DeleteConnector(ctx, "pager")
	require.NoError(t, err)
	assert.True(t, deleted)
	found, err = api.ConnectorsByToken(ctx, []string{"pager"})
	require.NoError(t, err)
	assert.Len(t, found, 0)
}

func TestDeleteConnectorAfterConcurrentChange(t *testing.T) {
	for _, change := range []string{"delete", "rename", "delete and reuse"} {
		t.Run(change, func(t *testing.T) {
			api := newTestApi(t)
			ctx := core.WithTenant(context.Background(), "acme")
			req := &ConnectorCreateRequest{Token: "pager", Type: string(ConnectorTypeMQTT), Config: mqttConfig}
			_, err := api.CreateConnector(ctx, req)
			require.NoError(t, err)
			_, err = api.CreateConnector(core.WithTenant(ctx, "other"), req)
			require.NoError(t, err)

			// Let a second writer commit after the first resolved the token.
			fired := false
			require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:change", func(tx *gorm.DB) {
				if fired || tx.Statement.Table != "connectors" {
					return
				}
				fired = true
				if change == "rename" {
					_, err := api.RenameConnector(ctx, "pager", "renamed")
					require.NoError(t, err)
					return
				}
				deleted, err := api.DeleteConnector(ctx, "pager")
				require.NoError(t, err)
				require.True(t, deleted)
				if change == "delete and reuse" {
					_, err := api.CreateConnector(ctx, req)
					require.NoError(t, err)
				}
			}))
			deleted, err := api.DeleteConnector(ctx, "pager")
			require.True(t, fired)
			require.False(t, deleted)
			if change == "delete" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrConflict)
			}
		})
	}
}

func TestDeleteConnectorRetriesRolledBackDeadlock(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "pager", Type: string(ConnectorTypeMQTT), Config: mqttConfig})
	require.NoError(t, err)
	_, err = api.PublishConnector(ctx, "pager", nil, nil, "author", nil)
	require.NoError(t, err)
	// A v1.16 delete can hold the versions while waiting for our parent.
	// Abort after the parent DELETE so retrying only the failed statement cannot work.
	attempts := 0
	require.NoError(t, api.RDB.Database.Callback().Delete().Before("gorm:delete").Register("test:deadlock", func(tx *gorm.DB) {
		if tx.Statement.Table == "connector_versions" {
			attempts++
			if attempts == 1 {
				tx.AddError(&pgconn.PgError{Code: "40P01"})
			}
		}
	}))
	deleted, err := api.DeleteConnector(ctx, "pager")
	require.NoError(t, err)
	require.True(t, deleted)
	require.Equal(t, 2, attempts)
	found, err := api.ConnectorsByToken(ctx, []string{"pager"})
	require.NoError(t, err)
	require.Empty(t, found)
}

func TestRenameConnectorRejectsSourceRenameAndReuse(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	create := func() *ConnectorVersion {
		t.Helper()
		_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
			Token: "pager", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
		})
		require.NoError(t, err)
		v, err := api.PublishConnector(ctx, "pager", nil, nil, "author", nil)
		require.NoError(t, err)
		return v
	}
	a := create()
	var b *ConnectorVersion
	// Commit the competing rename and reuse after the original lookup.
	fired := false
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:reuse_source", func(tx *gorm.DB) {
		if fired || tx.Statement.Table != "connectors" {
			return
		}
		fired = true
		_, err := api.RenameConnector(ctx, "pager", "archived")
		require.NoError(t, err)
		b = create()
	}))

	got, err := api.RenameConnector(ctx, "pager", "alerts")
	require.NotNil(t, b)
	assert.ErrorIs(t, err, ErrConflict)
	assert.Nil(t, got)
	for token, want := range map[string]*ConnectorVersion{"archived": a, "pager": b} {
		v, err := api.LatestPublishedConnector(ctx, token)
		require.NoError(t, err, token)
		assert.Equal(t, want.ConnectorID, v.ConnectorID)
		assert.Equal(t, want.ID, v.ID)
	}
}

func TestRollbackReturnsTheConnectorItActuallyUpdated(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	a, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "pager", Type: string(ConnectorTypeMQTT), Config: mqttConfig})
	require.NoError(t, err)
	_, err = api.PublishConnector(ctx, "pager", nil, nil, "author", nil)
	require.NoError(t, err)
	_, err = api.UpdateConnector(ctx, "pager", connectorEdit(ConnectorTypeKafka, `{"addresses":["k:9092"],"topic":"t"}`), nil)
	require.NoError(t, err)
	b, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "other", Type: string(ConnectorTypeMQTT), Config: mqttConfig})
	require.NoError(t, err)

	// Only a reload outside the write transaction allows another writer in.
	lookups := 0
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:reuse_rollback", func(tx *gorm.DB) {
		if _, inTx := tx.Statement.ConnPool.(gorm.TxCommitter); inTx || tx.Statement.Table != "connectors" {
			return
		}
		lookups++
		if lookups == 2 {
			require.NoError(t, api.RDB.DB(ctx).Model(a).Update("token", "archived").Error)
			require.NoError(t, api.RDB.DB(ctx).Model(b).Update("token", "pager").Error)
		}
	}))

	got, err := api.RollbackConnector(ctx, "pager", 1)
	require.NoError(t, err)
	require.Equal(t, a.ID, got.ID)
	require.Equal(t, "pager", got.Token)
	require.JSONEq(t, mqttConfig, string(got.Config))
	require.Equal(t, 1, lookups)
	var stored Connector
	require.NoError(t, api.RDB.Database.Transaction(func(tx *gorm.DB) error {
		return tx.WithContext(ctx).First(&stored, a.ID).Error
	}))
	require.True(t, got.UpdatedAt.Equal(stored.UpdatedAt))
}

func TestConnectorDiscoveryByIDIsTenantConfined(t *testing.T) {
	api := newTestApi(t)
	ctx := context.Background()
	tenants := []context.Context{core.WithTenant(ctx, "acme"), core.WithTenant(ctx, "other")}
	var ids [2][]uint
	for i, tenant := range tenants {
		rows := make([]Connector, rdb.MaxPageSize+1)
		for j := range rows {
			rows[j].ID = uint(2*j + i + 1)
			rows[j].Token = fmt.Sprintf("link-%d", j)
			rows[j].Type = "mqtt"
			rows[j].Config = []byte(mqttConfig)
			ids[i] = append(ids[i], rows[j].ID)
		}
		require.NoError(t, api.RDB.DB(tenant).CreateInBatches(&rows, 50).Error)
		_, err := api.PublishConnector(tenant, rows[rdb.MaxPageSize].Token, nil, nil, "author", nil)
		require.NoError(t, err)
	}
	for i, tenant := range tenants {
		first, err := api.ConnectorIDsAfter(tenant, 0)
		require.NoError(t, err)
		require.Equal(t, ids[i][:rdb.MaxPageSize], first)
		last, err := api.ConnectorIDsAfter(tenant, first[len(first)-1])
		require.NoError(t, err)
		require.Equal(t, ids[i][rdb.MaxPageSize:], last)
		v, err := api.LatestPublishedConnectorByID(tenant, last[0])
		require.NoError(t, err)
		require.Equal(t, last[0], v.ConnectorID)
		_, err = api.LatestPublishedConnectorByID(tenant, ids[1-i][rdb.MaxPageSize])
		require.ErrorIs(t, err, ErrNotPublished)
	}
	_, err := api.ConnectorIDsAfter(ctx, 0)
	require.ErrorIs(t, err, core.ErrNoTenant)
	_, err = api.LatestPublishedConnectorByID(ctx, ids[0][rdb.MaxPageSize])
	require.ErrorIs(t, err, core.ErrNoTenant)
}

func TestRenameConnectorReturnsTheRowItUpdated(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	create := func(token string) *Connector {
		t.Helper()
		c, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
			Token: token, Type: string(ConnectorTypeMQTT), Config: mqttConfig,
		})
		require.NoError(t, err)
		return c
	}
	a, b := create("pager"), create("other")
	// A second writer can take the destination as soon as the rename
	// commits. Interleave it before any subsequent nontransactional lookup.
	lookups := 0
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:reuse_destination", func(tx *gorm.DB) {
		if _, inTx := tx.Statement.ConnPool.(gorm.TxCommitter); inTx || tx.Statement.Table != "connectors" {
			return
		}
		lookups++
		if lookups == 2 {
			require.NoError(t, api.RDB.DB(ctx).Model(a).Update("token", "archived").Error)
			require.NoError(t, api.RDB.DB(ctx).Model(b).Update("token", "alerts").Error)
		}
	}))

	got, err := api.RenameConnector(ctx, "pager", "alerts")
	require.NoError(t, err)
	require.Positive(t, lookups, "the hook must observe the initial lookup")
	require.Equal(t, a.ID, got.ID)
	require.Equal(t, "alerts", got.Token)
}

func TestV116DeleteOverlappingRenameAndTokenReuse(t *testing.T) {
	api := newTestApiDSN(t, ":memory:?_pragma=foreign_keys(1)")
	checkV116DeleteOverlappingRenameAndTokenReuse(t, api, core.WithTenant(context.Background(), "acme"))
}

func checkV116DeleteOverlappingRenameAndTokenReuse(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	create := func(secret string) *ConnectorVersion {
		t.Helper()
		_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
			Token: "shared", Type: string(ConnectorTypeMQTT), Config: mqttConfig, Secret: &secret,
		})
		require.NoError(t, err)
		v, err := api.PublishConnector(ctx, "shared", nil, nil, "author", nil)
		require.NoError(t, err)
		return v
	}
	a := create("first")
	matches, err := api.ConnectorsByToken(ctx, []string{"shared"})
	require.NoError(t, err)
	require.Len(t, matches, 1)
	id := matches[0].ID
	_, err = api.RenameConnector(ctx, "shared", "renamed")
	require.NoError(t, err)
	b := create("second")

	// Resume v1.16 after its lookup. Only a failed transaction prevents
	// that pod from also removing the original connector's credential.
	oldDelete := func(token string) error {
		tx := api.RDB.DB(ctx).Begin()
		if tx.Error != nil {
			return tx.Error
		}
		if err := tx.Unscoped().Where("connector_id = ?", id).Delete(&ConnectorVersion{}).Error; err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Unscoped().Where("token = ?", token).Delete(&Connector{}).Error; err != nil {
			tx.Rollback()
			return err
		}
		if tx.Dialector.Name() == "sqlite" {
			// SQLite leaves the transaction open when a deferred key fails at
			// COMMIT, so run the commit-time check by hand and abort. PostgreSQL
			// aborts the transaction itself.
			var violations []map[string]any
			if err := tx.Raw("PRAGMA foreign_key_check").Scan(&violations).Error; err != nil {
				tx.Rollback()
				return err
			}
			if len(violations) != 0 {
				tx.Rollback()
				return fmt.Errorf("deferred foreign key violated at commit: %v", violations)
			}
		}
		return tx.Commit().Error
	}
	err = oldDelete("shared")
	if err == nil {
		ref, err := ConnectorSecretRef(ctx, id)
		require.NoError(t, err)
		require.NoError(t, api.Secrets.Delete(ctx, ref))
	}
	assert.Error(t, err)
	for token, want := range map[string]*ConnectorVersion{"renamed": a, "shared": b} {
		got, err := api.LatestPublishedConnector(ctx, token)
		if assert.NoError(t, err, token) {
			assert.Equal(t, want.ID, got.ID)
			assert.Equal(t, want.ConnectorID, got.ConnectorID)
		}
	}
	require.Equal(t, "first", secretValue(t, api, ctx, "renamed"))
	require.Equal(t, "second", secretValue(t, api, ctx, "shared"))

	// The deferred check must still permit a matching versions-first delete.
	require.NoError(t, oldDelete("renamed"))
}

// After the first real rollback, let a different writer take the token
// before DeleteConnector can start its retry (including any fresh lookup).
type rollbackHookPool struct {
	*sql.DB
	after func()
}

func (p *rollbackHookPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil || p.after == nil {
		return tx, err
	}
	after := p.after
	p.after = nil
	return &rollbackHookTx{Tx: tx, after: after}, nil
}

type rollbackHookTx struct {
	*sql.Tx
	after func()
}

func (tx *rollbackHookTx) Rollback() error {
	if err := tx.Tx.Rollback(); err != nil {
		return err
	}
	tx.after()
	return nil
}

func TestDeleteRetryRemainsBoundToOriginalID(t *testing.T) {
	checkDeleteIdentity(t, true)
}

func TestDeleteConnectorCannotSplitIdentityAcrossRenameAndReuse(t *testing.T) {
	checkDeleteIdentity(t, false)
}

func checkDeleteIdentity(t *testing.T, retry bool) {
	t.Helper()
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	create := func(secret string) *ConnectorVersion {
		t.Helper()
		_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
			Token: "shared", Type: string(ConnectorTypeMQTT), Config: mqttConfig, Secret: &secret,
		})
		require.NoError(t, err)
		v, err := api.PublishConnector(ctx, "shared", nil, nil, "author", nil)
		require.NoError(t, err)
		return v
	}
	a := create("first")
	var b *ConnectorVersion
	reuse := func() {
		_, err := api.RenameConnector(ctx, "shared", "renamed")
		require.NoError(t, err)
		b = create("second")
	}
	if retry {
		db := api.RDB.Database
		pool, err := db.DB()
		require.NoError(t, err)
		db.Statement.ConnPool = &rollbackHookPool{DB: pool, after: reuse}
		require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:abort_first", func(tx *gorm.DB) {
			if b == nil && tx.Statement.Table == "connector_versions" {
				tx.AddError(&pgconn.PgError{Code: "40P01"})
			}
		}))
	} else {
		// Commit both changes after delete has read A, before its first write.
		fired := false
		require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:reuse", func(tx *gorm.DB) {
			if !fired && tx.Statement.Table == "connectors" {
				fired = true
				reuse()
			}
		}))
	}

	deleted, err := api.DeleteConnector(ctx, "shared")
	require.NotNil(t, b)
	assert.False(t, deleted)
	assert.ErrorIs(t, err, ErrConflict)
	for token, want := range map[string]*ConnectorVersion{"renamed": a, "shared": b} {
		got, err := api.LatestPublishedConnector(ctx, token)
		if assert.NoError(t, err, token) {
			assert.Equal(t, want.ID, got.ID)
			assert.Equal(t, want.ConnectorID, got.ConnectorID)
		}
	}
	assert.Equal(t, "first", secretValue(t, api, ctx, "renamed"))
	assert.Equal(t, "second", secretValue(t, api, ctx, "shared"))
}

func TestDeleteStopsAfterTwoConflicts(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "pager", Type: "mqtt", Config: mqttConfig})
	require.NoError(t, err)
	attempts := 0
	require.NoError(t, api.RDB.Database.Callback().Delete().Before("gorm:delete").Register("test:abort_twice", func(tx *gorm.DB) {
		if tx.Statement.Table == "connectors" {
			attempts++
			if attempts <= 2 {
				tx.AddError(&pgconn.PgError{Code: "40P01"})
			}
		}
	}))
	deleted, err := api.DeleteConnector(ctx, "pager")
	require.Equal(t, 2, attempts)
	require.False(t, deleted)
	require.ErrorIs(t, err, ErrConflict)
}

// SQLite omits row locks when rendering SQL. Check the actual draft read
// before rendering here, and exercise the contention under the integration tag.
func TestUnconditionalPartialUpdateLocksDraft(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "pager", Type: "mqtt", Config: mqttConfig})
	require.NoError(t, err)
	checked := false
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:draft_lock", func(tx *gorm.DB) {
		if !checked && tx.Statement.Table == "connectors" {
			checked = true
			lock, _ := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
			assert.Equal(t, "UPDATE", lock.Strength, "unconditional draft read must lock before folding the edit")
		}
	}))
	_, err = api.UpdateConnector(ctx, "pager", &ConnectorUpdateRequest{Description: dcgraphql.OptionalStringOf("edited")}, nil)
	require.NoError(t, err)
	require.True(t, checked)
}

func TestDeleteConnectorRemovesVersionPublishedJustBeforeParentDelete(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	c, err := api.CreateConnector(ctx, &ConnectorCreateRequest{Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig})
	require.NoError(t, err)
	// Model the snapshot that becomes visible when a publisher releases the
	// parent lock. Use the transaction's connection to avoid SQLite writer contention.
	v := &ConnectorVersion{ConnectorID: c.ID, Version: 1, Type: c.Type, Config: c.Config}
	require.NoError(t, api.RDB.Database.Callback().Delete().Before("gorm:delete").Register("test:publish", func(tx *gorm.DB) {
		if tx.Statement.Table == "connectors" {
			require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Create(v).Error)
		}
	}))
	deleted, err := api.DeleteConnector(ctx, c.Token)
	require.NoError(t, err)
	require.True(t, deleted)
	require.NotZero(t, v.ID)
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&ConnectorVersion{}).Where("connector_id = ?", c.ID).Count(&count).Error)
	require.Zero(t, count, "a publish that won the parent lock must not leave an orphan")
}

func TestLegacyWebhookHeaderCannotBePublishedOrRestored(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	raw := []byte(`{"networkServer":"webhook","baseUrl":"https://ns.example.com","integration":"cs1","urlTemplate":"/{{devEui}}","authHeader":"X-DC-Service"}`)
	c := &Connector{TokenReference: rdb.TokenReference{Token: "link"}, Type: connectorspec.LoRaWANDownlinkType, Config: raw}
	require.NoError(t, api.RDB.DB(ctx).Create(c).Error)
	require.NoError(t, api.RDB.DB(ctx).Create(&ConnectorVersion{ConnectorID: c.ID, Version: 1, Type: c.Type, Config: raw}).Error)
	_, err := api.PublishConnector(ctx, c.Token, nil, nil, "author", nil)
	require.ErrorIs(t, err, connectorspec.ErrWebhookHeader)
	_, err = api.RollbackConnector(ctx, c.Token, 1)
	require.ErrorIs(t, err, connectorspec.ErrWebhookHeader)
}

// TestCreateConnectorRejectsUnknownType fails closed on a type outside the vocabulary.
func TestCreateConnectorRejectsUnknownType(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "bad", Type: "carrier_pigeon", Config: `{}`,
	})
	require.ErrorIs(t, err, ErrUnknownConnectorType)
}

// TestCreateConnectorRejectsBadConfig rejects non-object and oversized configs.
func TestCreateConnectorRejectsBadConfig(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	for _, cfg := range []string{`42`, `true`, `[1,2]`, `not json`, ``} {
		_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
			Token: "c", Type: string(ConnectorTypeMQTT), Config: cfg,
		})
		require.ErrorIs(t, err, ErrInvalidConfig, "config %q should be rejected", cfg)
	}

	big := `{"x":"` + strings.Repeat("a", maxConfigBytes) + `"}`
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: big,
	})
	require.ErrorIs(t, err, ErrConfigTooLarge)
}

// TestDuplicateTokenRejected verifies the per-tenant token unique index (ADR-042 P1)
// the migration creates: a second live connector with the same token in one tenant
// fails. Without the index, by-token ops would act on an arbitrary duplicate.
func TestDuplicateTokenRejected(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "dup", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)
	_, err = api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "dup", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.Error(t, err, "a duplicate token in the same tenant must be rejected")
}

// TestTokenReusableAfterDelete verifies the hard delete frees the token immediately —
// the partial unique index must exclude deleted rows, or a re-create would collide.
func TestTokenReusableAfterDelete(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "reuse", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)
	_, err = api.DeleteConnector(ctx, "reuse")
	require.NoError(t, err)
	_, err = api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "reuse", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err, "the token should be reusable after a hard delete")
}

// TestConnectorSecretRoundTrip covers the write-only credential lifecycle: sealed on
// create, preserved on omit, replaced on send, cleared on empty, removed on delete.
func TestConnectorSecretRoundTrip(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	// Create with a credential -> sealed + resolvable.
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig, Secret: strp("s3cret"),
	})
	require.NoError(t, err)
	assert.Equal(t, "s3cret", secretValue(t, api, ctx, "c"))

	// An update that never mentions the secret PRESERVES it (write-only; the caller
	// cannot read it back to resend it).
	_, err = api.UpdateConnector(ctx, "c", &ConnectorUpdateRequest{}, nil)
	require.NoError(t, err)
	assert.Equal(t, "s3cret", secretValue(t, api, ctx, "c"))

	// A value ROTATES it.
	_, err = api.UpdateConnector(ctx, "c", &ConnectorUpdateRequest{
		Secret: dcgraphql.OptionalStringOf("rotated"),
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "rotated", secretValue(t, api, ctx, "c"))

	// 🔴 AN EXPLICIT NULL CLEARS IT, and that spelling is NEW. Under the old pointer the
	// clear was the empty STRING, because a pointer had no third state to give it; null
	// now means what it means on every other field on the platform.
	_, err = api.UpdateConnector(ctx, "c", &ConnectorUpdateRequest{
		Secret: dcgraphql.ClearedString(),
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "", secretValue(t, api, ctx, "c"))

	// …and the empty string still clears, so a caller who spells it the old way is not
	// silently left with a live credential. Re-seal first, or this asserts nothing.
	_, err = api.UpdateConnector(ctx, "c", &ConnectorUpdateRequest{
		Secret: dcgraphql.OptionalStringOf("re-sealed"),
	}, nil)
	require.NoError(t, err)
	require.Equal(t, "re-sealed", secretValue(t, api, ctx, "c"),
		"precondition: the empty-string clear below proves nothing against an absent secret")
	_, err = api.UpdateConnector(ctx, "c", &ConnectorUpdateRequest{
		Secret: dcgraphql.OptionalStringOf(""),
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "", secretValue(t, api, ctx, "c"))
}

// TestSecretSurvivesTokenRename verifies the credential is keyed by immutable id, so a
// rename keeps it bound (no orphaning).
//
// 🔴 IT IS RE-POINTED AT renameConnector RATHER THAN DELETED. The rename used to live
// in updateConnector's payload token, and this test is the only evidence that moving it
// to its own mutation did not orphan the credential — deleting it would have removed
// the proof while leaving the claim standing.
func TestSecretSurvivesTokenRename(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "old", Type: string(ConnectorTypeMQTT), Config: mqttConfig, Secret: strp("keep"),
	})
	require.NoError(t, err)
	_, err = api.RenameConnector(ctx, "old", "new")
	require.NoError(t, err)
	assert.Equal(t, "keep", secretValue(t, api, ctx, "new"))
}

// TestCreateRollsBackOnSecretFailure verifies that when sealing the credential fails,
// the connector row is rolled back so the create is atomic (no row without its secret,
// and the token is freed for a retry).
func TestCreateRollsBackOnSecretFailure(t *testing.T) {
	api := newTestApi(t)
	failSecretWrites(t, api)
	ctx := core.WithTenant(context.Background(), "acme")

	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig, Secret: strp("s"),
	})
	require.ErrorIs(t, err, errBindingSecretWrite)

	found, err := api.ConnectorsByToken(ctx, []string{"c"})
	require.NoError(t, err)
	assert.Len(t, found, 0, "the connector row must be rolled back when the seal fails")
}

// TestDeleteRemovesSecret verifies delete removes the stored credential.
func TestDeleteRemovesSecret(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	created, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig, Secret: strp("s"),
	})
	require.NoError(t, err)
	ref, err := ConnectorSecretRef(ctx, created.ID)
	require.NoError(t, err)

	_, err = api.DeleteConnector(ctx, "c")
	require.NoError(t, err)
	exists, err := api.Secrets.Exists(ctx, ref)
	require.NoError(t, err)
	assert.False(t, exists)
}

// TestDeleteRemovesVersions verifies delete cascades the version history (there is no
// FK cascade — the api deletes the version rows in the same transaction).
func TestDeleteRemovesVersions(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	created, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)
	_, err = api.PublishConnector(ctx, "c", nil, nil, "alice", nil)
	require.NoError(t, err)

	_, err = api.DeleteConnector(ctx, "c")
	require.NoError(t, err)

	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&ConnectorVersion{}).
		Where("connector_id = ?", created.ID).Count(&count).Error)
	assert.Equal(t, int64(0), count, "version history must be cascaded on delete")
}

// TestConnectorVersioning covers publish -> version snapshot -> rollback, and that a
// version snapshots {type, config} while rollback restores both.
func TestConnectorVersioning(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)

	v1, err := api.PublishConnector(ctx, "c", strp("v1"), nil, "alice", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(1), v1.Version)
	assert.Equal(t, "alice", v1.PublishedBy)

	// Edit the draft, then publish again -> version 2.
	kafkaCfg := `{"addresses":["k:9092"],"topic":"t"}`
	_, err = api.UpdateConnector(ctx, "c", connectorEdit(ConnectorTypeKafka, kafkaCfg), nil)
	require.NoError(t, err)
	v2, err := api.PublishConnector(ctx, "c", nil, nil, "bob", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(2), v2.Version)

	// Versions list newest-first.
	versions, err := api.ConnectorVersions(ctx, "c", nil, nil)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	assert.Equal(t, int32(2), versions[0].Version)
	assert.Equal(t, int32(1), versions[1].Version)

	// Rollback to v1 restores the mqtt type + config into the draft.
	rolled, err := api.RollbackConnector(ctx, "c", 1)
	require.NoError(t, err)
	assert.Equal(t, "mqtt", rolled.Type)
	assert.JSONEq(t, mqttConfig, string(rolled.Config))

	// Rollback preserves history (nothing deleted).
	versions, err = api.ConnectorVersions(ctx, "c", nil, nil)
	require.NoError(t, err)
	assert.Len(t, versions, 2)
}

// TestOptimisticConcurrency covers the expectedUpdatedAt precondition on update +
// publish: a stale precondition is rejected with ErrConflict; a matching one succeeds.
func TestOptimisticConcurrency(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)

	stale := "2000-01-01T00:00:00Z"
	_, err = api.UpdateConnector(ctx, "c", connectorEdit(ConnectorTypeMQTT, mqttConfig), &stale)
	require.ErrorIs(t, err, ErrConflict)
	_, err = api.PublishConnector(ctx, "c", nil, nil, "alice", &stale)
	require.ErrorIs(t, err, ErrConflict)

	// A matching precondition succeeds. Build the precondition with the SAME function the
	// GraphQL layer hands the client (core/graphql.FormatTime) rather than re-spelling a
	// layout here: the precondition compare and the read formatter are one contract, and
	// hardcoding the layout in the test is exactly what let them drift apart — the read
	// published whole seconds while the compare accepted whole seconds, so a client stale
	// by under a second passed a check that looked airtight from either side alone.
	reloaded, err := api.ConnectorsByToken(ctx, []string{"c"})
	require.NoError(t, err)
	current := *dcgraphql.FormatTime(reloaded[0].UpdatedAt)
	_, err = api.UpdateConnector(ctx, "c", connectorEdit(ConnectorTypeKafka, `{"addresses":["k:9092"],"topic":"t"}`), &current)
	require.NoError(t, err)
	found, err := api.ConnectorsByToken(ctx, []string{"c"})
	require.NoError(t, err)
	assert.Equal(t, "kafka", found[0].Type)
}

// TestOptimisticConcurrencyIsSubSecond pins the precision of the precondition itself.
//
// The guarded write re-reads updated_at, so the string comparison in UpdateConnector is
// the ONLY thing enforcing the CALLER's stated version. While both the read formatter and
// that comparison truncated to whole seconds, a client whose view was stale by less than a
// second produced a byte-identical precondition and overwrote a change it had never seen —
// a lost update that no test could see, because both sides of the contract were wrong in
// the same direction.
//
// The require.Equal below is the negative control and is load-bearing: it asserts the two
// instants really were indistinguishable under the old layout. Without it this test would
// still pass if someone made the precondition reject everything.
func TestOptimisticConcurrencyIsSubSecond(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)
	reloaded, err := api.ConnectorsByToken(ctx, []string{"c"})
	require.NoError(t, err)
	actual := reloaded[0].UpdatedAt

	// A DIFFERENT instant inside the same wall-clock second as the real updated_at.
	stale := actual.Truncate(time.Second).Add(250 * time.Millisecond)
	if stale.Equal(actual) {
		stale = actual.Truncate(time.Second).Add(750 * time.Millisecond)
	}
	require.Equal(t, actual.Format(time.RFC3339), stale.Format(time.RFC3339),
		"negative control: under the old whole-second layout these must be the same string, "+
			"otherwise this test is not exercising the lost-update window at all")

	_, err = api.UpdateConnector(ctx, "c", connectorEdit(ConnectorTypeKafka, `{"addresses":["k:9092"],"topic":"t"}`), dcgraphql.FormatTime(stale))
	require.ErrorIs(t, err, ErrConflict,
		"a precondition stale by less than a second must be refused")

	// And the real value still succeeds, so the check rejects staleness rather than everything.
	_, err = api.UpdateConnector(ctx, "c", connectorEdit(ConnectorTypeKafka, `{"addresses":["k:9092"],"topic":"t"}`), dcgraphql.FormatTime(actual))
	require.NoError(t, err)
}

// TestLatestPublishedConnector verifies the dispatch-side read returns the MAX published
// version (not the first/last inserted) and distinguishes not-found from not-published.
func TestLatestPublishedConnector(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	// Nonexistent connector.
	_, err := api.LatestPublishedConnector(ctx, "ghost")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	// Draft-only connector: exists but never published.
	_, err = api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)
	_, err = api.LatestPublishedConnector(ctx, "c")
	require.ErrorIs(t, err, ErrNotPublished)

	// Publish v1 (mqtt), edit to kafka, publish v2 → latest must be v2 (kafka).
	_, err = api.PublishConnector(ctx, "c", nil, nil, "alice", nil)
	require.NoError(t, err)
	_, err = api.UpdateConnector(ctx, "c", connectorEdit(ConnectorTypeKafka, `{"addresses":["k:9092"],"topic":"t"}`), nil)
	require.NoError(t, err)
	_, err = api.PublishConnector(ctx, "c", nil, nil, "bob", nil)
	require.NoError(t, err)

	latest, err := api.LatestPublishedConnector(ctx, "c")
	require.NoError(t, err)
	assert.Equal(t, int32(2), latest.Version)
	assert.Equal(t, "kafka", latest.Type)
}

// TestTenantIsolation confirms a connector in one tenant is invisible to another —
// draft lookup, version listing, and rollback all stay tenant-confined.
func TestTenantIsolation(t *testing.T) {
	api := newTestApi(t)
	acme := core.WithTenant(context.Background(), "acme")
	globex := core.WithTenant(context.Background(), "globex")

	_, err := api.CreateConnector(acme, &ConnectorCreateRequest{
		Token: "shared", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)
	_, err = api.PublishConnector(acme, "shared", nil, nil, "alice", nil)
	require.NoError(t, err)

	found, err := api.ConnectorsByToken(globex, []string{"shared"})
	require.NoError(t, err)
	assert.Len(t, found, 0)

	// Versions + rollback are keyed off a tenant-scoped parent lookup, so the other
	// tenant sees the connector as nonexistent.
	_, err = api.ConnectorVersions(globex, "shared", nil, nil)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.RollbackConnector(globex, "shared", 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// TestGCPPubSubIsRefusedAtEveryWrite: a type that is in the vocabulary but has no delivery
// client in this build must be refused where it is written — create, update and publish —
// not accepted and left to dead-letter at its first dispatch.
func TestGCPPubSubIsRefusedAtEveryWrite(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	requireUnsupported := func(err error) {
		t.Helper()
		require.ErrorIs(t, err, connectorspec.ErrUnsupportedType)
		var u *UnsupportedTypeError
		require.ErrorAs(t, err, &u)
		assert.Equal(t, map[string]any{"code": "UNSUPPORTED"}, u.Extensions())
	}

	_, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "g", Type: string(ConnectorTypeGCPPubSub), Config: `{"project":"p","topic":"t"}`,
	})
	requireUnsupported(err)

	// Update: re-pointing a supported connector at the unsupported type is refused.
	_, err = api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "m", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)
	gcp := string(ConnectorTypeGCPPubSub)
	_, err = api.UpdateConnector(ctx, "m", &ConnectorUpdateRequest{Type: dcgraphql.OptionalStringOf(gcp)}, nil)
	requireUnsupported(err)

	// Publish: a row stored before the refusal existed cannot be frozen into a version.
	require.NoError(t, api.RDB.DB(ctx).Create(&Connector{
		TokenReference: rdb.TokenReference{Token: "legacy"}, Type: gcp, Config: []byte(`{}`),
	}).Error)
	_, err = api.PublishConnector(ctx, "legacy", nil, nil, "alice", nil)
	requireUnsupported(err)
}

// The version list is bounded: a connector with more versions than rdb.MaxPageSize returns the
// newest MaxPageSize, and the optional limit/offset page through the rest.
func TestConnectorVersionsAreBounded(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	conn, err := api.CreateConnector(ctx, &ConnectorCreateRequest{
		Token: "c", Type: string(ConnectorTypeMQTT), Config: mqttConfig,
	})
	require.NoError(t, err)
	rows := make([]ConnectorVersion, rdb.MaxPageSize+5)
	for i := range rows {
		rows[i] = ConnectorVersion{ConnectorID: conn.ID, Version: int32(i + 1), Type: conn.Type, Config: conn.Config, PublishedBy: "a"}
	}
	require.NoError(t, api.RDB.DB(ctx).CreateInBatches(rows, 100).Error)

	all, err := api.ConnectorVersions(ctx, "c", nil, nil)
	require.NoError(t, err)
	assert.Len(t, all, rdb.MaxPageSize, "the unpaged list is clamped")
	assert.Equal(t, int32(rdb.MaxPageSize+5), all[0].Version, "newest first, so the newest are kept")

	huge := int32(1_000_000)
	all, err = api.ConnectorVersions(ctx, "c", &huge, nil)
	require.NoError(t, err)
	assert.Len(t, all, rdb.MaxPageSize, "an oversized limit is clamped")

	two, off := int32(2), int32(rdb.MaxPageSize)
	tail, err := api.ConnectorVersions(ctx, "c", &two, &off)
	require.NoError(t, err)
	require.Len(t, tail, 2, "offset pages past the clamp to the oldest")
	assert.Equal(t, int32(5), tail[0].Version)
}
