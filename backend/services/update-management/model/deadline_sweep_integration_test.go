// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-update-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newPGDeadlineSweep(t *testing.T) (*Api, time.Time) {
	t.Helper()
	ctx := t.Context()
	host, port := itServer(t)
	const instance = "updatedeadlineit"
	require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, "postgres", "postgres", instance, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "update-management"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]any{
			"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
		}},
	}
	require.NoError(t, mgr.ExecuteInitialize(ctx))
	sqlDB, err := mgr.Database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	db := mgr.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec("TRUNCATE TABLE update_attempts, update_assignments").Error)
	var now time.Time
	require.NoError(t, db.Raw("SELECT clock_timestamp()").Scan(&now).Error)
	api := &Api{RDB: mgr, Policy: testPolicy}
	api.SetControlPolicySource(ordinaryPolicy)
	return api, now
}

func seedDeadlineAttempts(t *testing.T, api *Api, tenant, prefix string, at time.Time, count int) []UpdateAttempt {
	t.Helper()
	db := api.RDB.DB(core.WithTenant(t.Context(), tenant))
	assignments := make([]UpdateAssignment, count)
	for i := range assignments {
		token := fmt.Sprintf("%s-%d", prefix, i)
		assignments[i] = UpdateAssignment{Token: token, DeviceToken: token, Component: "firmware"}
	}
	require.NoError(t, db.CreateInBatches(&assignments, 200).Error)
	attempts := make([]UpdateAttempt, count)
	for i, a := range assignments {
		attempts[i] = UpdateAttempt{Token: a.Token, AssignmentId: a.ID, DeviceToken: a.DeviceToken,
			Component: a.Component, State: string(ota.StateQueued), LastReportAt: at, Version: 1}
	}
	require.NoError(t, db.CreateInBatches(&attempts, 200).Error)
	return attempts
}

func TestDeadlineSweepIgnoresFastReplicaClockOnPostgres(t *testing.T) {
	api, now := newPGDeadlineSweep(t)
	desired := &recorder{}
	api.Desired = desired
	api.Clock = func() time.Time { return now.Add(time.Hour) }
	row := seedDeadlineAttempts(t, api, "a", "fresh", now.Add(-30*time.Minute), 1)[0]
	db := api.RDB.DB(core.WithTenant(t.Context(), "a"))

	res, err := api.SweepDeadlines(t.Context(), 200)
	require.NoError(t, err)
	require.Zero(t, res.TimedOut, "a replica one hour ahead timed out a fresh attempt")
	var stored UpdateAttempt
	require.NoError(t, db.First(&stored, row.ID).Error)
	require.Equal(t, string(ota.StateQueued), stored.State)
	require.Empty(t, desired.kinds(t, row.DeviceToken))

	require.NoError(t, db.Model(&stored).Update("last_report_at", now.Add(-2*time.Hour)).Error)
	res, err = api.SweepDeadlines(t.Context(), 200)
	require.NoError(t, err)
	require.Equal(t, 1, res.TimedOut, "the truly overdue attempt must still expire")
	require.Equal(t, []string{ota.KindUpdateCancel}, desired.kinds(t, row.DeviceToken))
}

func TestDeadlineSweepGetsPastFourThousandFailedWritesOnPostgres(t *testing.T) {
	api, now := newPGDeadlineSweep(t)
	seedDeadlineAttempts(t, api, "a", "bad", now.Add(-3*time.Hour), 4000)
	tail := seedDeadlineAttempts(t, api, "a", "tail", now.Add(-3*time.Hour), 1)[0]
	other := seedDeadlineAttempts(t, api, "b", "other", now.Add(-2*time.Hour), 1)[0]
	failure := errors.New("deadline write refused for the failing prefix")
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:deadline-prefix", func(tx *gorm.DB) {
		if row, ok := tx.Statement.Model.(*UpdateAttempt); ok && strings.HasPrefix(row.Token, "bad-") {
			tx.AddError(failure)
		}
	}))

	for range 2 {
		res, err := api.SweepDeadlines(t.Context(), 200)
		require.NoError(t, err)
		require.Positive(t, res.Failed, "the failing prefix must have been exercised")
		require.ErrorIs(t, res.LastErr, failure)
	}
	for _, check := range []struct {
		tenant string
		row    UpdateAttempt
		msg    string
	}{
		{"b", other, "tenant B must get a turn within two passes"},
		{"a", tail, "tenant A must resume beyond its failed prefix within two passes"},
	} {
		var stored UpdateAttempt
		db := api.RDB.DB(core.WithTenant(t.Context(), check.tenant))
		require.NoError(t, db.First(&stored, check.row.ID).Error)
		require.Equal(t, string(ota.StateTimedOut), stored.State, check.msg)
	}
}
