// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-microservice/webhooksig"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var streamLogs *test.LogSink

func TestMain(m *testing.M) {
	streamLogs = test.InstallLogSink()
	m.Run()
}

func streamManager(t *testing.T) (context.Context, Manager, Destination) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	return setupReceiver(t, db)
}

func setupReceiver(t *testing.T, db *gorm.DB) (context.Context, Manager, Destination) {
	t.Helper()
	require.NoError(t, db.Exec(`CREATE TABLE audit_stream_state (singleton boolean PRIMARY KEY,
		destination text, revision bigint DEFAULT 0, tested_revision bigint, generation bigint DEFAULT 0,
		batch_ids bigint[], started_at timestamp, stopped_at timestamp)`).Error)
	require.NoError(t, db.Exec("INSERT INTO audit_stream_state (singleton) VALUES (true)").Error)
	require.NoError(t, db.Exec("CREATE TABLE audit_stream_pending (event_id bigint PRIMARY KEY)").Error)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	kp, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	require.NoError(t, err)
	return core.WithSystemContext(t.Context()), Manager{db, secrets.NewStore(db, kp)},
		Destination{URL: "https://receiver.invalid/events", Addresses: []string{"127.0.0.1/32"}}
}

func TestAuditSigningInstanceScope(t *testing.T) {
	ctx, m, d := streamManager(t)
	_, err := m.Bind(core.WithTenant(ctx, "fixture"), 0, d)
	require.ErrorIs(t, err, ErrDestination)
	first, err := m.Bind(ctx, 0, d)
	require.NoError(t, err)
	second, err := m.Rotate(ctx, 1)
	require.NoError(t, err)
	cur, prev := webhooksig.KeyNames(signingBase)
	for name, want := range map[string]string{cur: second, prev: first} {
		value, err := m.Store.Resolve(ctx, secrets.SecretRef{Scope: secrets.ScopeInstance, Name: name})
		require.NoError(t, err)
		require.True(t, string(value) == want)
	}
}

func TestCompetingRotations(t *testing.T) {
	ctx, m, d := streamManager(t)
	compete(t, ctx, m, d)
}

func compete(t *testing.T, ctx context.Context, m Manager, d Destination) {
	first, err := m.Bind(ctx, 0, d)
	require.NoError(t, err)
	type result struct {
		key string
		err error
	}
	done := make(chan result, 2)
	for range 2 {
		go func() {
			key, err := m.Rotate(ctx, 1)
			done <- result{key, err}
		}()
	}
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	require.NoError(t, winner.err)
	require.ErrorIs(t, loser.err, ErrStale)
	require.Empty(t, loser.key)
	keys, err := signingSlots(ctx, m.Store)
	require.NoError(t, err)
	require.True(t, len(keys) == 2 && keys[0] == winner.key && keys[1] == first)
	require.NoError(t, m.RevokePrevious(ctx, 2))
	keys, err = signingSlots(ctx, m.Store)
	require.NoError(t, err)
	require.True(t, len(keys) == 1 && keys[0] == winner.key)
}

func TestNoRetargetWithBacklog(t *testing.T) {
	ctx, m, d := streamManager(t)
	first, err := m.Bind(ctx, 0, d)
	require.NoError(t, err)
	d.URL += "/other"
	for _, query := range []string{
		"UPDATE audit_stream_state SET started_at = CURRENT_TIMESTAMP",
		"UPDATE audit_stream_state SET stopped_at = CURRENT_TIMESTAMP, batch_ids = '{1}'",
		"INSERT INTO audit_stream_pending VALUES (1)",
		"UPDATE audit_stream_state SET batch_ids = NULL",
	} {
		require.NoError(t, m.DB.Exec(query).Error)
		key, err := m.Bind(ctx, 1, d)
		require.ErrorIs(t, err, ErrBacklog, query)
		require.Empty(t, key)
	}
	keys, err := signingSlots(ctx, m.Store)
	require.NoError(t, err)
	require.True(t, len(keys) == 1 && keys[0] == first)
	require.NoError(t, m.DB.Exec("DELETE FROM audit_stream_pending").Error)
	_, err = m.Bind(ctx, 1, d)
	require.NoError(t, err)
}

func TestStaleApproval(t *testing.T) {
	ctx, m, d := streamManager(t)
	verify := make(chan string, 2)
	sender, url := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		key := <-verify
		raw, err := io.ReadAll(r.Body)
		if err != nil || webhooksig.Verify(r.Header, raw, time.Now(), 0, key) != nil {
			t.Error("invalid test signature")
		}
		if r.URL.Path == "/first" {
			d.IncludeActors = true
			if _, err := m.Bind(ctx, 1, d); err != nil {
				t.Error(err)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	d.URL = url + "/first"
	key, err := m.Bind(ctx, 0, d)
	require.NoError(t, err)
	verify <- key
	trust := func(g *egress.Guard) *Sender {
		s := NewSender(g)
		s.transport.TLSClientConfig = sender.transport.TLSClientConfig
		return s
	}
	require.ErrorIs(t, m.probe(ctx, 1, trust), ErrStale)
	var approved bool
	check := func(want bool) {
		require.NoError(t, m.DB.Raw("SELECT tested_revision IS revision FROM audit_stream_state").Row().Scan(&approved))
		require.Equal(t, want, approved)
	}
	check(false)
	d.URL = url
	key, err = m.Bind(ctx, 2, d)
	require.NoError(t, err)
	verify <- key
	require.NoError(t, m.probe(ctx, 3, trust))
	check(true)
	_, err = m.Rotate(ctx, 3)
	require.NoError(t, err)
	check(false)
}

func TestSigningCanaries(t *testing.T) {
	ctx, m, d := streamManager(t)
	capture := streamLogs.Capture(t)
	log.Info().Msg("receiver log check")
	logs := rdbtest.NewStatementCounter(" ")
	logs.Record(true)
	m.DB = m.DB.Session(&gorm.Session{Logger: logs})
	key, err := m.Bind(ctx, 0, d)
	require.NoError(t, err)
	const canary = "made-up signing canary"
	cur, _ := webhooksig.KeyNames(signingBase)
	require.NoError(t, m.Store.Put(ctx, signingRef(cur), []byte(canary)))
	_, err = m.Rotate(ctx, 1)
	require.ErrorIs(t, err, ErrSigning)
	require.ErrorIs(t, m.Test(ctx, 1), ErrSigning)
	sql := strings.Join(logs.MarkedSQL(), "\n")
	require.True(t, strings.Contains(sql, "audit_stream_state") && strings.Contains(capture.String(), "receiver log check"))
	for _, value := range []string{key, canary} {
		if strings.Contains(sql+err.Error()+capture.String(), value) {
			t.Fatal("signing material escaped")
		}
	}
}

func TestRotationRollback(t *testing.T) {
	ctx, m, d := streamManager(t)
	initial, err := m.Bind(ctx, 0, d)
	require.NoError(t, err)
	require.NoError(t, m.DB.Exec(`CREATE TRIGGER refuse_current BEFORE UPDATE ON secrets
		BEGIN SELECT RAISE(ABORT, 'fixture'); END`).Error)
	key, err := m.Rotate(ctx, 1)
	require.ErrorIs(t, err, ErrSigning)
	require.Empty(t, key)
	keys, err := signingSlots(ctx, m.Store)
	require.NoError(t, err)
	require.True(t, len(keys) == 1 && keys[0] == initial)
	require.NoError(t, m.DB.Exec("DROP TRIGGER refuse_current").Error)
	_, err = m.Rotate(ctx, 1)
	require.NoError(t, err)
}
