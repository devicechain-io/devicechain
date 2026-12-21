// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20CDObservedClearance(t *testing.T) {
	ctx := core.WithSystemContext(t.Context())
	api := newPostgresApiOn(t, "dcshadowobservation")
	db := api.RDB.Database.WithContext(ctx)
	require.NoError(t, db.Exec("TRUNCATE command_shadow_publishers, command_shadow_boots, command_shadow_observations").Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec("PREPARE old_boot AS SELECT * FROM command_shadow_boots; EXECUTE old_boot").Error)
		require.NoError(t, NewShadowObservationsSchema().Migrate(tx))
		require.NoError(t, NewShadowPublishersSchema().Migrate(tx))
		require.NoError(t, tx.Exec("EXECUTE old_boot; DEALLOCATE old_boot").Error)
		require.NoError(t, tx.SavePoint("pin_drift").Error)
		require.NoError(t, tx.Exec("ALTER TABLE command_shadow_publishers DROP CONSTRAINT shadow_publisher_instance").Error)
		require.ErrorContains(t, NewShadowPublishersSchema().Migrate(tx), "unexpected command shadow publisher storage")
		require.NoError(t, tx.RollbackTo("pin_drift").Error)
		require.NoError(t, tx.SavePoint("before_drift").Error)
		require.NoError(t, tx.Exec("ALTER TABLE command_shadow_observations DROP CONSTRAINT shadow_observation_instance").Error)
		require.Error(t, NewShadowObservationsSchema().Migrate(tx))
		return tx.RollbackTo("before_drift").Error
	}))
	b := registerTestBoot(t, api, "cd", "v2")
	seedPublisher(t, db, b)
	require.ErrorContains(t, db.Exec("UPDATE command_shadow_publishers SET node_uid='replaced'").Error, "immutable publisher")
	require.ErrorContains(t, db.Exec("DELETE FROM command_shadow_publishers").Error, "immutable publisher")
	peer := registerTestBoot(t, NewApi(api.RDB), "other", "v2")
	require.ErrorContains(t, db.Exec("INSERT INTO command_shadow_publishers SELECT ?,pod_uid,node_uid,container_id,container_started_at,'unsafe' FROM command_shadow_publishers", peer.BootID).Error, "shadow_publisher_instance")
	s := shadowReview{db: db, fixtureClock: func() time.Time { panic("must use the database clock") }}
	// Check exclusion deterministically. A race alone can pass without the
	// lock if the second goroutine runs after the first commit.
	rollback := errors.New("end lock probe")
	require.ErrorIs(t, s.locked(ctx, b.BootID, func(_ *gorm.DB, _ shadowBoot, _ *shadowObservation, _ time.Time) error {
		probe := db.Raw("SELECT boot_id FROM command_shadow_boots WHERE boot_id = ? FOR SHARE NOWAIT", b.BootID).Scan(new(string))
		require.True(t, rdb.IsLockNotAvailable(probe.Error), "another connection read the row for share")
		return rollback
	}), rollback)
	_, err := s.begin(ctx, peer.BootID)
	require.ErrorContains(t, err, "binding")
	firstReview(t, s, b.BootID)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	var exempt bool
	for _, entry := range plan.OfClass(tenantpurge.ClassExempt) {
		if entry.Table.Schema == "command-delivery" && entry.Table.Name == "command_shadow_observations" {
			exempt = true
		}
	}
	require.True(t, exempt)
	require.Error(t, db.Exec("UPDATE command_shadow_observations SET tenant_id='unsafe'").Error)
	early, err := s.begin(ctx, b.BootID)
	require.NoError(t, err)
	require.ErrorContains(t, s.finish(ctx, early, cleanShadowLook(early)), "at or after")

	// Advance only the fixture's first stamp. The second starts on the
	// database clock and never consults either worker's host clock.
	require.NoError(t, db.Exec("UPDATE command_shadow_observations SET first_at=clock_timestamp()-interval '61 seconds'").Error)
	second, err := s.begin(ctx, b.BootID)
	require.NoError(t, err)
	e := cleanShadowLook(second)
	// An intercepted delete must not produce a clearance audit.
	require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION skip_clearance() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NULL; END$$;
		CREATE TRIGGER skip_clearance BEFORE DELETE ON command_shadow_boots FOR EACH ROW EXECUTE FUNCTION skip_clearance()`).Error)
	t.Cleanup(func() {
		require.NoError(t, db.WithContext(context.WithoutCancel(ctx)).Exec("DROP FUNCTION IF EXISTS skip_clearance() CASCADE").Error)
	})
	require.ErrorIs(t, s.finish(ctx, second, e), errReviewChanged)
	require.Equal(t, "CHECKING", reviewRecord(t, db, b.BootID, 1).State)
	require.NoError(t, db.Exec("DROP FUNCTION skip_clearance() CASCADE").Error)
	// Refuse the audit after DELETE. Both the registration and the
	// outstanding challenge must still be present after rollback.
	require.NoError(t, db.Exec("ALTER TABLE command_shadow_observations ADD CONSTRAINT fail_audit CHECK (state <> 'OBSERVED')").Error)
	t.Cleanup(func() {
		require.NoError(t, db.WithContext(context.WithoutCancel(ctx)).Exec("ALTER TABLE command_shadow_observations DROP CONSTRAINT IF EXISTS fail_audit").Error)
	})
	require.ErrorContains(t, s.finish(ctx, second, e), "fail_audit")
	require.Equal(t, "CHECKING", reviewRecord(t, db, b.BootID, 1).State)
	require.NoError(t, db.Exec("ALTER TABLE command_shadow_observations DROP CONSTRAINT fail_audit").Error)

	start := make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		replica := shadowReview{db: db.Session(&gorm.Session{NewDB: true})}
		go func() { <-start; done <- replica.finish(ctx, second, e) }()
	}
	close(start)
	for range 2 {
		require.NoError(t, <-done)
	}
	r := reviewRecord(t, db, b.BootID, 0)
	require.Equal(t, "OBSERVED", r.State)
	var pins int64
	require.NoError(t, db.Model(&shadowPublisher{}).Count(&pins).Error)
	require.Zero(t, pins)
	require.NotNil(t, r.ObservedAt)
	require.False(t, r.BeganAt.Before(r.FirstAt.Add(shadowLookWait)), "the second look began too early")
	require.Contains(t, r.FirstLook, "dc-nats-2")
	require.Contains(t, r.SecondLook, second.LookID)
	require.Contains(t, r.Registration, b.PodUID)
	require.NoError(t, db.Where("boot_id = ?", peer.BootID).Take(&shadowBoot{}).Error)
	// Finish is idempotent even after a new caller loses the reply.
	require.NoError(t, s.finish(ctx, second, e))
	replay, err := s.begin(ctx, b.BootID)
	require.NoError(t, err)
	require.Empty(t, replay)
}

// A process that loses the answer to its insert adds the same key again and deletes it in one
// transaction. Clearance must neither see that row nor leave one behind when the two overlap.
func TestClaimsV20CDClearanceMeetsTheUndo(t *testing.T) {
	ctx := core.WithSystemContext(t.Context())
	api := newPostgresApiOn(t, "dcshadowobservation")
	db := api.RDB.Database.WithContext(ctx)
	require.NoError(t, db.Exec("TRUNCATE command_shadow_publishers, command_shadow_boots, command_shadow_observations").Error)
	s := shadowReview{db: db}

	for _, cleared := range []bool{false, true} {
		b := registerTestBoot(t, NewApi(api.RDB), "cd", "v2")
		seedPublisher(t, db, b)
		var row shadowBoot
		require.NoError(t, db.Where("boot_id = ?", b.BootID).Take(&row).Error)
		undone := make(chan error, 1)
		require.NoError(t, s.locked(ctx, b.BootID, func(tx *gorm.DB, _ shadowBoot, r *shadowObservation, now time.Time) error {
			r.State, r.BeganAt = "RETRY", now
			if cleared {
				r.State, r.ObservedAt = "OBSERVED", &now
				require.NoError(t, deleteShadowBoot(tx, b.BootID))
			}
			go func() { undone <- undoShadowBoot(db.Session(&gorm.Session{NewDB: true, Context: ctx}), row) }()
			require.Eventually(t, func() bool {
				var waiting int64
				return tx.Raw("SELECT count(*) FROM pg_stat_activity WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid))").Scan(&waiting).Error == nil && waiting == 1
			}, 10*time.Second, 10*time.Millisecond, "the undo did not wait for the review")
			return nil
		}))
		require.NoError(t, <-undone)
		want := "RETRY"
		if cleared {
			want = "OBSERVED"
		}
		require.Equal(t, want, reviewRecord(t, db, b.BootID, 0).State)

		// The second insert is not committed, so there is nothing to review yet.
		again := db.Begin()
		require.NoError(t, again.Error)
		defer again.Rollback()
		require.NoError(t, again.Create(&row).Error)
		look, err := s.begin(ctx, b.BootID)
		require.Empty(t, look)
		if cleared {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, errReviewGone)
		}
		require.NoError(t, again.Rollback().Error)
		require.Equal(t, want, reviewRecord(t, db, b.BootID, 0).State)
	}
}
