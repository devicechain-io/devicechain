// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEventScopeUsesOneSnapshot(t *testing.T) {
	for _, barrier := range []string{"entity_relationships", "entity_group_memberships"} {
		t.Run(barrier, func(t *testing.T) {
			// WAL lets the writer commit on another connection while the reader holds
			// its snapshot. Each barrier lands the same atomic change at a different cut.
			db, err := gorm.Open(sqlite.Open(filepath.ToSlash(filepath.Join(t.TempDir(), "scope.db"))), &gorm.Config{})
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(4)
			t.Cleanup(func() { require.NoError(t, pool.Close()) })
			require.NoError(t, db.Exec("PRAGMA journal_mode=WAL").Error)
			require.NoError(t, rdb.RegisterTenantScoping(db))
			require.NoError(t, db.AutoMigrate(&EntityRelationship{}, &EntityRelationshipType{}, &EntityGroupMembership{}, &EntityGroup{}))
			api := NewApi(&rdb.RdbManager{Database: db})
			ctx := core.WithTenant(context.Background(), "scope-tenant")
			write := api.RDB.DB(ctx)
			typ := &EntityRelationshipType{Tracked: true}
			typ.Token = "tracks"
			require.NoError(t, write.Create(typ).Error)
			const deviceID = 9
			edge := &EntityRelationship{SourceType: "device", SourceId: deviceID, TargetType: "customer", TargetId: 3,
				TargetToken: "west", RelationshipTypeId: typ.ID}
			edge.Token = "edge"
			require.NoError(t, write.Create(edge).Error)
			group := &EntityGroup{MemberType: "device", MembershipMode: "dynamic",
				ActiveVersion: sql.NullInt32{Int32: 1, Valid: true}, AccessScopeAt: sql.NullTime{Time: time.Now(), Valid: true}}
			group.Token = "north"
			require.NoError(t, write.Create(group).Error)
			member := &EntityGroupMembership{EntityType: "device", EntityId: deviceID,
				GroupId: group.ID, GroupToken: group.Token, SelectorVersion: 1}
			require.NoError(t, write.Create(member).Error)
			foreign := &EntityGroupMembership{EntityType: "device", EntityId: deviceID,
				GroupId: group.ID + 100, GroupToken: "foreign", SelectorVersion: 1}
			require.NoError(t, api.RDB.DB(core.WithTenant(ctx, "other-tenant")).Create(foreign).Error)

			committed := false
			require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:scope_overlap", func(q *gorm.DB) {
				if committed || q.Statement.Table != barrier || q.Error != nil {
					return
				}
				require.NoError(t, write.Transaction(func(tx *gorm.DB) error {
					if err := tx.Delete(edge).Error; err != nil {
						return err
					}
					if err := tx.Model(member).Update("selector_version", 2).Error; err != nil {
						return err
					}
					return tx.Model(group).Update("active_version", 2).Error
				}))
				committed = true
			}))

			reader := db.WithContext(ctx)
			observed := &eventScopeTestPool{DB: pool}
			reader.ConnPool, reader.Statement.ConnPool = observed, observed
			api.RDB.Database = reader
			during, err := api.EventScope(ctx, deviceID)
			require.NoError(t, err)
			// SQLite supplies the snapshot for the interleaving. This also checks the
			// options passed to the SQL driver, which PostgreSQL needs for the same behavior.
			require.Equal(t, []sql.TxOptions{{Isolation: sql.LevelRepeatableRead, ReadOnly: true}}, observed.options)
			require.True(t, committed, "the writer must commit between the reader's statements")
			require.Len(t, during.Relationships, 1)
			require.Equal(t, "west", during.Relationships[0].TargetToken)
			require.Equal(t, []GroupMembership{{GroupId: group.ID, GroupToken: "north", SelectorVersion: 1, AccessScope: true}}, during.Memberships)

			after, err := api.EventScope(ctx, deviceID)
			require.NoError(t, err)
			require.Empty(t, after.Relationships)
			require.Equal(t, []GroupMembership{{GroupId: group.ID, GroupToken: "north", SelectorVersion: 2, AccessScope: true}}, after.Memberships)

			require.NoError(t, write.Model(group).Update("active_version", 3).Error)
			staleVersion, err := api.EventScope(ctx, deviceID)
			require.NoError(t, err)
			require.Equal(t, []GroupMembership{{GroupId: group.ID, GroupToken: "north", SelectorVersion: 2}}, staleVersion.Memberships)

			withoutTenant, err := api.EventScope(context.Background(), deviceID)
			require.Error(t, err)
			require.Empty(t, withoutTenant)
		})
	}
}

type eventScopeTestPool struct {
	*sql.DB
	options []sql.TxOptions
}

func (p *eventScopeTestPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	if opts != nil {
		p.options = append(p.options, *opts)
	}
	return p.DB.BeginTx(ctx, opts)
}
