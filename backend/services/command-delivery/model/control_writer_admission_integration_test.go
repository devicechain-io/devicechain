// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/test/writeradmission"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20CDWriterCompatibility(t *testing.T) {
	instance := fmt.Sprintf("dccdwarm%d", time.Now().UnixNano())
	id := NewControlWriterAdmissionSchema().ID
	n := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	open := func(end int) *gorm.DB {
		return postgresApiThrough(t, instance, end).RDB.DB(core.WithSystemContext(t.Context()))
	}
	db := open(n)
	writeradmission.Compatibility(t, db, func() { open(n + 1) }, func(conn *gorm.DB, n int) {
		token := fmt.Sprintf("command%d", n)
		require.NoError(t, conn.Exec(`INSERT INTO commands(tenant_id,token,device_token,name,status)
 VALUES ('peer',?,'pump','start','QUEUED')`, token).Error)
		result := conn.Exec("UPDATE commands SET status='SENT',dispatch_nonce='old' WHERE tenant_id='peer' AND token=?", token)
		require.NoError(t, result.Error)
		require.EqualValues(t, 1, result.RowsAffected)
	}, "command-delivery")
}

func TestClaimsV20CDWriterCatalog(t *testing.T) {
	db := newPostgresApiOn(t, "dccdadmit").RDB.DB(core.WithSystemContext(t.Context()))
	writeradmission.Catalog(t, db, CheckControlWriterAdmission)
}

func TestClaimsV20CDWriterRaceAndReplay(t *testing.T) {
	instance := fmt.Sprintf("dccdraise%d", time.Now().UnixNano())
	open := func() *gorm.DB {
		return newPostgresApiOn(t, instance).RDB.DB(core.WithSystemContext(t.Context()))
	}
	db := open()
	writeradmission.Race(t, db, func() {
		id := NewControlWriterAdmissionSchema().ID
		lost := db.Exec("DELETE FROM command_delivery_migrations WHERE id=?", id)
		require.NoError(t, lost.Error)
		require.EqualValues(t, 1, lost.RowsAffected)
		restarted := open()
		require.NoError(t, CheckControlWriterAdmission(restarted))
		var marker string
		require.NoError(t, restarted.Raw("SELECT id FROM command_delivery_migrations WHERE id=?", id).Row().Scan(&marker))
		require.Equal(t, id, marker)
	}, []string{"commands", "command_batches", "command_control_verdicts", "command_dispatch_reservations", "command_dispatch_gates", "control_handoff_receipts", "control_route_exclusions"})
}
