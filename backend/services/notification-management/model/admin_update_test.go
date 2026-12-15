// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"gorm.io/gorm"
)

func TestUpdateNotificationPolicyKeepsConcurrentName(t *testing.T) {
	api, db := staleTestApi(t)
	ctx := tenantCtx("A")
	seedStalePolicy(t, api, ctx)
	in := injectWriterAfterRead(t, db, stalePolicyToken)
	in.armed.Store(true)
	_, err := api.UpdateNotificationPolicy(ctx, stalePolicyToken, &NotificationPolicyUpdateRequest{
		Description: dcgraphql.OptionalStringOf("mine"),
	}, nil)
	if err != nil || in.fired.Load() != 1 || in.err != nil || in.affected != 1 {
		t.Fatalf("update=%v, writer=%+v", err, in)
	}
	after := readStalePolicy(t, api, ctx)
	if after.Name.String != "other writer" || after.Description.String != "mine" {
		t.Fatalf("lost edit: name=%q description=%q", after.Name.String, after.Description.String)
	}
}

func TestUpdateNotificationPolicyAfterDelete(t *testing.T) {
	t.Run("unconditional", func(t *testing.T) { testPolicyAfterDelete(t, false) })
	t.Run("guarded", func(t *testing.T) { testPolicyAfterDelete(t, true) })
}

func testPolicyAfterDelete(t *testing.T, guarded bool) {
	api, db := staleTestApi(t)
	ctx := tenantCtx("A")
	seedStalePolicy(t, api, ctx)
	var expected *string
	if guarded {
		version := versionOf(readStalePolicy(t, api, ctx))
		expected = &version
	}
	const hook = "test:delete_policy_after_read"
	deleted := false
	if err := db.Callback().Query().After("gorm:after_query").Register(hook, func(tx *gorm.DB) {
		if deleted || tx.Statement.Table != "notification_policies" {
			return
		}
		res := tx.Session(&gorm.Session{NewDB: true}).Exec("DELETE FROM notification_policies WHERE token = ?", stalePolicyToken)
		deleted = res.Error == nil && res.RowsAffected == 1
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Query().Remove(hook) })
	_, err := api.UpdateNotificationPolicy(ctx, stalePolicyToken, &NotificationPolicyUpdateRequest{
		Name: dcgraphql.OptionalStringOf("mine"),
	}, expected)
	rows, readErr := api.NotificationPoliciesByToken(ctx, []string{stalePolicyToken})
	if !deleted || !errors.Is(err, gorm.ErrRecordNotFound) || readErr != nil || len(rows) != 0 {
		t.Fatalf("deleted=%t update=%v read=%v rows=%d", deleted, err, readErr, len(rows))
	}
}

// A rename loads the channel before its transaction. Another writer that lands between that
// read and the rename's write must keep its change, and a channel deleted in that window must
// stay deleted: a whole-row Save would revert the first and re-insert the second.
func TestRenameNotificationChannelFromStaleRead(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		deleted   bool
	}{
		{"concurrent disable survives", "UPDATE notification_channels SET enabled = false, name = 'other writer' WHERE token = ?", false},
		{"concurrent delete stays deleted", "UPDATE notification_channels SET deleted_at = '2030-01-01 00:00:00' WHERE token = ?", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, db := staleTestApi(t)
			ctx := tenantCtx("A")
			if _, err := api.CreateNotificationChannel(ctx, &NotificationChannelCreateRequest{
				Token: "smtp-old", ChannelType: ChannelTypeSMTP, Enabled: true,
			}); err != nil {
				t.Fatalf("create: %v", err)
			}
			const hook = "test:channel_writer_after_read"
			fired := false
			if err := db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
				if fired || tx.Statement.Table != "notification_channels" {
					return
				}
				fired = true
				if err := tx.Session(&gorm.Session{NewDB: true}).Exec(tc.sql, "smtp-old").Error; err != nil {
					t.Errorf("interleaved writer: %v", err)
				}
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Callback().Query().Remove(hook) })

			got, err := api.RenameNotificationChannel(ctx, "smtp-old", "smtp-new")
			if !fired {
				t.Fatal("the interleaved writer never ran")
			}
			_ = db.Callback().Query().Remove(hook)
			rows, readErr := api.NotificationChannelsByToken(ctx, []string{"smtp-old", "smtp-new"})
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.deleted {
				if !errors.Is(err, gorm.ErrRecordNotFound) || len(rows) != 0 {
					t.Fatalf("rename of a deleted channel: err=%v, live rows=%d", err, len(rows))
				}
				return
			}
			if err != nil || len(rows) != 1 {
				t.Fatalf("rename: err=%v rows=%d", err, len(rows))
			}
			stored := rows[0]
			if stored.Token != "smtp-new" || stored.Enabled || stored.Name.String != "other writer" {
				t.Fatalf("lost the concurrent edit: token=%q enabled=%t name=%q", stored.Token, stored.Enabled, stored.Name.String)
			}
			if got.Enabled || !got.UpdatedAt.Equal(stored.UpdatedAt) || !got.UpdatedAt.After(time.Time{}) {
				t.Fatalf("response is not the stored row: %+v", got)
			}
		})
	}
}
