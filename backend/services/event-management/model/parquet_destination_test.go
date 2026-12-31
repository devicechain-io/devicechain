// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var target = ParquetTarget{"https://storage.example", "west", "events"}

func destinations(t *testing.T, db *gorm.DB, tenant string) ParquetDestinations {
	t.Helper()
	kp, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	require.NoError(t, err)
	return ParquetDestinations{db.WithContext(core.WithTenant(t.Context(), tenant)), secrets.NewStore(db, kp), []string{"storage.example"}}
}

func destinationDB(t *testing.T) ParquetDestinations {
	t.Helper()
	db := claimDB(t)
	require.NoError(t, NewParquetDestinationSchema().Migrate(db))
	return destinations(t, db, "acme")
}

func initialDestination(t *testing.T, s ParquetDestinations) ParquetDestination {
	t.Helper()
	d, err := s.SaveDestination(time.Time{}, 0, target, []byte("first"))
	require.NoError(t, err)
	require.EqualValues(t, 1, d.Generation)
	return d
}

func TestDestinationRotationRollback(t *testing.T) {
	s := destinationDB(t)
	d := initialDestination(t, s)
	// Fail after writing the new envelope, at the destination update.
	stop := errors.New("interrupted")
	require.NoError(t, s.DB.Callback().Update().Before("gorm:update").Register("stop_rotation", func(tx *gorm.DB) {
		if tx.Statement.Table == "parquet_destinations" {
			tx.AddError(stop)
		}
	}))
	_, err := s.SaveDestination(d.Incarnation, d.Generation, target, []byte("replacement"))
	require.Error(t, err)
	got, err := s.Resolve(d)
	require.NoError(t, err)
	require.Equal(t, "first", string(got))
	var rows int64
	require.NoError(t, s.DB.Model(&secrets.Secret{}).Unscoped().Count(&rows).Error)
	require.EqualValues(t, 1, rows)
}

func TestDestinationProbeGeneration(t *testing.T) {
	s := destinationDB(t)
	d := initialDestination(t, s)
	require.NoError(t, s.RecordProbe(d))
	next, err := s.SaveDestination(d.Incarnation, d.Generation, target, []byte("new"))
	require.NoError(t, err)
	require.Equal(t, d.DestinationID, next.DestinationID)
	require.Equal(t, d.Prefix, next.Prefix)
	require.EqualValues(t, 2, next.Generation)
	require.ErrorIs(t, s.RecordProbe(d), ErrParquetRevision)
	var row ParquetDestination
	require.NoError(t, s.DB.First(&row).Error)
	require.EqualValues(t, 1, row.ProbedGeneration)
	require.NotNil(t, row.ProbedAt)
	_, err = s.Resolve(d)
	require.Error(t, err)
	value, err := s.Resolve(next)
	require.NoError(t, err)
	require.Equal(t, "new", string(value))
}

func TestDestinationTenantReference(t *testing.T) {
	s := destinationDB(t)
	d := initialDestination(t, s)
	other := destinations(t, s.DB, "other")
	initialDestination(t, other)
	value, err := other.Resolve(d)
	require.Error(t, err)
	require.Empty(t, value)
}

func TestDestinationAllowedHosts(t *testing.T) {
	s := destinationDB(t)
	for _, endpoint := range []string{"https://storage.example.evil", "http://storage.example", "https://user@storage.example", "https://storage.example/path"} {
		bad := target
		bad.Endpoint = endpoint
		_, err := s.SaveDestination(time.Time{}, 0, bad, []byte("value"))
		require.ErrorIs(t, err, ErrDestination)
	}
	s.Hosts = nil
	_, err := s.SaveDestination(time.Time{}, 0, target, []byte("value"))
	require.ErrorIs(t, err, ErrDestination)
}

func TestDestinationPins(t *testing.T) {
	api, s, d := lifecycleDB(t)
	require.NoError(t, NewParquetPartsSchema().Migrate(s.DB))
	require.NoError(t, NewParquetGapsSchema().Migrate(s.DB))
	changed := target
	changed.Bucket = "elsewhere"
	_, err := s.SaveDestination(time.Now(), 1, changed, []byte("new"))
	require.ErrorIs(t, err, ErrParquetRevision)
	_, err = s.SaveDestination(d.Incarnation, 0, changed, []byte("new"))
	require.ErrorIs(t, err, ErrParquetRevision)
	e := changeDelivery(t, api, s, 0, ParquetActive)
	require.NoError(t, s.DB.Create(&ParquetMarker{TenantId: e.TenantId, ExportID: e.Token, BatchID: 1, Count: 1}).Error)
	require.NoError(t, s.DB.Model(&ParquetJob{}).Where("export_id = ?", e.Token).Update("next_cycle", e.CoverageStart).Error)
	c := ParquetClaims{DB: s.DB}
	run := firstClaim(t, c)
	require.Equal(t, d.DestinationID, run.DestinationID)
	for _, state := range []string{ParquetRunActive, ParquetRunHold} {
		require.NoError(t, s.DB.Model(&run).Update("state", state).Error)
		_, err = s.SaveDestination(d.Incarnation, 1, changed, []byte("new"))
		require.ErrorIs(t, err, ErrDestination)
	}
	_, err = s.SaveDestination(d.Incarnation, 1, target, []byte("rotated"))
	require.NoError(t, err)
	changeDelivery(t, api, s, e.Revision+1, ParquetDraining)
	require.NoError(t, s.DB.Model(&run).Update("state", ParquetRunActive).Error)
	settleSingleMarker(t, c, run)
	_, err = s.SaveDestination(d.Incarnation, 2, changed, []byte("new"))
	require.ErrorIs(t, err, ErrDestination)
	closeEmptyDrain(t, c)
	next, err := s.SaveDestination(d.Incarnation, 2, changed, []byte("new"))
	require.NoError(t, err)
	require.NotEqual(t, d.DestinationID, next.DestinationID)
	require.NotEqual(t, d.Prefix, next.Prefix)
}

func checkDestinationPurge(t *testing.T, db *gorm.DB, plan *tenantpurge.Plan) {
	t.Helper()
	for _, tenant := range []string{"gone", "kept"} {
		initialDestination(t, destinations(t, db, tenant))
	}
	require.NoError(t, NewParquetDestinationSchema().Migrate(db))
	_, err := tenantpurge.Sweep(db.Statement.Context, db, plan, "gone", time.Now().UTC(), nil)
	require.NoError(t, err)
	for _, row := range []any{&ParquetDestination{}, &secrets.Secret{}} {
		var tenants []string
		require.NoError(t, db.Unscoped().Model(row).Pluck("tenant_id", &tenants).Error)
		require.Equal(t, []string{"kept"}, tenants)
	}
}

func TestDestinationPurge(t *testing.T) {
	db := destinationDB(t).DB.WithContext(core.WithSystemContext(t.Context()))
	plan := &tenantpurge.Plan{}
	for _, name := range []string{"parquet_destinations", "secrets"} {
		require.True(t, db.Migrator().HasColumn(name, "tenant_id"))
		plan.Entries = append(plan.Entries, tenantpurge.Entry{
			Table: tenantpurge.Table{Schema: "main", Name: name}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
		})
	}
	checkDestinationPurge(t, db, plan)
}
