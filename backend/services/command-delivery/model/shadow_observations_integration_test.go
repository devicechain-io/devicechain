// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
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
		require.NoError(t, installShadowPublishers(tx))
		require.NoError(t, tx.Exec("EXECUTE old_boot; DEALLOCATE old_boot").Error)
		require.NoError(t, tx.SavePoint("pin_drift").Error)
		require.NoError(t, tx.Exec("ALTER TABLE command_shadow_publishers DROP CONSTRAINT shadow_publisher_instance").Error)
		require.ErrorContains(t, installShadowPublishers(tx), "unexpected command shadow publisher storage")
		require.NoError(t, tx.RollbackTo("pin_drift").Error)
		require.NoError(t, tx.SavePoint("before_drift").Error)
		require.NoError(t, tx.Exec("ALTER TABLE command_shadow_observations DROP CONSTRAINT shadow_observation_instance").Error)
		require.Error(t, NewShadowObservationsSchema().Migrate(tx))
		return tx.RollbackTo("before_drift").Error
	}))
	b := registerReviewBoot(t, db, "cd")
	require.ErrorContains(t, db.Exec("UPDATE command_shadow_publishers SET node_uid='replaced'").Error, "immutable publisher")
	require.ErrorContains(t, db.Exec("DELETE FROM command_shadow_publishers").Error, "immutable publisher")
	peer := registerTestBoot(t, NewApi(api.RDB), "other", "v2")
	require.ErrorContains(t, db.Exec("INSERT INTO command_shadow_publishers SELECT ?,pod_uid,node_uid,container_id,container_started_at,process_started_at,'unsafe' FROM command_shadow_publishers", peer.BootID).Error, "shadow_publisher_instance")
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

func TestClaimsV20CDBrokerChangeSurvivesReviewTakeover(t *testing.T) {
	ctx := core.WithSystemContext(t.Context())
	db := newPostgresApiOn(t, "dcshadowbrokertakeover").RDB.Database.WithContext(ctx)
	for name, change := range map[string]func(*cj.ShadowCensusObservation){
		"StatefulSet": func(e *cj.ShadowCensusObservation) { e.StatefulSetUID = "replacement" },
		"pod": func(e *cj.ShadowCensusObservation) {
			member := e.Broker.Servers["dc-nats-1"]
			member.PodUID = "replacement"
			e.BrokerPods["dc-nats-1"], e.Broker.Servers["dc-nats-1"] = member.PodUID, member
		},
		"server": func(e *cj.ShadowCensusObservation) {
			member := e.Broker.Servers["dc-nats-1"]
			member.ID = "replacement"
			e.Broker.Servers["dc-nats-1"] = member
		},
	} {
		t.Run(name, func(t *testing.T) {
			boot := registerReviewBoot(t, db, name)
			first := shadowReview{db: db}
			l, err := first.begin(ctx, boot.BootID)
			require.NoError(t, err)
			e := cleanShadowLook(l)
			change(&e)
			require.ErrorIs(t, first.finish(ctx, l, e), errReviewBrokers)

			// A new replica cannot open a fresh pair, even if the original
			// roster has returned or the replacement has settled.
			second := shadowReview{db: reopenPostgresApi(t, "dcshadowbrokertakeover", len(Migrations)).RDB.Database}
			l, err = second.begin(ctx, boot.BootID)
			require.ErrorIs(t, err, errReviewBrokers)
			require.Empty(t, l)
			r := reviewRecord(t, db, boot.BootID, 1)
			require.Equal(t, shadowBrokerChanged, r.State)
			require.Empty(t, r.FirstLook)
		})
	}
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
		row := registerReviewBoot(t, db, "cd")
		b := row.ShadowBoot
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

// This witness models a pre-companion registry writer with synthetic SQL and runs
// the current purge. Published v1.18 never registered a boot. Its image overlap
// needs separate qualification. An open insert delays the foreign key, a purge
// can finish, and a lock timeout must leave a clean retry.
func TestClaimsV20CDPublisherInstallMeetsOldWriters(t *testing.T) {
	ctx := core.WithSystemContext(t.Context())
	api := newPostgresApiOn(t, "dcpublisherinstall")
	db := api.RDB.Database.WithContext(ctx)
	session := func() *gorm.DB { return db.Session(&gorm.Session{NewDB: true, Context: ctx}) }
	begin := func() (*gorm.DB, int) {
		tx := db.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		var pid int
		require.NoError(t, tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
		return tx, pid
	}
	blockedBy := func(pid int, why string) {
		t.Helper()
		require.Eventually(t, func() bool {
			var n int64
			return session().Raw("SELECT count(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))", pid).Scan(&n).Error == nil && n == 1
		}, 10*time.Second, 5*time.Millisecond, why)
	}
	// The columns that a pod from before the publisher table names, and no others.
	oldInsert := func(tx *gorm.DB, id string) error {
		return tx.Exec(`INSERT INTO "command-delivery".command_shadow_boots
			(boot_id, pod_name, pod_uid, node_name, release, process_key_id, started_at) VALUES (?,'cd','cd-uid','node','before',?,now())`, id, id).Error
	}
	installed := func() (ok bool) {
		require.NoError(t, session().Raw(`SELECT to_regclass('"command-delivery".command_shadow_publishers') IS NOT NULL`).Scan(&ok).Error)
		return ok
	}
	uninstall := func() {
		require.NoError(t, session().Exec(`DROP TABLE IF EXISTS "command-delivery".command_shadow_publishers`).Error)
		require.NoError(t, session().Exec(`TRUNCATE "command-delivery".command_shadow_boots, "command-delivery".command_shadow_observations`).Error)
	}
	uninstall()

	// A writer that outlasts every attempt. Replay must finish the staged table.
	stuck, _ := begin()
	require.NoError(t, oldInsert(stuck, "stuck"))
	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	err := NewShadowPublishersSchema().Migrate(session().WithContext(short))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.True(t, installed())
	var linked bool
	require.NoError(t, session().Raw(`SELECT EXISTS (SELECT FROM pg_constraint WHERE conname='shadow_publisher_boot')`).Row().Scan(&linked))
	require.False(t, linked)
	require.NoError(t, stuck.Rollback().Error)

	// An old purge is halfway through its deletes, and an old insert is open.
	for _, tenant := range []string{"leaving", "staying"} {
		pgCommand(t, api, core.WithTenant(t.Context(), tenant), "install-"+tenant, "device", CommandQueued, time.Time{}, time.Time{}, "")
	}
	plan, err := tenantpurge.Classify(ctx, session())
	require.NoError(t, err)
	row, rowPID := begin()
	require.NoError(t, row.Exec(`SELECT id FROM "command-delivery".commands WHERE tenant_id = 'leaving' FOR UPDATE`).Error)
	purged := make(chan error, 1)
	go func() {
		_, err := tenantpurge.Sweep(ctx, session(), plan, "leaving", time.Now().UTC(), nil)
		purged <- err
	}()
	blockedBy(rowPID, "the purge did not reach the tenant's commands")
	old, oldPID := begin()
	require.NoError(t, oldInsert(old, "before"))
	done := make(chan error, 1)
	go func() { done <- NewShadowPublishersSchema().Migrate(session()) }()
	blockedBy(oldPID, "the install did not wait for the open insert")
	require.NoError(t, old.Commit().Error)
	require.NoError(t, <-done)
	require.True(t, installed())
	select {
	case err := <-purged:
		t.Fatalf("the purge ended before its row was released: %v", err)
	default:
	}
	require.NoError(t, row.Rollback().Error)
	require.NoError(t, <-purged)
	var tenants []string
	require.NoError(t, session().Raw(`SELECT DISTINCT tenant_id FROM "command-delivery".commands`).Scan(&tenants).Error)
	require.Equal(t, []string{"staying"}, tenants)

	// The old registration survived and still blocks. No pin was made up for it.
	require.ErrorContains(t, api.shadowClear(ctx, nil), "before")
	_, err = shadowReview{db: session()}.begin(ctx, "before")
	require.ErrorContains(t, err, "binding")
	// The same pod can still remove its own row.
	require.NoError(t, session().Exec(`DELETE FROM "command-delivery".command_shadow_boots WHERE boot_id = 'before'`).Error)

	// The other order: an old pod inserts while the install holds the table.
	uninstall()
	require.NoError(t, session().Migrator().CreateTable(&shadowPublisherSnapshot{}))
	install, installPID := begin()
	require.NoError(t, install.Exec(shadowPublisherBootFK).Error)
	require.NoError(t, installShadowPublishers(install))
	go func() { done <- oldInsert(session(), "during") }()
	blockedBy(installPID, "the insert did not wait for the install")
	require.NoError(t, install.Commit().Error)
	require.NoError(t, <-done)
	plan, err = tenantpurge.Classify(ctx, session())
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, session(), plan, "staying", time.Now().UTC(), nil)
	require.NoError(t, err)
	require.ErrorContains(t, api.shadowClear(ctx, nil), "during", "a purge removed an instance registration")
}

// JetStream's NoAck stream stores the publish and withholds its PubAck.
// The count below proves this is an ambiguous write, not a refused request.
func TestShadowPublishSurvivesTakeoverPG(t *testing.T) {
	for _, scenario := range []string{"lost", "replacement", "acknowledged", "refused"} {
		t.Run(scenario, func(t *testing.T) {
			database := "dcshadow_" + scenario
			api := newPostgresApiOn(t, database)
			sys := api.RDB.DB(core.WithSystemContext(t.Context()))
			require.NoError(t, sys.Exec("TRUNCATE command_dispatch_reservations, command_shadow_boots, command_shadow_observations CASCADE").Error)
			peer := reopenPostgresApi(t, database, len(Migrations))
			ctx := core.WithTenant(t.Context(), "acme")
			cmd := pgCommand(t, api, ctx, "send", "pump", CommandQueued, time.Time{}, time.Time{}, "")
			broker := dctest.StartJetStream(t)
			nc, err := nats.Connect(broker.ClientURL())
			require.NoError(t, err)
			t.Cleanup(nc.Close)
			js, err := nc.JetStream()
			require.NoError(t, err)
			lost := scenario == "lost" || scenario == "replacement"
			_, err = js.AddStream(&nats.StreamConfig{Name: "COMMAND", Subjects: []string{"device.pump"}, NoAck: lost})
			require.NoError(t, err)
			for i, replica := range []*Api{api, peer} {
				replica.shadow.boot = registerReviewBoot(t, sys, fmt.Sprintf("cd-%d", i), nc.ConnectedServerId()).ShadowBoot
			}
			type result struct {
				api   *Api
				ctx   context.Context
				leave func()
				nonce string
				won   bool
				err   error
			}
			start := make(chan struct{})
			results := make(chan result, 2)
			for _, replica := range []*Api{api, peer} {
				go func() {
					<-start
					claim, leave, err := replica.enterShadowSend(ctx, true)
					r := result{api: replica, ctx: claim, leave: leave, err: err}
					if err == nil {
						r.nonce, r.won, r.err = replica.MarkSent(claim, cmd.ID)
					}
					results <- r
				}()
			}
			close(start)
			first, other := <-results, <-results
			require.NoError(t, first.err)
			require.NoError(t, other.err)
			defer first.leave()
			defer other.leave()
			if other.won {
				first, other = other, first
			}
			require.True(t, first.won)
			require.False(t, other.won)
			api, peer = first.api, other.api
			boot, claim, nonce := api.shadow.boot, first.ctx, first.nonce
			// The takeover can see the obligation even before a byte was sent.
			require.ErrorContains(t, checkShadowDispatches(peer.RDB.Database, boot.BootID), "unresolved SHADOW handoffs")
			var sendErr error
			if scenario == "refused" {
				sendErr = messaging.ErrDevicePublishUnavailable
			} else {
				send, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				ack, err := nc.RequestWithContext(send, "device.pump", []byte(nonce))
				sendErr = err
				if lost {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				} else {
					require.NoError(t, err)
					require.Contains(t, string(ack.Data), `"stream":"COMMAND"`)
				}
			}
			// In the lost cases the publisher dies before recording any outcome.
			if !lost {
				open, err := SettleShadowPublish(claim, cmd.ID, nonce, sendErr, scenario == "refused")
				require.NoError(t, err)
				require.False(t, open)
			}
			if scenario == "refused" {
				require.NoError(t, api.DeferClaim(ctx, cmd.ID, nonce))
				assertStatus(t, api, ctx, cmd.Token, CommandQueued)
			}
			want := uint64(1)
			if scenario == "refused" {
				want = 0
			}
			info, err := js.StreamInfo("COMMAND")
			require.NoError(t, err)
			require.Equal(t, want, info.State.Msgs)
			if lost {
				// The persisted obligation survives even with no local sockets or sends.
				stopped := NewApi(peer.RDB)
				stopped.shadow.boot = boot
				stopped.Dispatch = &DispatchStore{API: stopped}
				require.ErrorContains(t, stopped.stopShadowSends(ctx, true), "unresolved SHADOW handoffs")
				// Even a stale worker's release cannot return the open command.
				_, moved, err := peer.ReleaseClaim(ctx, cmd.ID, nonce)
				require.NoError(t, err)
				require.False(t, moved)
				_, won, err := peer.MarkSent(ctx, cmd.ID)
				require.NoError(t, err)
				require.False(t, won)
				assertStatus(t, peer, ctx, cmd.Token, CommandSent)

				// A prior pull and a long wait cannot make a new handout safe.
				require.NoError(t, sys.Exec("UPDATE commands SET delivery_attempts=1,sent_time=? WHERE id=?",
					time.Now().Add(-2*PullAckWait), cmd.ID).Error)
				peer.commandBoundary = func(*cj.Row, control.Activation, control.PolicyStamp) control.Action {
					return control.ActionDefer
				}
				old := loadOrFail(t, peer, ctx, cmd.ID)
				// A pull claims under the selection its listing pinned (PullCommands).
				pinned := context.WithValue(ctx, pullSelectionKey{}, pullSelection{})
				pull, err := peer.claimForPull(pinned, old, cmd.DeviceToken)
				require.NoError(t, err)
				require.Nil(t, pull, "HTTP pull reused an uncertain broker send")
			}

			review := shadowReview{db: sys}
			look, err := review.begin(ctx, boot.BootID)
			require.NoError(t, err)
			observed := func(look cj.ShadowLook, id string) cj.ShadowCensusObservation {
				e := cleanShadowLook(look)
				member := e.Broker.Servers["dc-nats-0"]
				member.ID = id
				e.Broker.Servers["dc-nats-0"] = member
				return e
			}
			original := nc.ConnectedServerId()
			require.ErrorContains(t, review.finish(ctx, look, observed(look, original)), "first observation")
			require.NoError(t, sys.Exec("UPDATE command_shadow_observations SET first_at=clock_timestamp()-interval '61 seconds' WHERE boot_id=?", boot.BootID).Error)
			review = shadowReview{db: peer.RDB.DB(core.WithSystemContext(t.Context()))}
			second, err := review.begin(ctx, boot.BootID)
			require.NoError(t, err)
			if scenario == "replacement" {
				broker.Shutdown()
				replacement := dctest.StartJetStream(t)
				require.NotEqual(t, original, replacement.ID())
				require.ErrorIs(t, review.finish(ctx, second, observed(second, replacement.ID())), errReviewBrokers)
				_, err := review.begin(ctx, boot.BootID)
				require.ErrorIs(t, err, errReviewBrokers)
				require.ErrorContains(t, checkShadowDispatches(peer.RDB.Database, boot.BootID), "unresolved SHADOW handoffs")
			} else {
				err := review.finish(ctx, second, observed(second, original))
				if lost {
					require.ErrorContains(t, err, "unresolved SHADOW handoffs")
				} else {
					require.NoError(t, err)
					require.Equal(t, "OBSERVED", reviewRecord(t, sys, boot.BootID, 0).State)
					late := pgCommand(t, api, ctx, "late", "pump", CommandQueued, time.Time{}, time.Time{}, "")
					_, won, err := api.MarkSent(claim, late.ID)
					require.ErrorIs(t, err, gorm.ErrRecordNotFound)
					require.False(t, won, "a cleared boot cannot open another send")
				}
			}
		})
	}
}

func TestShadowClearanceSeesCommittedBeginPG(t *testing.T) {
	api := newPostgresApiOn(t, "dcshadowclearancewait")
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	ctx := core.WithTenant(t.Context(), "acme")
	boot := registerReviewBoot(t, sys, "old")
	cmd := pgCommand(t, api, ctx, "wait", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	review := shadowReview{db: sys}
	firstReview(t, review, boot.BootID)
	require.NoError(t, sys.Exec("UPDATE command_shadow_observations SET first_at=clock_timestamp()-interval '61 seconds' WHERE boot_id=?", boot.BootID).Error)
	second, err := review.begin(ctx, boot.BootID)
	require.NoError(t, err)

	writer := api.RDB.DB(ctx).Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	pending := shadowDispatch{api, boot.ShadowBoot}
	require.NoError(t, pending.lock(writer))
	clear := make(chan error, 1)
	go func() {
		clear <- sys.Connection(func(conn *gorm.DB) error {
			if err := conn.Exec("SET default_transaction_isolation TO 'repeatable read'").Error; err != nil {
				return err
			}
			defer conn.Exec("RESET default_transaction_isolation")
			return (shadowReview{db: conn}).finish(core.WithSystemContext(t.Context()), second, cleanShadowLook(second))
		})
	}()
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, pending.record(writer, cmd, uuid.NewString()))
	require.NoError(t, writer.Commit().Error)
	require.ErrorContains(t, <-clear, "unresolved SHADOW handoffs")
}

// The whole review as user-management drives it. A crash leaves one boot with
// an unresolved send, and a peer that is still running has one of its own.
func TestPublisherReviewClearsStoppedBootPG(t *testing.T) {
	api := newPostgresApiOn(t, "dcpublisherreview")
	api.commandBoundary = func(*cj.Row, control.Activation, control.PolicyStamp) control.Action { return control.ActionDefer }
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	ctx := core.WithTenant(t.Context(), "acme")
	require.NoError(t, sys.Exec("DELETE FROM command_shadow_boots").Error)
	stopped, live := registerReviewBoot(t, sys, "old"), registerReviewBoot(t, sys, "peer")
	if live.BootID < stopped.BootID {
		stopped, live = live, stopped
	}
	require.NoError(t, sys.Create(&shadowBoot{ShadowBoot: cj.ShadowBoot{BootID: "aaa"}, ProcessKeyID: "aaa", StartedAt: time.Now()}).Error)
	send := func(ctx context.Context, token string, boot shadowBoot) (Command, string) {
		cmd, nonce := pgCommand(t, api, ctx, token, "pump", CommandSent, time.Now(), time.Time{}, ""), uuid.NewString()
		require.NoError(t, sys.Exec("UPDATE commands SET dispatch_nonce=? WHERE id=?", nonce, cmd.ID).Error)
		require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			return shadowDispatch{api, boot.ShadowBoot}.record(tx, cmd, nonce)
		}))
		return *cmd, nonce
	}
	lost, nonce := send(ctx, "lost", stopped)
	kept, _ := send(ctx, "kept", live)
	// In another tenant, a row the crash left before its first state change.
	early, _ := send(core.WithTenant(t.Context(), "beta"), "early", stopped)
	require.NoError(t, sys.Exec("UPDATE command_dispatch_reservations SET state='RESERVED' WHERE command_id=?", early.ID).Error)
	state := func(id uint) string {
		var r dispatchReservation
		require.NoError(t, sys.Where("command_id = ?", id).Take(&r).Error)
		return string(r.State)
	}

	list, err := api.ReviewPublisher(t.Context(), cj.PublisherReview{})
	require.NoError(t, err)
	require.Equal(t, []cj.ShadowBoot{stopped.ShadowBoot, live.ShadowBoot}, list.Boots, "a row without a pod hides no other")
	list, err = api.ReviewPublisher(t.Context(), cj.PublisherReview{After: stopped.BootID})
	require.NoError(t, err)
	require.Equal(t, []cj.ShadowBoot{live.ShadowBoot}, list.Boots)

	look := func() *cj.ShadowCensusObservation {
		begun, err := api.ReviewPublisher(t.Context(), cj.PublisherReview{Begin: stopped.BootID})
		require.NoError(t, err)
		require.NotNil(t, begun.Look)
		e := cleanShadowLook(*begun.Look)
		return &e
	}
	_, err = api.ReviewPublisher(t.Context(), cj.PublisherReview{Finish: look()})
	require.ErrorContains(t, err, "first observation")
	_, err = api.ReviewPublisher(t.Context(), cj.PublisherReview{Finish: look()})
	require.ErrorContains(t, err, "repeat the census at or after")
	require.Equal(t, "IN_FLIGHT", state(lost.ID), "one look, or two too close together, ends nothing")

	require.NoError(t, sys.Exec("UPDATE command_shadow_observations SET first_at=clock_timestamp()-interval '61 seconds' WHERE boot_id=?", stopped.BootID).Error)
	second := look()
	remain := sendsRemain{}
	require.ErrorAs(t, shadowReview{db: api.RDB.Database}.finish(t.Context(), second.ShadowLook, *second), &remain)
	_, err = api.ReviewPublisher(t.Context(), cj.PublisherReview{Begin: stopped.BootID})
	require.ErrorContains(t, err, "in progress", "the look stays open while its sends end")
	_, err = api.ReviewPublisher(t.Context(), cj.PublisherReview{Finish: second})
	require.NoError(t, err)
	require.Equal(t, "OBSERVED", reviewRecord(t, sys, stopped.BootID, 0).State)
	require.Equal(t, "HANDED_OFF", state(lost.ID))
	require.Equal(t, "HANDED_OFF", state(early.ID), "every tenant and open state")
	seen := reviewRecord(t, sys, stopped.BootID, 0)
	looks := sha256.Sum256([]byte(seen.FirstLook + seen.SecondLook))
	var ended int64
	require.NoError(t, sys.Model(&handoffReceipt{}).Where("phase = 'HOLDER_STOPPED' AND digest = ?", looks[:]).Count(&ended).Error)
	require.EqualValues(t, 2, ended, "each ending names both looks")
	require.Equal(t, "IN_FLIGHT", state(kept.ID), "a running peer's send was ended")
	assertStatus(t, api, ctx, lost.Token, CommandSent)
	require.Equal(t, nonce, loadOrFail(t, api, ctx, lost.ID).DispatchNonce.String)

	again, err := api.ReviewPublisher(t.Context(), cj.PublisherReview{Finish: second})
	require.NoError(t, err, "a lost final answer")
	require.Equal(t, cj.PublisherReviewed{}, again)
	again, err = api.ReviewPublisher(t.Context(), cj.PublisherReview{Begin: stopped.BootID})
	require.NoError(t, err)
	require.Nil(t, again.Look)
	require.NoError(t, sys.Exec("UPDATE command_dispatch_reservations SET state='RESERVED' WHERE command_id=?", kept.ID).Error)
	require.Error(t, checkShadowDispatches(sys, live.BootID), "a reserved send alone keeps the registration")

	other := newPostgresApiOn(t, "dcpublisherreviewshard")
	require.NoError(t, api.RDB.EnableSharding(controlEvidenceShard("elsewhere"), map[int]*gorm.DB{1: other.RDB.Database}))
	_, err = api.ReviewPublisher(t.Context(), cj.PublisherReview{Begin: live.BootID})
	require.ErrorIs(t, err, errControlDeferred, "sends in a second store would not be seen")
}
