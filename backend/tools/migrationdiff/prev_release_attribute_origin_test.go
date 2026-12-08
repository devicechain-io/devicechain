// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

// Source commit: 82c968a5d0b9c4acc33f0410836efc8c5edac9f7 (v1.13.0).
// SNAPSHOT v1.13.0:backend/services/device-management/model/api_attribute_generation.go
// AttributeGeneration, as the v1.13 bump writes it: with the origin columns (class, writer and the
// generation they were written for). Never replace this with the live model.
type attributeGenerationPrev struct {
	ID               uint   `gorm:"primaryKey"`
	TenantId         string `gorm:"not null;size:128;uniqueIndex:uix_attribute_generation_key,priority:1"`
	DeviceId         uint   `gorm:"type:bigint;not null;uniqueIndex:uix_attribute_generation_key,priority:2"`
	Scope            string `gorm:"not null;size:32;uniqueIndex:uix_attribute_generation_key,priority:3"`
	AttrKey          string `gorm:"not null;size:256;uniqueIndex:uix_attribute_generation_key,priority:4"`
	Generation       int64  `gorm:"not null"`
	UpdatedAt        time.Time
	OriginClass      sql.NullString `gorm:"size:16"`
	OriginWriter     sql.NullString `gorm:"type:text"`
	OriginGeneration sql.NullInt64
}

func (attributeGenerationPrev) TableName() string {
	return "device-management.entity_attribute_generations"
}

// TestPrevReleaseAttributeBumpWritesItsOwnOrigin: during a rolling upgrade a v1.13 pod bumps a head
// the current release (or an earlier v1.13 pod) stamped. Its upsert writes the origin on the insert
// and on the conflict arm alike (v1.13.0:backend/services/device-management/model/api_attribute_generation.go bumpAttributeGenerationTx): a stamped bump sets the class,
// writer and origin_generation = the new generation, and an UNSTAMPED bump sets all three NULL
// explicitly, so a head it moved never keeps the class of the value it replaced.
//
// Negative control: leave the three origin entries out of the unstamped bump's assignments and the
// unstamped assertion reads MANUAL.
func TestPrevReleaseAttributeBumpWritesItsOwnOrigin(t *testing.T) {
	db := prevReleaseConn(t)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	const tenant = "prev-release-attribute-origin"

	// The v1.13 bump, exactly as that release's gorm upsert sends it (nil class = unstamped).
	bump := func(key, class, writer string) int64 {
		t.Helper()
		var next int64
		require.NoError(t, tx.Raw(`SELECT nextval('"device-management".entity_attribute_generation_seq')`).Scan(&next).Error)
		head := attributeGenerationPrev{TenantId: tenant, DeviceId: 1, Scope: "SHARED", AttrKey: key, Generation: next}
		if class != "" {
			head.OriginClass = sql.NullString{String: class, Valid: true}
			head.OriginWriter = sql.NullString{String: writer, Valid: true}
			head.OriginGeneration = sql.NullInt64{Int64: next, Valid: true}
		}
		updates := map[string]any{"updated_at": time.Now(), "generation": next}
		updates["origin_class"], updates["origin_writer"], updates["origin_generation"] =
			head.OriginClass, head.OriginWriter, head.OriginGeneration
		require.NoError(t, tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "device_id"}, {Name: "scope"}, {Name: "attr_key"}},
			DoUpdates: clause.Assignments(updates),
		}, clause.Returning{}).Create(&head).Error)
		return next
	}
	origin := func(key string) (class, writer sql.NullString, originGen, gen int64) {
		var og sql.NullInt64
		require.NoError(t, tx.Raw(`SELECT origin_class, origin_writer, origin_generation, generation
			FROM "device-management".entity_attribute_generations WHERE tenant_id = ? AND attr_key = ?`, tenant, key).
			Row().Scan(&class, &writer, &og, &gen))
		return class, writer, og.Int64, gen
	}

	first := bump("k", "MANUAL", "principal:alice") // stamped insert
	class, writer, og, gen := origin("k")
	require.Equal(t, "MANUAL", class.String)
	require.Equal(t, "principal:alice", writer.String)
	require.Equal(t, first, gen)
	require.Equal(t, first, og)

	second := bump("k", "SCHEDULE", "service:rules")
	require.Greater(t, second, first) // stamped conflict arm
	class, writer, og, gen = origin("k")
	require.Equal(t, "SCHEDULE", class.String)
	require.Equal(t, "service:rules", writer.String)
	require.Equal(t, second, gen)
	require.Equal(t, second, og)

	third := bump("k", "", "")
	require.Greater(t, third, second) // unstamped conflict arm clears all three
	class, writer, _, gen = origin("k")
	require.Equal(t, third, gen)
	require.False(t, class.Valid || writer.Valid, "an unstamped bump kept the class %q", class.String)
	var nullGen bool
	require.NoError(t, tx.Raw(`SELECT origin_generation IS NULL FROM "device-management".entity_attribute_generations
		WHERE tenant_id = ? AND attr_key = 'k'`, tenant).Row().Scan(&nullGen))
	require.True(t, nullGen)

	fresh := bump("fresh", "", "") // unstamped insert leaves all three NULL
	class, writer, _, gen = origin("fresh")
	require.Equal(t, fresh, gen)
	require.False(t, class.Valid || writer.Valid)
	require.NoError(t, tx.Raw(`SELECT origin_generation IS NULL FROM "device-management".entity_attribute_generations
		WHERE tenant_id = ? AND attr_key = 'fresh'`, tenant).Row().Scan(&nullGen))
	require.True(t, nullGen)
}
