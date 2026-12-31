// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"bytes"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// holdPurgedTenants takes, on another connection, the lock a purge pass takes on purged_tenants.
// release gives it up; refused runs after each admission attempt that was turned away by it.
func holdPurgedTenants(t *testing.T, db *gorm.DB, refused func(n int)) (release func()) {
	t.Helper()
	holder := db.Begin()
	require.NoError(t, holder.Error)
	held := true
	release = func() {
		if held {
			held = false
			require.NoError(t, holder.Rollback().Error)
		}
	}
	t.Cleanup(release)
	require.NoError(t, holder.Exec("LOCK TABLE purged_tenants IN ROW EXCLUSIVE MODE").Error)
	n := 0
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("count-fence-refusals", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), "LOCK TABLE purged_tenants IN SHARE MODE") && rdb.IsLockNotAvailable(tx.Error) {
			n++
			refused(n)
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Raw().Remove("count-fence-refusals")) })
	return release
}

func TestCancelTicketLockWarningPostgres(t *testing.T) {
	e, api, _ := assignmentIssuerPG(t)
	ctx, db := e.ctx(), e.mgr.DB(e.ctx())
	v, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	scope, err := api.issuers().capture(ctx)
	require.NoError(t, err)
	e.desired.sent = nil
	var buf bytes.Buffer
	previous := log.Logger
	t.Cleanup(func() { log.Logger = previous })
	log.Logger = zerolog.New(&buf)

	refusals := 0
	release := holdPurgedTenants(t, db, func(n int) { refusals = n })
	err = api.publishCancel(ctx, v.Assignment, v.Attempt.Token, scope)
	release()
	require.True(t, rdb.IsLockNotAvailable(err), "got %v", err)
	require.Equal(t, settleAttempts, refusals)
	require.Empty(t, e.desired.sent)
	require.Contains(t, buf.String(), `"level":"warn"`)
	require.Contains(t, buf.String(), v.Assignment.Token)
}

func TestClaimsV20OTAPublishDuringPurgePostgres(t *testing.T) {
	for _, outlasts := range []bool{false, true} {
		name := "lock released"
		if outlasts {
			name = "lock held"
		}
		t.Run(name, func(t *testing.T) {
			e, api, _ := assignmentIssuerPG(t)
			ctx, db := e.ctx(), e.mgr.DB(e.ctx())
			v, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
			require.NoError(t, err)
			scope, err := api.issuers().capture(ctx)
			require.NoError(t, err)
			e.desired.sent = nil

			refusals := 0
			var release func()
			release = holdPurgedTenants(t, db, func(n int) {
				refusals = n
				// Given up only once an attempt has met it, so no clock decides the outcome.
				if !outlasts {
					release()
				}
			})
			err = api.publishCurrentAssignment(ctx, v, scope)
			release()

			if outlasts {
				require.True(t, rdb.IsLockNotAvailable(err), "got %v", err)
				require.Equal(t, settleAttempts, refusals)
				require.Empty(t, e.desired.sent)
			} else {
				require.NoError(t, err)
				require.Equal(t, 1, refusals)
				require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
			}
			var tickets int64
			require.NoError(t, db.Model(&issuerWork{}).Where("tenant_id = ?", e.tenant).Count(&tickets).Error)
			require.Zero(t, tickets)
		})
	}
}
