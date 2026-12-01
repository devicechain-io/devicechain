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

// Source commit: f4dd7015c0b657c06d1adc6afd2b1fbdea05432b (v1.10.0).
// SNAPSHOT v1.10.0:backend/services/device-management/model/api_attribute_generation.go
// AttributeGeneration, as the v1.10 bump writes it: no origin columns. Never replace this with the
// live model.
type attributeGenerationPrev struct {
	ID         uint   `gorm:"primaryKey"`
	TenantId   string `gorm:"not null;size:128"`
	DeviceId   uint   `gorm:"type:bigint;not null"`
	Scope      string `gorm:"not null;size:32"`
	AttrKey    string `gorm:"not null;size:256"`
	Generation int64  `gorm:"not null"`
	UpdatedAt  time.Time
}

func (attributeGenerationPrev) TableName() string {
	return "device-management.entity_attribute_generations"
}

// TestPrevReleaseAttributeBumpLeavesTheOriginUnrecorded: during a rolling upgrade a v1.10 pod bumps
// a head a v1.11 pod stamped. Its conflict arm sets generation and updated_at only, so the class
// stays behind; the guard every reader applies (origin_generation = generation) must then read it
// as unrecorded. A v1.10 insert of a new head leaves all three columns NULL.
//
// Negative control: drop the origin_generation comparison from the guarded read and the first
// assertion reads MANUAL.
func TestPrevReleaseAttributeBumpLeavesTheOriginUnrecorded(t *testing.T) {
	db := prevReleaseConn(t)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	const tenant = "prev-release-attribute-origin"

	// A v1.11 pod's stamped head, generation 41.
	require.NoError(t, tx.Exec(`INSERT INTO "device-management".entity_attribute_generations
		(tenant_id, device_id, scope, attr_key, generation, updated_at, origin_class, origin_writer, origin_generation)
		VALUES (?, 1, 'SHARED', 'k', 41, now(), 'MANUAL', 'principal:alice', 41)`, tenant).Error)

	// The v1.10 bump, exactly as that release's gorm upsert sends it.
	bump := func(key string, next int64) {
		head := attributeGenerationPrev{TenantId: tenant, DeviceId: 1, Scope: "SHARED", AttrKey: key, Generation: next}
		require.NoError(t, tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "device_id"}, {Name: "scope"}, {Name: "attr_key"}},
			DoUpdates: clause.Assignments(map[string]any{"generation": next, "updated_at": time.Now()}),
		}, clause.Returning{}).Create(&head).Error)
	}
	bump("k", 42)
	bump("fresh", 43)

	guarded := func(key string) (raw, read sql.NullString) {
		require.NoError(t, tx.Raw(`SELECT origin_class, CASE WHEN origin_generation = generation THEN origin_class END
			FROM "device-management".entity_attribute_generations WHERE tenant_id = ? AND attr_key = ?`, tenant, key).
			Row().Scan(&raw, &read))
		return raw, read
	}
	raw, read := guarded("k")
	require.Equal(t, "MANUAL", raw.String, "the old bump leaves the class in place, which is why the guard exists")
	require.False(t, read.Valid, "a stale stamp read as %q", read.String)
	raw, read = guarded("fresh")
	require.False(t, raw.Valid || read.Valid, "a v1.10 insert recorded a class")
}
