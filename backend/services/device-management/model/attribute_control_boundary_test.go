// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Keep PostgreSQL statement ordering in the ordinary gate. The tagged tests
// exercise the actual conflicting locks and the guard's DCC01 verdict.
// stubIsolation is what the stubbed stage lock reports as the transaction's
// isolation level.
var stubIsolation = "read committed"

func recordControlSQL(t *testing.T, e *postEnv) *[]string {
	t.Helper()
	db := e.api.RDB.Database
	db.Dialector = fleetPGDialect{db.Dialector}
	stubAttributeProtocolPostgresSQL(t, db)
	var calls []string
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:activation-read", func(tx *gorm.DB) {
		// SQLite spells PostgreSQL's bytewise C collation BINARY.
		if where, ok := tx.Statement.Clauses["WHERE"].Expression.(clause.Where); ok {
			for i, expr := range where.Exprs {
				if e, ok := expr.(clause.Expr); ok {
					e.SQL = strings.ReplaceAll(e.SQL, `COLLATE "C"`, "COLLATE BINARY")
					where.Exprs[i] = e
				}
			}
		}
		if tx.Statement.Table == "control_activation_stages" {
			calls = append(calls, "read stage")
		}
	}))
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:control-sql", func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		switch q {
		case "SELECT pg_advisory_xact_lock_shared(?)":
			if tx.Statement.Vars[0] == controlClaimsKey("acme") {
				calls = append(calls, "lock claims")
			}
		case "SELECT set_config('devicechain.control_write', ?, true)":
			require.Equal(t, []any{"17:3:acme"}, tx.Statement.Vars)
			calls = append(calls, "marker")
		default:
			return
		}
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString("SELECT 1")
		tx.Statement.Vars = nil
	}))
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:control-clock", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "pg_try_advisory_xact_lock_shared") {
			require.Equal(t, []any{"acme"}, tx.Statement.Vars)
			calls = append(calls, "lock stage")
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("SELECT 1 AS acquired, ? AS isolation")
			tx.Statement.Vars = []any{stubIsolation}
		}
		if sql := tx.Statement.SQL.String(); strings.HasPrefix(sql, "WITH policy AS MATERIALIZED") {
			calls = append(calls, "read shadow")
			tx.Statement.SQL.Reset()
			_, _ = strings.NewReplacer(" FOR SHARE", "", "current_setting('transaction_isolation')", "'"+stubIsolation+"'").
				WriteString(&tx.Statement.SQL, sql)
		}
		if strings.Contains(tx.Statement.SQL.String(), "clock_timestamp()") {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("SELECT created_at FROM fleet_operations LIMIT 1")
		}
	}))
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:control-delete", func(tx *gorm.DB) {
		if tx.Statement.Table == "entity_attributes" {
			calls = append(calls, "delete")
		}
	}))
	return &calls
}

func TestClaimsStageFenceBeforeFirstPolicy(t *testing.T) {
	e := claimsPost(t)
	require.NoError(t, e.api.RDB.DB(e.ctx).Where("tenant_id = ?", "acme").Delete(&controljournal.Policy{}).Error)
	for _, row := range []any{&controlOwner{}, &controlRelease{}} {
		require.NoError(t, e.api.RDB.DB(e.ctx).Where("tenant_id = ?", "acme").Delete(row).Error)
	}
	calls := recordControlSQL(t, e)
	require.NoError(t, e.api.RDB.DB(e.ctx).Transaction(func(tx *gorm.DB) error {
		_, err := e.api.attributeActivation(tx, e.api.RDB.EvidencePlacementOf(e.ctx))
		return err
	}))
	require.Equal(t, []string{"lock stage", "read shadow"}, *calls)
}

// The guard refuses a SHARED write outside READ COMMITTED; the Go reader must
// not authorize one either, nor read a pre-transition snapshot as SHADOW.
func TestClaimsActivationRequiresReadCommitted(t *testing.T) {
	e := claimsPost(t)
	recordControlSQL(t, e)
	t.Cleanup(func() { stubIsolation = "read committed" })
	for _, level := range []string{"repeatable read", "serializable"} {
		stubIsolation = level
		_, err := activationForTest(e)
		require.ErrorIs(t, err, errControlDeferred, level)
	}
	stubIsolation = "read committed"
	active, err := activationForTest(e)
	require.NoError(t, err)
	require.True(t, active.Verified)
}

func TestClaimsWriterPostgresBoundary(t *testing.T) {
	e := claimsPost(t)
	calls := recordControlSQL(t, e)
	stop := errors.New("marker unavailable")
	require.NoError(t, e.api.RDB.Database.Callback().Raw().Before("gorm:raw").Register("test:reject-marker", func(tx *gorm.DB) {
		if len(*calls) > 0 && (*calls)[len(*calls)-1] == "marker" {
			tx.AddError(stop)
		}
	}))
	value := "updated"
	err := e.api.runDeviceAttributeTx(e.ctx, "restore", func(tx *gorm.DB) error {
		_, err := e.api.applyAttributePatchTx(e.ctx, tx, "device", e.dev.ID, AttributePatch{
			{Scope: "SHARED", Key: "k", ValueType: "STRING", Value: &value, LastUpdated: time.Now()},
		}, attributeStampFor(e.ctx))
		return err
	})
	require.ErrorIs(t, err, stop)
	require.ErrorIs(t, err, errControlDeferred)
	require.Equal(t, []string{"lock stage", "read shadow", "read stage", "lock claims", "marker"}, *calls)
}

func TestClaimsDeviceDeleteRespectsPrepare(t *testing.T) {
	e := claimsPost(t)
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	db := e.api.RDB.DB(e.ctx)
	stage := &controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}
	require.NoError(t, db.Create(stage).Error)
	_, err := e.api.DeleteDevice(e.ctx, e.dev.Token)
	require.ErrorIs(t, err, errControlDeferred)
	_, found := attrOf(t, e)
	require.True(t, found)
	require.NoError(t, db.Delete(stage).Error)
	deleted, err := e.api.DeleteDevice(e.ctx, e.dev.Token)
	require.NoError(t, err)
	require.True(t, deleted)
	_, found = attrOf(t, e)
	require.False(t, found)
}

func TestClaimsPostgresCleanup(t *testing.T) {
	for _, path := range []string{"cascade", "orphan"} {
		t.Run(path, func(t *testing.T) {
			e := claimsPost(t)
			require.Equal(t, FleetPosted, e.post(t).Outcome)
			db := e.api.RDB.DB(e.ctx)
			if path == "orphan" {
				require.NoError(t, e.api.SweepDeviceAttributeOrphans(e.ctx))
				_, found := attrOf(t, e)
				require.True(t, found)
				require.NoError(t, db.Exec("DELETE FROM devices WHERE id = ?", e.dev.ID).Error)
			}
			calls := recordControlSQL(t, e)
			if path == "orphan" {
				require.NoError(t, e.api.SweepDeviceAttributeOrphans(e.ctx))
			} else {
				require.NoError(t, e.api.runDeviceAttributeTx(e.ctx, "delete", func(tx *gorm.DB) error {
					if err := lockDeviceAttributes(e.ctx, tx, e.dev.ID); err != nil {
						return err
					}
					return e.api.deleteEntityAttributesOnTx(tx, e.api.RDB.EvidencePlacementOf(e.ctx), entity.TypeDevice, e.dev.ID)
				}))
			}
			require.Equal(t, []string{"lock stage", "read shadow", "read stage", "marker", "delete"}, *calls)
			_, found := attrOf(t, e)
			require.False(t, found)
		})
	}
}
