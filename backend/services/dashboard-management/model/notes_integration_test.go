// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// dashboard_notes on a real PostgreSQL, through the real migration chain.
package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

func TestPostgresNotesInARange(t *testing.T) { checkNotesInARange(t, pgApi(t)) }

// A writer waits for one that is adding the dashboard's last allowed note, and counts it.
func TestPostgresNoteCapHoldsUnderConcurrentWriters(t *testing.T) {
	api := pgApi(t)
	api.noteLimit = 2
	noteBoard(t, api, "d1")
	at := "2027-01-01T00:00:00Z"
	first := addNote(t, api, "d1", "a", at, "")

	// A writer that has added the last note the limit allows, and not committed it yet.
	holder := api.RDB.DB(noteCtx("ana")).Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	require.NoError(t, holder.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
		Where("id = ?", first.DashboardID).First(&Dashboard{}).Error)
	last := *first
	last.ID = uuid.NewString()
	require.NoError(t, holder.Create(&last).Error)
	var pid int
	require.NoError(t, holder.Raw("SELECT pg_backend_pid()").Row().Scan(&pid))

	second := make(chan error, 1)
	go func() {
		_, err := api.CreateDashboardNote(noteCtx("ana"), noteRequest("d1", "c", at, ""))
		second <- err
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := holder.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).
			Row().Scan(&waiting)
		return err == nil && waiting
	}, 20*time.Second, 10*time.Millisecond, "the second writer never waited for the first")
	require.NoError(t, holder.Commit().Error)
	require.ErrorIs(t, <-second, ErrNoteLimit, "it counted before the first writer's note was there")
}

// A pod of the previous release deletes a dashboard with statements that name no note, and the
// table refuses a half-named device and a backward range.
func TestPostgresNotesCascadeAndAreChecked(t *testing.T) {
	api := pgApi(t)
	noteBoard(t, api, "d1")
	n := addNote(t, api, "d1", "a", "2027-01-01T00:00:00Z", "2027-01-01T01:00:00Z")
	sys := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	require.Error(t, sys.Exec(`UPDATE "dashboard-management".dashboard_notes SET device_token = 'p' WHERE id = ?`, n.ID).Error)
	require.Error(t, sys.Exec(`UPDATE "dashboard-management".dashboard_notes SET ends_at = starts_at WHERE id = ?`, n.ID).Error)
	require.NoError(t, sys.Exec(`DELETE FROM "dashboard-management".dashboards WHERE id = ?`, n.DashboardID).Error)
	var left int64
	require.NoError(t, sys.Model(&DashboardNote{}).Count(&left).Error)
	require.Zero(t, left, "a note outlived its dashboard")
}

// A member limited to a customer reads notes through the dashboard's share, on the real server.
func TestPostgresScopedNoteReads(t *testing.T) {
	api := pgApi(t)
	pgDashboard(t, api, "d-acme", "customer:acme")
	pgDashboard(t, api, "d-globex", "customer:globex")
	for _, board := range []string{"d-acme", "d-globex"} {
		addNote(t, api, board, "whole board", "2027-01-01T00:00:00Z", "")
		n := addNote(t, api, board, "one device", "2027-01-01T00:00:00Z", "")
		require.NoError(t, api.RDB.DB(noteCtx("ana")).Model(n).Updates(map[string]any{"device_token": "pump-1", "device_id": 7}).Error)
	}
	found, err := api.DashboardNotes(pgMember("customer:acme"), DashboardNoteSearchCriteria{DashboardToken: "d-acme"})
	require.NoError(t, err)
	require.Len(t, found.Results, 1)
	require.Equal(t, "whole board", found.Results[0].Body)
	_, err = api.DashboardNotes(pgMember("customer:acme"), DashboardNoteSearchCriteria{DashboardToken: "d-globex"})
	require.Error(t, err)
}
