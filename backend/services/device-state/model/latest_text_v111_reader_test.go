// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"database/sql"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The read path of the PREVIOUS release (v1.11), frozen. During the rolling upgrade that
// introduces the off-row writer, v1.11 pods keep serving GraphQL (and through it MCP and
// dashboards) from rows this writer leaves, so every writer test also reads through this
// copy. It is SNAPSHOT code: LatestMeasurementsByDeviceToken and hydrateLatestText of
// backend/services/device-state/model as v1.11 carries them (api.go and
// latest_text_storage.go). Never derive it from the live reader — the live reader is the
// thing that may change, and this is the reader that must keep working while it does.

func v111LatestMeasurementsByDeviceToken(db *gorm.DB, deviceToken string) ([]*LatestMeasurement, error) {
	found := make([]*LatestMeasurement, 0)
	var options []*sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		options = append(options, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("device_token = ?", deviceToken).Order("name asc").Find(&found).Error; err != nil {
			return err
		}
		return v111HydrateLatestText(tx, found, deviceToken)
	}, options...)
	if err != nil {
		return nil, err
	}
	return found, nil
}

func v111HydrateLatestText(tx *gorm.DB, rows []*LatestMeasurement, deviceToken string) error {
	names := make([]string, 0)
	for _, row := range rows {
		if row.TextValue == nil && !row.Value.Valid && len(row.TextDigest) != 0 {
			names = append(names, row.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	var texts []LatestMeasurementText
	for start := 0; start < len(names); start += rdb.MaxLookupKeys {
		var chunk []LatestMeasurementText
		if err := rdb.FindByKeys(tx.Where("device_token = ?", deviceToken), &chunk, "name", names[start:min(start+rdb.MaxLookupKeys, len(names))]); err != nil {
			return err
		}
		texts = append(texts, chunk...)
	}
	type key struct{ tenant, name string }
	byKey := make(map[key]*LatestMeasurementText, len(texts))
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

// v111ServedText is the textValue a v1.11 pod serves for token's reading name.
func v111ServedText(t *testing.T, api *Api, ctx context.Context, token, name string) *string {
	t.Helper()
	rows, err := v111LatestMeasurementsByDeviceToken(api.RDB.DB(ctx), token)
	require.NoError(t, err)
	var found *LatestMeasurement
	for _, row := range rows {
		if row.Name == name {
			require.Nil(t, found, "a tenant's device has only one reading per name")
			found = row
		}
	}
	require.NotNil(t, found, "a v1.11 pod finds no reading %s/%s", token, name)
	return found.TextValue
}
