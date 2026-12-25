// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-update-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var firstIssuer = issuerBoot{"pod", "boot1"}

func issuerPG(t *testing.T) (issuerStore, context.Context, cj.ActivationProof) {
	t.Helper()
	e := newPGRollouts(t, 1)
	return registerIssuerPG(t, e), e.ctx(), issuerProof(e.tenant)
}

func registerIssuerPG(t *testing.T, e *pgRollouts) issuerStore {
	t.Helper()
	db := e.mgr.DB(core.WithSystemContext(t.Context()))
	var major string
	require.NoError(t, db.Raw("SELECT (current_setting('server_version_num')::int / 10000)::text").Scan(&major).Error)
	require.Contains(t, []string{"16", "17"}, major)
	if want := os.Getenv("DC_IT_PGMAJOR"); want != "" {
		require.Equal(t, want, major)
	}
	require.NoError(t, db.Exec("TRUNCATE control_issuer_boots,control_issuer_fences,control_issuer_receipts,control_issuer_work").Error)
	s := issuerStore{db: e.mgr, enabled: true}
	require.NoError(t, s.register(t.Context(), firstIssuer, ""))
	return s
}

func (s issuerStore) report(t *testing.T, ctx context.Context, p cj.ActivationProof, g int64, b issuerBoot) issuerIdle {
	t.Helper()
	now, err := rdb.WallNow(s.db.DB(ctx), time.Now)
	require.NoError(t, err)
	until := now.Add(time.Minute)
	return issuerIdle{cj.ActivationReceipt{
		ActivationProof: p, Owner: cj.UpdateManagement, Kind: cj.ReceiptIssuerIdle,
		Subject: b.PodUID, Evidence: []byte("signed"), ObservedAt: now, ValidUntil: &until,
	}, b.BootID, g}
}

// pauseIssuerWrite parks the next write to table (a create, or an update of
// an existing row) inside its transaction, holding every lock it took, until
// the returned release runs. It reports the backend that holds them.
func pauseIssuerWrite(t *testing.T, db *gorm.DB, table string, update bool) (<-chan int, func()) {
	t.Helper()
	pid := make(chan int, 1)
	release := make(chan struct{})
	var armed atomic.Bool
	armed.Store(true)
	var once sync.Once
	hook := func(tx *gorm.DB) {
		if tx.Statement.Table != table || !armed.CompareAndSwap(true, false) {
			return
		}
		var backend int
		if err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, "SELECT pg_backend_pid()").Scan(&backend); err != nil {
			tx.AddError(err)
			return
		}
		pid <- backend
		<-release
	}
	if update {
		require.NoError(t, db.Callback().Update().After("gorm:update").Register("pause-issuer", hook))
	} else {
		require.NoError(t, db.Callback().Create().After("gorm:create").Register("pause-issuer", hook))
	}
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	return pid, free
}

// raceIssuer runs first until it is parked inside its write, then starts
// second, gives it the chance to queue behind first's locks, releases first
// and returns both outcomes. blocked says whether second was seen waiting on
// an advisory lock. The caller asserts outcomes BEFORE blocked: a defect that
// stops the wait must fail on the state it produces, not on the wait.
func raceIssuer(t *testing.T, db *gorm.DB, table string, update bool, first, second func() error) (errFirst, errSecond error, blocked bool) {
	t.Helper()
	pid, release := pauseIssuerWrite(t, db, table, update)
	a, b := make(chan error, 1), make(chan error, 1)
	go func() { a <- first() }()
	var holder int
	select {
	case holder = <-pid:
	case err := <-a:
		t.Fatalf("first operation did not pause: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("first operation never reached its write")
	}
	go func() { b <- second() }()
	blocked = waitForIssuerLock(t, db, holder)
	release()
	return <-a, <-b, blocked
}

func TestClaimsV20OTACloseAndStartPostgres(t *testing.T) {
	for _, startFirst := range []bool{false, true} {
		name, table := "close first", "control_issuer_fences"
		if startFirst {
			name, table = "start first", "control_issuer_boots"
		}
		t.Run(name, func(t *testing.T) {
			s, ctx, p := issuerPG(t)
			db := s.db.DB(ctx)
			start := func() error { return s.register(t.Context(), issuerBoot{"peer", "boot2"}, "") }
			fence := func() error { _, err := s.close(ctx, p, []issuerBoot{firstIssuer}); return err }
			first, second := fence, start
			if startFirst {
				first, second = start, fence
			}
			errA, errB, blocked := raceIssuer(t, db, table, false, first, second)
			require.NoError(t, errA)
			if startFirst {
				require.Error(t, errB, "a stale census cannot close")
				var n int64
				require.NoError(t, db.Model(&issuerFence{}).Where("tenant_id = ?", p.TenantId).Count(&n).Error)
				require.Zero(t, n, "no fence may be recorded against a roster that moved")
			} else {
				require.NoError(t, errB)
				_, err := s.begin(ctx, issuerBoot{"peer", "boot2"}, issuerScope{TenantId: p.TenantId})
				require.Error(t, err, "replacement must see the committed fence")
			}
			require.True(t, blocked, "the second operation must queue behind the first")
		})
	}
}

// issuerQuiesced leaves one boot fenced and idle: generation g, its wait.
func issuerQuiesced(t *testing.T) (issuerStore, context.Context, cj.ActivationProof, int64, issuerWait) {
	t.Helper()
	s, ctx, p := issuerPG(t)
	g, err := s.close(ctx, p, []issuerBoot{firstIssuer})
	require.NoError(t, err)
	w, err := s.idle(ctx, p, g, []issuerIdle{s.report(t, ctx, p, g, firstIssuer)})
	require.NoError(t, err)
	return s, ctx, p, g, w
}

// mature models the passage of the drain interval, with the receipts still
// unexpired, so that a refusal afterwards cannot be put down to an immature
// timer.
func mature(t *testing.T, s issuerStore, ctx context.Context, p cj.ActivationProof, w *issuerWait) {
	t.Helper()
	db := s.db.DB(ctx)
	require.NoError(t, db.Exec("UPDATE control_issuer_fences SET fenced_at=fenced_at-interval '20 minutes', quiesced_at=quiesced_at-interval '20 minutes' WHERE tenant_id=?", p.TenantId).Error)
	require.NoError(t, db.Exec("UPDATE control_issuer_receipts SET observed_at=observed_at-interval '20 minutes' WHERE tenant_id=?", p.TenantId).Error)
	w.quiesced, w.sampled, w.started = w.quiesced.Add(-20*time.Minute), w.sampled.Add(-20*time.Minute), w.started.Add(-20*time.Minute)
}

func issuerFenceAt(t *testing.T, s issuerStore, ctx context.Context, tenant string, g int64) issuerFence {
	t.Helper()
	var f issuerFence
	require.NoError(t, s.db.DB(ctx).Where("tenant_id = ? AND generation = ?", tenant, g).First(&f).Error)
	return f
}

func TestClaimsV20OTAReplacementPostgres(t *testing.T) {
	t.Run("control: the matured wait commits", func(t *testing.T) {
		s, ctx, p, g, wait := issuerQuiesced(t)
		mature(t, s, ctx, p, &wait)
		require.NoError(t, s.advance(ctx, p, g, cj.OwnerCommitted, wait))
	})
	s, ctx, p, g, wait := issuerQuiesced(t)
	replacement := issuerBoot{"pod", "boot2"}
	require.NoError(t, s.register(t.Context(), replacement, firstIssuer.BootID))
	mature(t, s, ctx, p, &wait)
	require.Error(t, s.advance(ctx, p, g, cj.OwnerCommitted, wait), "a mature wait of the old generation cannot commit")
	require.Nil(t, issuerFenceAt(t, s, ctx, p.TenantId, g).CommittedAt)
	_, err := s.close(ctx, p, []issuerBoot{replacement})
	require.Error(t, err, "membership change needs another round")
	p.ProofRound++
	next, err := s.close(ctx, p, []issuerBoot{replacement})
	require.NoError(t, err)
	require.Greater(t, next, g)
	f := issuerFenceAt(t, s, ctx, p.TenantId, g)
	require.Equal(t, cj.OwnerQuiesced, f.State)
	require.NotNil(t, f.QuiescedAt)
	f = issuerFenceAt(t, s, ctx, p.TenantId, next)
	require.Equal(t, cj.OwnerFenced, f.State)
	require.Nil(t, f.QuiescedAt)
	_, err = s.idle(ctx, p, next, []issuerIdle{s.report(t, ctx, p, next, firstIssuer)})
	require.Error(t, err)
	_, err = s.idle(ctx, p, next, []issuerIdle{s.report(t, ctx, p, next, replacement)})
	require.NoError(t, err)
}

// A replacement racing the close, idle and release steps, in both commit
// orders. The registry lock decides the order; the state decides the outcome.
func TestClaimsV20OTAReplacementRacePostgres(t *testing.T) {
	replacement := issuerBoot{"pod", "boot2"}
	replace := func(s issuerStore) func() error {
		return func() error { return s.register(t.Context(), replacement, firstIssuer.BootID) }
	}
	t.Run("idle first", func(t *testing.T) {
		s, ctx, p := issuerPG(t)
		g, err := s.close(ctx, p, []issuerBoot{firstIssuer})
		require.NoError(t, err)
		report := s.report(t, ctx, p, g, firstIssuer)
		var wait issuerWait
		idle := func() error { var err error; wait, err = s.idle(ctx, p, g, []issuerIdle{report}); return err }
		errA, errB, blocked := raceIssuer(t, s.db.DB(ctx), "control_issuer_receipts", false, idle, replace(s))
		require.NoError(t, errA)
		require.NoError(t, errB)
		require.Equal(t, cj.OwnerQuiesced, issuerFenceAt(t, s, ctx, p.TenantId, g).State)
		mature(t, s, ctx, p, &wait)
		require.Error(t, s.advance(ctx, p, g, cj.OwnerCommitted, wait), "idle certified a roster the replacement then changed")
		require.True(t, blocked)
	})
	t.Run("replacement first", func(t *testing.T) {
		s, ctx, p := issuerPG(t)
		g, err := s.close(ctx, p, []issuerBoot{firstIssuer})
		require.NoError(t, err)
		report := s.report(t, ctx, p, g, firstIssuer)
		idle := func() error { _, err := s.idle(ctx, p, g, []issuerIdle{report}); return err }
		errA, errB, blocked := raceIssuer(t, s.db.DB(ctx), "control_issuer_boots", false, replace(s), idle)
		require.NoError(t, errA)
		require.Error(t, errB, "idle of the replaced boot cannot be recorded")
		require.Equal(t, cj.OwnerFenced, issuerFenceAt(t, s, ctx, p.TenantId, g).State)
		var n int64
		require.NoError(t, s.db.DB(ctx).Model(&issuerReceipt{}).Where("tenant_id = ?", p.TenantId).Count(&n).Error)
		require.Zero(t, n, "no receipt of the replaced boot survives")
		require.True(t, blocked)
	})
	committed := func(t *testing.T) (issuerStore, context.Context, cj.ActivationProof, int64) {
		s, ctx, p, g, wait := issuerQuiesced(t)
		mature(t, s, ctx, p, &wait)
		require.NoError(t, s.advance(ctx, p, g, cj.OwnerCommitted, wait))
		return s, ctx, p, g
	}
	t.Run("release first", func(t *testing.T) {
		s, ctx, p, g := committed(t)
		release := func() error { return s.advance(ctx, p, g, cj.OwnerReleased, issuerWait{}) }
		errA, errB, blocked := raceIssuer(t, s.db.DB(ctx), "control_issuer_fences", true, release, replace(s))
		require.NoError(t, errA)
		require.NoError(t, errB)
		require.Equal(t, cj.OwnerReleased, issuerFenceAt(t, s, ctx, p.TenantId, g).State)
		require.True(t, blocked)
	})
	t.Run("replacement first", func(t *testing.T) {
		s, ctx, p, g := committed(t)
		release := func() error { return s.advance(ctx, p, g, cj.OwnerReleased, issuerWait{}) }
		errA, errB, blocked := raceIssuer(t, s.db.DB(ctx), "control_issuer_boots", false, replace(s), release)
		require.NoError(t, errA)
		require.Error(t, errB, "a release cannot follow a roster change")
		f := issuerFenceAt(t, s, ctx, p.TenantId, g)
		require.Equal(t, cj.OwnerCommitted, f.State)
		require.Nil(t, f.ReleasedAt)
		require.True(t, blocked)
	})
}

func TestClaimsV20OTAPurgeAndReusePostgres(t *testing.T) {
	s, ctx, p := issuerPG(t)
	scope := issuerScope{TenantId: p.TenantId}
	work, err := s.begin(ctx, firstIssuer, scope)
	require.NoError(t, err)
	g, err := s.close(ctx, p, []issuerBoot{firstIssuer})
	require.NoError(t, err)
	sys := core.WithSystemContext(t.Context())
	db := s.db.Database
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	var direct []string
	for _, entry := range plan.OfClass(tenantpurge.ClassDirect) {
		if entry.Table.Schema == "update-management" && strings.HasPrefix(entry.Table.Name, "control_issuer_") {
			require.Equal(t, "tenant_id", entry.Column)
			direct = append(direct, entry.Table.Name)
		}
	}
	require.ElementsMatch(t, []string{"control_issuer_fences", "control_issuer_boots", "control_issuer_receipts", "control_issuer_work"}, direct)
	epoch := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(sys, db, plan, p.TenantId, epoch, epoch, nil)
	require.NoError(t, err)
	require.Error(t, s.finish(ctx, work))
	_, err = tenantpurge.Sweep(sys, db, plan, p.TenantId, epoch, nil)
	require.NoError(t, err)
	for _, row := range []any{&issuerFence{}, &issuerWork{}, &issuerReceipt{}} {
		var remaining int64
		require.NoError(t, db.WithContext(sys).Model(row).Where("tenant_id = ?", p.TenantId).Count(&remaining).Error)
		require.Zero(t, remaining, "%T survived tenant purge", row)
	}
	var boot issuerRegistration
	require.NoError(t, db.WithContext(sys).Where("boot_id = ?", firstIssuer.BootID).Take(&boot).Error)
	require.False(t, boot.Retired, "the pod still serves other tenants")
	_, err = s.begin(ctx, firstIssuer, scope)
	require.Error(t, err)
	require.NoError(t, tenantpurge.LiftFence(sys, db, plan, p.TenantId, epoch.Add(time.Second), nil))
	_, err = s.close(ctx, p, []issuerBoot{firstIssuer})
	require.Error(t, err)
	_, err = s.begin(ctx, firstIssuer, scope)
	require.Error(t, err, "queued before the purge")
	scope.ErasureEpoch = epoch.UnixMicro()
	fresh, err := s.begin(ctx, firstIssuer, scope)
	require.NoError(t, err)
	// Put the pre-purge ticket back, so that only the floor can refuse it.
	require.NoError(t, s.db.DB(ctx).Create(&work).Error)
	require.Error(t, s.finish(ctx, work), "a ticket of an erased incarnation is not settled by the reused tenant")
	var kept int64
	require.NoError(t, s.db.DB(ctx).Model(&issuerWork{}).Where("work_id = ?", work.WorkID).Count(&kept).Error)
	require.Equal(t, int64(1), kept, "the stale finish must not consume the row")
	require.NoError(t, s.db.DB(ctx).Where("work_id = ?", work.WorkID).Delete(&issuerWork{}).Error)
	require.NoError(t, s.finish(ctx, fresh))
	p.Incarnation++
	floor := scope.ErasureEpoch
	p.ErasureEpoch = &floor
	_, err = s.close(ctx, p, []issuerBoot{firstIssuer})
	require.NoError(t, err)
	stale := issuerProof(p.TenantId)
	_, err = s.idle(ctx, stale, g, []issuerIdle{s.report(t, ctx, stale, g, firstIssuer)})
	require.Error(t, err)
}

func TestClaimsV20OTAIssuerLifecyclePostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	ctx := e.ctx()
	old := e.replica()
	old.issuerEnabledForTest = true
	pod := e.tenant
	require.NoError(t, old.StartControlIssuer(t.Context(), pod))
	before := old.issuerBoot
	require.NoError(t, old.StartControlIssuer(t.Context(), pod))
	require.Equal(t, before, old.issuerBoot)
	scope, _, err := old.issuers().readScope(e.mgr.DB(ctx), e.tenant)
	require.NoError(t, err)
	work, err := old.issuers().begin(ctx, before, scope)
	require.NoError(t, err)

	// Start a fresh API over the same registry without a graceful shutdown.
	next := e.replica()
	next.issuerEnabledForTest = true
	require.NoError(t, next.StartControlIssuer(t.Context(), pod))
	require.NotEqual(t, before.BootID, next.issuerBoot.BootID)
	var registrations []issuerRegistration
	db := e.mgr.DB(t.Context())
	require.NoError(t, db.Where("pod_uid = ?", pod).Order("generation").Find(&registrations).Error)
	require.Len(t, registrations, 2)
	require.Equal(t, before, registrations[0].Issuer)
	require.True(t, registrations[0].Retired)
	require.Equal(t, next.issuerBoot, registrations[1].Issuer)
	require.False(t, registrations[1].Retired)
	_, err = old.issuers().begin(ctx, before, scope)
	require.ErrorIs(t, err, errUpdateDeferred)

	require.NoError(t, old.RetireControlIssuer(t.Context()), "late shutdown leaves the successor live")
	settled, err := next.issuers().begin(ctx, next.issuerBoot, scope)
	require.NoError(t, err)
	require.NoError(t, next.issuers().finish(ctx, settled))
	require.NoError(t, next.RetireControlIssuer(t.Context()))
	require.NoError(t, next.RetireControlIssuer(t.Context()))
	_, err = next.issuers().begin(ctx, next.issuerBoot, scope)
	require.ErrorIs(t, err, errUpdateDeferred)
	require.NoError(t, old.issuers().finish(ctx, work), "the original work survived restart and retirement")
}

func TestClaimsV20OTAStaleIssuerPostgres(t *testing.T) {
	s, ctx, p := issuerPG(t)
	scope := issuerScope{TenantId: p.TenantId}
	work, err := s.begin(ctx, firstIssuer, scope)
	require.NoError(t, err)
	g, err := s.close(ctx, p, []issuerBoot{firstIssuer})
	require.NoError(t, err)
	_, err = s.begin(ctx, firstIssuer, scope)
	require.Error(t, err)
	_, err = s.idle(ctx, p, g, []issuerIdle{s.report(t, ctx, p, g, firstIssuer)})
	require.Error(t, err, "a stream outlives its transaction")
	require.NoError(t, s.finish(ctx, work))
	other := issuerScope{TenantId: "peer"}
	peer, err := s.begin(tenantCtx("peer"), firstIssuer, other)
	require.NoError(t, err)
	require.NoError(t, s.finish(tenantCtx("peer"), peer))
	require.NoError(t, s.register(t.Context(), issuerBoot{"pod", "new"}, firstIssuer.BootID))
	_, err = s.begin(tenantCtx("peer"), firstIssuer, other)
	require.Error(t, err, "old process wakes on an open tenant")
	require.Error(t, s.register(t.Context(), firstIssuer, "new"), "no boot ABA")
}

func TestClaimsV20OTAMigrationPostgres(t *testing.T) {
	s, ctx, p := issuerPG(t)
	db := s.db.DB(core.WithSystemContext(ctx))
	_, err := s.close(ctx, p, []issuerBoot{firstIssuer})
	require.NoError(t, err)
	require.NoError(t, schema.NewIssuerSchema().Migrate(db))
	require.Error(t, db.Exec("UPDATE control_issuer_fences SET state='UNKNOWN'").Error)
	require.Error(t, db.Exec("UPDATE control_issuer_boots SET tenant_id='tenant'").Error)
	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Exec("ALTER TABLE control_issuer_fences DROP CONSTRAINT control_issuer_fences_state_check").Error)
	require.Error(t, schema.NewIssuerSchema().Migrate(tx))
}

func TestClaimsV20OTAQuiescencePostgres(t *testing.T) {
	s, ctx, p := issuerPG(t)
	peer := issuerBoot{"peer", "boot2"}
	require.NoError(t, s.register(t.Context(), peer, ""))
	roster := []issuerBoot{peer, firstIssuer}
	db := s.db.DB(ctx)
	g, err := s.close(ctx, p, roster)
	require.NoError(t, err)
	require.Error(t, s.advance(ctx, p, g, cj.OwnerReleased, issuerWait{}))
	require.Error(t, s.advance(ctx, p, g, "UNKNOWN", issuerWait{}))
	// Leave the fence standing long before the last idle report.
	require.NoError(t, db.Exec("UPDATE control_issuer_fences SET fenced_at=clock_timestamp()-interval '1 hour' WHERE tenant_id=?", p.TenantId).Error)
	before, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	reports := []issuerIdle{s.report(t, ctx, p, g, firstIssuer), s.report(t, ctx, p, g, peer)}
	_, err = s.idle(ctx, p, g, reports[:1])
	require.Error(t, err)
	_, err = s.idle(ctx, p, g, []issuerIdle{reports[0], reports[0]})
	require.Error(t, err)
	w, err := s.idle(ctx, p, g, reports)
	require.NoError(t, err)
	require.False(t, w.quiesced.Before(before), "the timer starts only after complete idle")
	_, err = s.idle(ctx, p, g, reports)
	require.NoError(t, err)
	reports[0].Evidence = []byte("different")
	_, err = s.idle(ctx, p, g, reports)
	require.Error(t, err)
	require.Error(t, s.advance(ctx, p, g, cj.OwnerCommitted, w))
	// Model passage of the full interval, including expiry of the first
	// round. Keep the witness from that round and re-attest in a new one.
	require.NoError(t, db.Exec("UPDATE control_issuer_fences SET quiesced_at=quiesced_at-interval '20 minutes' WHERE tenant_id=?", p.TenantId).Error)
	require.NoError(t, db.Exec("UPDATE control_issuer_receipts SET observed_at=observed_at-interval '20 minutes', valid_until=valid_until-interval '20 minutes' WHERE tenant_id=?", p.TenantId).Error)
	w.quiesced = w.quiesced.Add(-20 * time.Minute)
	w.sampled = w.sampled.Add(-20 * time.Minute)
	w.started = w.started.Add(-20 * time.Minute)
	require.Error(t, s.advance(ctx, p, g, cj.OwnerCommitted, w), "expired observations cannot commit")
	p.ProofRound++
	p.CensusHash = make([]byte, 32)
	p.CensusHash[0] = 1
	next, err := s.close(ctx, p, roster)
	require.NoError(t, err)
	require.Equal(t, g, next)
	require.Error(t, s.advance(ctx, p, g, cj.OwnerCommitted, w))
	_, err = s.idle(ctx, p, g, reports)
	require.Error(t, err)
	fresh, err := s.idle(ctx, p, g, []issuerIdle{s.report(t, ctx, p, g, peer), s.report(t, ctx, p, g, firstIssuer)})
	require.NoError(t, err)
	require.True(t, w.quiesced.Equal(fresh.quiesced))
	require.NoError(t, s.advance(ctx, p, g, cj.OwnerCommitted, w))
	require.Error(t, s.advance(ctx, p, g, cj.OwnerFenced, w))
	require.NoError(t, s.advance(ctx, p, g, cj.OwnerReleased, w))
	require.NoError(t, s.advance(ctx, p, g, cj.OwnerReleased, w))
	require.Error(t, s.advance(ctx, p, g, cj.OwnerCommitted, w))
	_, err = s.close(ctx, p, roster)
	require.Error(t, err)
	_, err = s.begin(ctx, firstIssuer, issuerScope{TenantId: p.TenantId})
	require.Error(t, err, "release is not a SHADOW return")
}

func TestClaimsV20OTADormantPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	api := e.replica()
	db := api.RDB.DB(e.ctx())
	counter := rdbtest.NewStatementCounter("control_issuer")
	api.RDB.Database.Logger = counter
	s := api.issuers()
	require.NoError(t, s.register(t.Context(), issuerBoot{"off", "off"}, ""))
	_, err := s.close(e.ctx(), issuerProof(e.tenant), []issuerBoot{firstIssuer})
	require.Error(t, err)
	all, _ := counter.Counts()
	require.Zero(t, all)
	_, err = api.AssignArtifact(e.ctx(), "dev-0", "fw-2")
	require.NoError(t, err)
	all, marked := counter.Counts()
	require.Positive(t, all)
	require.Zero(t, marked)
	var n int64
	require.NoError(t, db.Model(&issuerRegistration{}).Where("boot_id=?", "off").Count(&n).Error)
	require.Zero(t, n)
}

func TestClaimsV20OTAAdmissionPostgres(t *testing.T) {
	s, ctx, p := issuerPG(t)
	db := s.db.DB(ctx)
	scope := issuerScope{TenantId: p.TenantId}
	require.Error(t, s.admitInTx(db, firstIssuer, scope))
	tx := db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	require.Error(t, s.admitInTx(tx, firstIssuer, scope))
	require.NoError(t, tx.Rollback().Error)

	// An admitted transaction holds off both closure and a purge plant.
	tx = db.Begin()
	defer tx.Rollback()
	require.NoError(t, s.admitInTx(tx, firstIssuer, scope))
	require.Error(t, db.Transaction(func(other *gorm.DB) error {
		return other.Exec("LOCK TABLE purged_tenants IN ROW EXCLUSIVE MODE NOWAIT").Error
	}))
	_, err := s.close(ctx, p, []issuerBoot{firstIssuer})
	require.True(t, rdb.IsLockNotAvailable(err), "%v", err)
	require.NoError(t, tx.Commit().Error)

	// Conversely, take the close lock first. The admission transaction
	// already exists when the fence commits. It must read after waiting.
	tx = db.Begin()
	defer tx.Rollback()
	if _, err = s.locked(tx, scope, true); err != nil {
		t.Fatal(err)
	}
	var pid int
	require.NoError(t, tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	result := make(chan error, 1)
	go func() { _, err := s.begin(ctx, firstIssuer, scope); result <- err }()
	blocked := waitForIssuerLock(t, db, pid)
	require.NoError(t, tx.Create(&issuerFence{TenantId: p.TenantId, State: cj.OwnerFenced, Generation: 1, Registry: 1, ProofRound: 1, BindingHash: make([]byte, 32), CensusHash: p.CensusHash, FencedAt: time.Now()}).Error)
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, <-result, errUpdateDeferred)
	require.True(t, blocked, "admission must queue behind the closing lock")
}

// waitForIssuerLock reports whether some backend was seen waiting on an
// advisory lock held by holder. It never fails the test: callers assert the
// outcome of the race first.
func waitForIssuerLock(t *testing.T, db *gorm.DB, holder int) bool {
	t.Helper()
	deadline := time.Now().Add(450 * time.Millisecond)
	for {
		var blocked bool
		if db.Raw("SELECT EXISTS (SELECT FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)) AND wait_event='advisory')", holder).Scan(&blocked).Error == nil && blocked {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}
