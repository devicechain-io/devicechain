// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package identity

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/auditstream"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const (
	streamEmail = "sample@example.invalid"
	streamPass  = "fixture"
)

func streamFixture(t *testing.T) *mfaPgEnv {
	t.Helper()
	e := newMfaPgEnv(t)
	hash, err := bcrypt.GenerateFromPassword([]byte(streamPass), bcrypt.DefaultCost)
	require.NoError(t, err)
	require.NoError(t, e.store.CreateIdentity(t.Context(), &iam.Identity{
		Email: streamEmail, Enabled: true, PasswordHash: string(hash),
		Memberships: []iam.Membership{{TenantId: "acme", Enabled: true}},
	}))
	return e
}

// Capture-only fixtures stand in for the signed receiver test before measuring writers.
func prepareReceiver(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := core.WithSystemContext(t.Context())
	require.ErrorIs(t, auditstream.Start(ctx, db, 1), auditstream.ErrStale)
	require.NoError(t, db.Exec(`UPDATE audit_stream_state SET destination = '{}', revision = 1`).Error)
	require.ErrorIs(t, auditstream.Start(ctx, db, 1), auditstream.ErrStale)
	require.NoError(t, db.Exec("UPDATE audit_stream_state SET tested_revision = 1").Error)
	require.ErrorIs(t, auditstream.Start(ctx, db, 2), auditstream.ErrStale)
}

func capturing(t *testing.T) *mfaPgEnv {
	t.Helper()
	e := streamFixture(t)
	require.NoError(t, schema.PrepareAuditDelivery(e.db))
	prepareReceiver(t, e.db)
	require.NoError(t, auditstream.Start(core.WithSystemContext(t.Context()), e.db, 1))
	return e
}

func streamCount(t *testing.T, db *gorm.DB, query string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Raw(query, args...).Row().Scan(&n))
	return n
}

func refuseQueue(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec(`ALTER TABLE audit_stream_pending ADD CHECK (false) NOT VALID`).Error)
}

func TestAuditStreamSetupIsDormantAndReplayable(t *testing.T) {
	e := newMfaPgEnv(t)
	db := e.db
	require.Zero(t, streamCount(t, db, "SELECT count(*) WHERE to_regclass('audit_stream_pending') IS NOT NULL"))
	for range 2 {
		require.NoError(t, schema.PrepareAuditDelivery(db))
		require.Zero(t, streamCount(t, db, `SELECT count(*) FROM pg_trigger
			WHERE tgrelid = 'audit_events'::regclass AND tgname = 'audit_stream_capture'`))
	}
	prepareReceiver(t, db)
	require.NoError(t, auditstream.Start(core.WithSystemContext(t.Context()), db, 1))
	require.NoError(t, e.store.CreateRole(t.Context(), &iam.Role{Scope: iam.ScopeTenant, Token: "initial"}))
	require.NoError(t, schema.PrepareAuditDelivery(db))
	require.NoError(t, e.store.CreateRole(t.Context(), &iam.Role{Scope: iam.ScopeTenant, Token: "replayed"}))
	require.EqualValues(t, 2, streamCount(t, db, "SELECT count(*) FROM audit_stream_pending"))
	require.EqualValues(t, 1, streamCount(t, db, "SELECT generation FROM audit_stream_state"))
}

func TestAuditStreamMutationRequiresQueue(t *testing.T) {
	e := capturing(t)
	refuseQueue(t, e.db)
	before := streamCount(t, e.db, "SELECT count(*) FROM audit_events")
	err := e.store.CreateRole(t.Context(), &iam.Role{Scope: iam.ScopeTenant, Token: "refused"})
	require.ErrorContains(t, err, "audit_stream_pending")
	require.Zero(t, streamCount(t, e.db, "SELECT count(*) FROM iam_roles WHERE token = 'refused'"))
	require.Equal(t, before, streamCount(t, e.db, "SELECT count(*) FROM audit_events"))

	// Authentication records are best effort. A successful login can lose its row.
	login, err := e.m.Login(t.Context(), streamEmail, streamPass)
	require.NoError(t, err)
	_, err = e.m.SelectTenant(t.Context(), login.IdentityToken, "acme")
	require.NoError(t, err)
	require.Equal(t, before, streamCount(t, e.db, "SELECT count(*) FROM audit_events"))
}

func TestAuditStreamPauseRemovesTrigger(t *testing.T) {
	ctx := core.WithSystemContext(t.Context())
	e := capturing(t)
	db := e.db
	require.NoError(t, e.store.CreateRole(ctx, &iam.Role{Scope: iam.ScopeTenant, Token: "queued"}))
	require.NoError(t, db.Exec("UPDATE audit_stream_state SET batch_ids = ARRAY(SELECT event_id FROM audit_stream_pending)").Error)
	refuseQueue(t, db)

	lock := db.Begin()
	defer lock.Rollback()
	require.NoError(t, lock.Exec("LOCK TABLE audit_events IN ACCESS SHARE MODE").Error)
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	require.Error(t, auditstream.Pause(short, db))
	require.NoError(t, lock.Rollback().Error)
	require.EqualValues(t, 1, streamCount(t, db, "SELECT generation FROM audit_stream_state WHERE stopped_at IS NULL"))

	require.NoError(t, auditstream.Pause(ctx, db))
	require.Zero(t, streamCount(t, db, `SELECT count(*) FROM pg_trigger
		WHERE tgrelid = 'audit_events'::regclass AND tgname = 'audit_stream_capture'`))
	require.NoError(t, auditstream.Pause(ctx, db))
	require.EqualValues(t, 2, streamCount(t, db, `SELECT generation FROM audit_stream_state
		WHERE stopped_at IS NOT NULL AND batch_ids = ARRAY(SELECT event_id FROM audit_stream_pending)`))
	before := streamCount(t, db, "SELECT count(*) FROM audit_events")
	require.NoError(t, e.store.CreateRole(ctx, &iam.Role{Scope: iam.ScopeTenant, Token: "paused"}))
	require.Equal(t, before+1, streamCount(t, db, "SELECT count(*) FROM audit_events"))
	require.EqualValues(t, 1, streamCount(t, db, "SELECT count(*) FROM audit_stream_pending"))
}

func TestPostgresPauseDuringDelivery(t *testing.T) {
	ctx := core.WithSystemContext(t.Context())
	db := capturing(t).db
	m := auditstream.Manager{DB: db}
	w := auditstream.Worker{Manager: m}
	insert := "INSERT INTO audit_events (occurred_time, category, operation) VALUES (CURRENT_TIMESTAMP, 'auth', 'login')"
	require.NoError(t, db.Exec(insert).Error)
	require.NoError(t, db.Exec("UPDATE audit_stream_state SET lease_until = clock_timestamp(), batch_ids = ARRAY(SELECT event_id FROM audit_stream_pending)").Error)
	require.NoError(t, m.Pause(ctx))
	require.NoError(t, schema.PrepareAuditDelivery(db))
	require.NoError(t, db.Exec(insert).Error)
	require.NoError(t, w.Pass(ctx))
	require.EqualValues(t, 1, streamCount(t, db, "SELECT count(*) FROM audit_stream_pending"))
	require.EqualValues(t, 1, streamCount(t, db, "SELECT count(*) FROM audit_stream_coverage WHERE reason = 'pause'"))
	require.Error(t, m.Resume(ctx, 2))
	require.NoError(t, m.Resume(ctx, 1))
	require.NoError(t, db.Exec(insert).Error)
	require.EqualValues(t, 2, streamCount(t, db, "SELECT count(*) FROM audit_stream_pending"))
}

func TestAuditStreamCommitOrder(t *testing.T) {
	e := capturing(t)
	insert := func(db *gorm.DB) int64 {
		return streamCount(t, db, `INSERT INTO audit_events (occurred_time, category, operation)
			VALUES (now(), 'auth', 'login') RETURNING id`)
	}
	tx := e.db.Begin()
	defer tx.Rollback()
	low := insert(tx)
	high := insert(e.db)
	require.Less(t, low, high)
	require.Equal(t, high, streamCount(t, e.db, "SELECT event_id FROM audit_stream_pending"))
	require.NoError(t, tx.Commit().Error)
	tx = e.db.Begin()
	defer tx.Rollback()
	insert(tx)
	require.NoError(t, tx.Rollback().Error)
	require.EqualValues(t, 2, streamCount(t, e.db, "SELECT count(*) FROM audit_stream_pending"))
	require.Equal(t, low, streamCount(t, e.db, "SELECT min(event_id) FROM audit_stream_pending"))
}

func TestAuditStreamCredentials(t *testing.T) {
	e := capturing(t)
	ctx := t.Context()
	first := streamCount(t, e.db, "SELECT max(id) FROM audit_events")
	checker, err := credential.NewChecker(credentialtest.NewStore(), map[credential.Kind]credential.Policy{
		credential.KindIdentity: CredentialPolicies[credential.KindIdentity],
		credential.KindTotp:     CredentialPolicies[credential.KindTotp],
	})
	require.NoError(t, err)
	e.m.credentials = checker
	for range CredentialPolicies[credential.KindIdentity].Free {
		_, err := e.m.Login(ctx, streamEmail, "mismatch")
		require.ErrorIs(t, err, ErrInvalidCredentials)
	}
	_, err = e.m.Login(ctx, streamEmail, streamPass)
	throttledFor(t, err)
	require.EqualValues(t, CredentialPolicies[credential.KindIdentity].Free,
		streamCount(t, e.db, "SELECT count(*) FROM audit_events WHERE operation = ?", rdb.AuditOpLoginFailed))

	e.member(t, "factor@example.invalid", streamPass)
	_, codes := e.enroll(t, "factor@example.invalid", streamPass)
	ch := e.challenge(t, "factor@example.invalid", streamPass)
	_, err = e.m.VerifyMfa(ctx, ch.Challenge, codes[0], "203.0.113.200")
	require.NoError(t, err)
	require.EqualValues(t, 1, streamCount(t, e.db, "SELECT count(*) FROM audit_events WHERE operation = ?", rdb.AuditOpMfaRecoveryCodeUsed))
	require.Zero(t, streamCount(t, e.db, `SELECT count(*) FROM audit_events a
		LEFT JOIN audit_stream_pending p ON a.id = p.event_id
		WHERE a.id > ? AND p.event_id IS NULL`, first))
}

// A separate autocommit writer on the journal measures the full round trip,
// including commit, across preparation and both trigger transitions.
func streamChange(t *testing.T, e *mfaPgEnv, name string, change func() error) {
	t.Helper()
	ready, stop := make(chan struct{}), make(chan struct{})
	var worst time.Duration
	var writeErr error
	var writers sync.WaitGroup
	writers.Go(func() {
		for i := 0; ; i++ {
			start := time.Now()
			writeErr = e.m.db.RecordAuthEvent(t.Context(), rdb.AuditOpLogin, "probe", "")
			worst = max(worst, time.Since(start))
			if i == 0 {
				close(ready)
			}
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			if writeErr != nil {
				return
			}
		}
	})
	<-ready
	start := time.Now()
	err := change()
	elapsed := time.Since(start)
	close(stop)
	writers.Wait()
	t.Logf("%s wall=%v max_writer_through_commit=%v", name, elapsed, worst)
	require.NoError(t, err)
	require.NoError(t, writeErr)
}

type streamSample struct {
	login, selectTenant, total time.Duration
	err                        error
}

// The times are logged for a reader, never judged: a busy machine moves them.
// Run on an otherwise idle cluster. WAL includes other databases and full-page
// images. Indexed storage measures allocated heap and index growth in pages.
func TestAuditStreamCost(t *testing.T) {
	ctx := t.Context()
	e := streamFixture(t)
	db := e.db
	const workers, perWorker = 2, 32
	const pairs = workers * perWorker
	wal := func() string {
		var lsn string
		require.NoError(t, db.Raw("SELECT pg_current_wal_insert_lsn()::text").Row().Scan(&lsn))
		return lsn
	}
	size := func() int64 {
		return streamCount(t, db, `SELECT pg_total_relation_size('audit_events') +
			coalesce(pg_total_relation_size(to_regclass('audit_stream_pending')), 0)`)
	}
	t.Log("mode run pairs/s errors missing queued WAL_B/event indexed_B/event Login_ms SelectTenant_ms combined_ms (p50/p95/p99)")
	for _, mode := range []string{"baseline", "off", "active", "stalled", "paused"} {
		switch mode {
		case "off":
			streamChange(t, e, mode, func() error { return schema.PrepareAuditDelivery(db) })
		case "active":
			prepareReceiver(t, db)
			streamChange(t, e, mode, func() error { return auditstream.Start(core.WithSystemContext(ctx), db, 1) })
		case "stalled":
			// Model a receiver that never answers: one batch outstanding, no
			// connection held, no acknowledgements or queue drainage.
			require.NoError(t, db.Exec(`UPDATE audit_stream_state SET batch_ids =
				ARRAY(SELECT event_id FROM audit_stream_pending ORDER BY event_id LIMIT 100)`).Error)
		case "paused":
			streamChange(t, e, mode, func() error { return auditstream.Pause(core.WithSystemContext(ctx), db) })
		}
		for run := range 2 {
			first := streamCount(t, db, "SELECT max(id) FROM audit_events")
			bytes, lsn := size(), wal()
			samples := make([]streamSample, pairs)
			start := time.Now()
			var group sync.WaitGroup
			for worker := range workers {
				group.Go(func() {
					for i := range perWorker {
						s := &samples[worker*perWorker+i]
						begin := time.Now()
						login, err := e.m.Login(ctx, streamEmail, streamPass)
						s.login = time.Since(begin)
						if err == nil {
							_, err = e.m.SelectTenant(ctx, login.IdentityToken, "acme")
						}
						s.total = time.Since(begin)
						s.selectTenant = s.total - s.login
						s.err = err
					}
				})
			}
			group.Wait()
			elapsed := time.Since(start)
			written := streamCount(t, db, "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), ?::pg_lsn)::bigint", lsn)
			failures := 0
			var legs [3][]time.Duration
			for _, s := range samples {
				if s.err != nil {
					failures++
					t.Errorf("%s: %v", mode, s.err)
				}
				for j, d := range []time.Duration{s.login, s.selectTenant, s.total} {
					legs[j] = append(legs[j], d)
				}
			}
			events := streamCount(t, db, "SELECT count(*) FROM audit_events WHERE id > ?", first)
			var queued int64
			if mode != "baseline" {
				queued = streamCount(t, db, "SELECT count(*) FROM audit_stream_pending WHERE event_id > ?", first)
			}
			t.Logf("%s %d %.2f %d %d %d %d %d %s %s %s", mode, run+1, (pairs-float64(failures))/elapsed.Seconds(),
				failures, 2*pairs-events, queued, written/max(events, 1), (size()-bytes)/max(events, 1),
				streamLatency(legs[0]), streamLatency(legs[1]), streamLatency(legs[2]))
			require.EqualValues(t, 2*pairs, events)
			for _, tenant := range []string{"", "acme"} {
				require.EqualValues(t, pairs, streamCount(t, db,
					"SELECT count(*) FROM audit_events WHERE id > ? AND operation = ? AND tenant_id = ?", first, rdb.AuditOpLogin, tenant))
			}
			if mode == "active" || mode == "stalled" {
				require.Equal(t, events, queued)
				require.Equal(t, events, streamCount(t, db, `SELECT count(*) FROM audit_events a
					JOIN audit_stream_pending p ON p.event_id = a.id WHERE a.id > ?`, first))
			} else {
				require.Zero(t, queued)
			}
		}
	}
}

func streamLatency(d []time.Duration) string {
	slices.Sort(d)
	ms := func(p int) float64 { return float64(d[(len(d)*p-1)/100]) / float64(time.Millisecond) }
	return fmt.Sprintf("%.2f/%.2f/%.2f", ms(50), ms(95), ms(99))
}
