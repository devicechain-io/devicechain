// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"database/sql"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// The read path of the PREVIOUS release (v1.12), frozen. During the rolling upgrade that
// introduces the off-row writer, v1.12 pods keep serving GraphQL (and through it MCP and
// dashboards) from rows this writer leaves, so every writer test also reads through this
// copy. It is SNAPSHOT code: LatestMeasurementsByDeviceToken and hydrateLatestText of
// backend/services/device-state/model as v1.12 carries them (api.go and
// latest_text_storage.go), with literal storage mappings for the fields the reader uses.

type v112LatestMeasurement struct {
	TenantId    string          `gorm:"column:tenant_id"`
	DeviceToken string          `gorm:"column:device_token"`
	Name        string          `gorm:"column:name"`
	Value       sql.NullFloat64 `gorm:"column:value"`
	TextValue   *string         `gorm:"column:text_value"`
	TextDigest  []byte          `gorm:"column:text_digest"`
	DeletedAt   gorm.DeletedAt  `gorm:"column:deleted_at"`
}

func (v112LatestMeasurement) ScopedBy() rdb.ScopeRule { return deviceOwners }

type v112LatestMeasurementText struct {
	TenantId    string `gorm:"column:tenant_id"`
	DeviceToken string `gorm:"column:device_token"`
	Name        string `gorm:"column:name"`
	TextDigest  []byte `gorm:"column:text_digest"`
	TextValue   string `gorm:"column:text_value"`
}

func (v112LatestMeasurementText) ScopedBy() rdb.ScopeRule { return deviceOwners }

func v112Table(db *gorm.DB, table string) *gorm.DB {
	if db.Dialector.Name() == "postgres" {
		table = "device-state." + table
	}
	return db.Table(table)
}

func v112LatestMeasurementsByDeviceToken(db *gorm.DB, deviceToken string) ([]*v112LatestMeasurement, error) {
	found := make([]*v112LatestMeasurement, 0)
	var options []*sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		options = append(options, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := v112Table(tx, "latest_measurements").Where("device_token = ?", deviceToken).Order("name asc").Find(&found).Error; err != nil {
			return err
		}
		return v112HydrateLatestText(tx, found, deviceToken)
	}, options...)
	if err != nil {
		return nil, err
	}
	return found, nil
}

func v112HydrateLatestText(tx *gorm.DB, rows []*v112LatestMeasurement, deviceToken string) error {
	names := make([]string, 0)
	for _, row := range rows {
		if row.TextValue == nil && !row.Value.Valid && len(row.TextDigest) != 0 {
			names = append(names, row.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	var texts []v112LatestMeasurementText
	for start := 0; start < len(names); start += rdb.MaxLookupKeys {
		var chunk []v112LatestMeasurementText
		query := v112Table(tx, "latest_measurement_texts").Where("device_token = ?", deviceToken)
		if err := rdb.FindByKeys(query, &chunk, "name", names[start:min(start+rdb.MaxLookupKeys, len(names))]); err != nil {
			return err
		}
		texts = append(texts, chunk...)
	}
	type key struct{ tenant, name string }
	byKey := make(map[key]*v112LatestMeasurementText, len(texts))
	for i := range texts {
		byKey[key{texts[i].TenantId, texts[i].Name}] = &texts[i]
	}
	for _, row := range rows {
		if row.TextValue != nil || row.Value.Valid || len(row.TextDigest) == 0 {
			continue
		}
		if text := byKey[key{row.TenantId, row.Name}]; text != nil && bytes.Equal(text.TextDigest, row.TextDigest) {
			row.TextValue = &text.TextValue
		}
	}
	return nil
}

// v112ServedText is the textValue a v1.12 pod serves for token's reading name.
func v112ServedText(t *testing.T, api *Api, ctx context.Context, token, name string) *string {
	t.Helper()
	rows, err := v112LatestMeasurementsByDeviceToken(api.RDB.DB(ctx), token)
	require.NoError(t, err)
	var found *v112LatestMeasurement
	for _, row := range rows {
		if row.Name == name {
			require.Nil(t, found, "a tenant's device has only one reading per name")
			found = row
		}
	}
	require.NotNil(t, found, "a v1.12 pod finds no reading %s/%s", token, name)
	return found.TextValue
}

type liveDigestRemap struct{ schema.NamingStrategy }

func (n liveDigestRemap) ColumnName(table, column string) string {
	if table == "latest_measurements" && column == "TextDigest" {
		return "replacement_digest"
	}
	return n.NamingStrategy.ColumnName(table, column)
}

func TestV112ReaderKeepsItsOriginalDigestColumn(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{NamingStrategy: liveDigestRemap{}})
	require.NoError(t, db.AutoMigrate(&LatestMeasurement{}, &LatestMeasurementText{}))
	// Model a future writer that uses a replacement column and leaves the v1.12 one NULL.
	require.NoError(t, db.Exec("ALTER TABLE latest_measurements ADD COLUMN text_digest blob").Error)
	digest := []byte("matching digest")
	require.NoError(t, db.Create(&LatestMeasurement{
		TenantId: "acme", DeviceToken: "d", Name: "mode", TextDigest: digest,
	}).Error)
	text := "off-row text"
	require.NoError(t, db.Create(&LatestMeasurementText{
		TenantId: "acme", DeviceToken: "d", Name: "mode", TextDigest: digest, TextValue: text,
	}).Error)
	var live []*LatestMeasurement
	require.NoError(t, db.Find(&live).Error)
	require.Len(t, live, 1)
	require.NoError(t, hydrateLatestText(db, live, "d"))
	require.Equal(t, &text, live[0].TextValue, "the live reader follows the remap")

	frozen, err := v112LatestMeasurementsByDeviceToken(db, "d")
	require.NoError(t, err)
	require.Len(t, frozen, 1)
	require.Nil(t, frozen[0].TextValue, "a v1.12 pod cannot read from the replacement column")
}
