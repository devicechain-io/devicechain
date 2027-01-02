// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"io"
	"net/http"
	"net/netip"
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
	"github.com/devicechain-io/dc-user-management/schema"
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
	require.NoError(t, db.Migrator().CreateTable(&rdb.AuditEvent{}))
	for _, table := range schema.AuditDeliveryTablesV1() {
		require.NoError(t, db.Migrator().CreateTable(table))
	}
	require.NoError(t, db.Exec("INSERT INTO audit_stream_state (singleton, incarnation) VALUES (true, 'fixture')").Error)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	kp, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	require.NoError(t, err)
	return core.WithSystemContext(t.Context()), Manager{db, secrets.NewStore(db, kp)},
		Destination{URL: "https://receiver.invalid/events", Addresses: []string{"10.1.2.3/32"}}
}

func TestReceiverAddressLimits(t *testing.T) {
	ctx, m, d := streamManager(t)
	for _, bad := range []string{
		"0.0.0.0/0", "::/0", "0.0.0.0/32", "::/128", "127.0.0.2/32", "::1/128",
		"169.254.0.0/16", "fe80::1/128", "224.0.0.1/32", "ff02::1/128",
		"100.100.100.0/24", "168.63.129.16/32", "fd00::/8", "fd20:ce::254/128",
		"::ffff:10.1.2.3/128", "64:ff9b::a01:203/128", "2002::/16", "2001::/32",
	} {
		d.Addresses = []string{"10.1.2.3/32", bad}
		_, err := m.Bind(ctx, 0, d)
		require.ErrorIs(t, err, ErrDestination, bad)
	}
	d.Addresses = []string{"10.1.2.0/24", "fd12:3456::/48", "192.0.2.10/32"}
	for _, host := range []string{"127.0.0.1", "[::ffff:10.1.2.3]"} {
		d.URL = "https://" + host
		_, err := m.Bind(ctx, 0, d)
		require.ErrorIs(t, err, ErrDestination, host)
	}
	d.URL = "https://10.1.2.3"
	g, err := d.guard()
	require.NoError(t, err)
	require.True(t, g.Listed(netip.MustParseAddr("fd12:3456::1")))
	require.False(t, g.Listed(netip.MustParseAddr("10.1.3.1")))
	_, err = m.Bind(ctx, 0, d)
	require.NoError(t, err)
}

func TestReceiverChangesRequireInstanceScope(t *testing.T) {
	system, m, d := streamManager(t)
	for _, ctx := range []context.Context{t.Context(), core.WithTenant(t.Context(), "green"), core.WithTenant(system, "green")} {
		_, err := m.Bind(ctx, 0, d)
		require.ErrorIs(t, err, ErrDestination)
		_, err = m.Rotate(ctx, 1)
		require.ErrorIs(t, err, ErrDestination)
		require.ErrorIs(t, m.Test(ctx, 1), ErrDestination)
		require.ErrorIs(t, m.RevokePrevious(ctx, 1), ErrDestination)
		require.ErrorIs(t, Start(ctx, m.DB, 1), ErrDestination)
		require.ErrorIs(t, Pause(ctx, m.DB), ErrDestination)
		require.ErrorIs(t, m.Start(ctx, 1), ErrDestination)
		require.ErrorIs(t, m.Resume(ctx, 1), ErrDestination)
		require.ErrorIs(t, m.Pause(ctx), ErrDestination)
		require.ErrorIs(t, m.Discard(ctx, 1, "DISCARD 1"), ErrDestination)
		require.ErrorIs(t, m.ResetIncarnation(ctx, 1, "RESET fixture"), ErrDestination)
		require.ErrorIs(t, (Worker{Manager: m}).Pass(ctx), ErrBatch)
	}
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
	require.NoError(t, m.DB.Exec("UPDATE audit_stream_state SET tested_revision = revision").Error)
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
		"INSERT INTO audit_stream_pending (event_id, admitted_at) VALUES (1, CURRENT_TIMESTAMP)",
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

// Route only the fixture through the local TLS server. Its loopback address
// cannot be part of the stored approval.
func probeReceiver(t *testing.T, handler http.HandlerFunc) (func(*egress.Guard) *Sender, string) {
	t.Helper()
	sender, url := receiver(t, handler)
	sender.transport.TLSClientConfig.ServerName = "127.0.0.1"
	return func(*egress.Guard) *Sender { return sender }, strings.Replace(url, "127.0.0.1", "localhost", 1)
}

func TestStaleApproval(t *testing.T) {
	ctx, m, d := streamManager(t)
	verify := make(chan string, 2)
	trust, url := probeReceiver(t, func(w http.ResponseWriter, r *http.Request) {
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

func TestProbeRequiresCurrentKey(t *testing.T) {
	ctx, m, d := streamManager(t)
	trusted := make(chan string, 1)
	send, url := probeReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		key := <-trusted
		raw, err := io.ReadAll(r.Body)
		if err != nil || webhooksig.Verify(r.Header, raw, time.Now(), 0, key) != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	d.URL = url
	w := delivery(t, ctx, m, d)
	keys, err := signingSlots(ctx, m.Store)
	require.NoError(t, err)
	previous := keys[0]
	current, err := m.Rotate(ctx, 1)
	require.NoError(t, err)
	trusted <- previous
	require.ErrorIs(t, m.probe(ctx, 2, send), ErrRefused)
	require.ErrorIs(t, m.RevokePrevious(ctx, 2), ErrSigning)
	trusted <- current
	require.NoError(t, m.probe(ctx, 2, send))

	admit(t, m.DB.WithContext(ctx), 1)
	w.send = func(_ context.Context, _ Destination, keys []string, _ string, _ []byte) error {
		require.True(t, len(keys) == 2 && keys[0] == current && keys[1] == previous)
		return nil
	}
	require.NoError(t, w.deliver(ctx, take(t, ctx, w)))
	require.NoError(t, m.RevokePrevious(ctx, 2))
}

func TestRevokeRequiresTestedRevision(t *testing.T) {
	ctx, w, _ := queued(t)
	_, err := w.Rotate(ctx, 1)
	require.NoError(t, err)
	require.ErrorIs(t, w.RevokePrevious(ctx, 2), ErrSigning)
	require.NoError(t, w.DB.Exec("UPDATE audit_stream_state SET tested_revision = 1").Error)
	require.ErrorIs(t, w.RevokePrevious(ctx, 2), ErrSigning)
	keys, err := signingSlots(ctx, w.Store)
	require.NoError(t, err)
	require.Len(t, keys, 2)
}

func TestReplaceUntestedKeyKeepsPrevious(t *testing.T) {
	ctx, m, d := streamManager(t)
	first, err := m.Bind(ctx, 0, d)
	require.NoError(t, err)
	lost, err := m.Rotate(ctx, 1)
	require.NoError(t, err)
	replacement, err := m.Rotate(ctx, 2)
	require.NoError(t, err)
	require.True(t, replacement != lost && replacement != first)
	keys, err := signingSlots(ctx, m.Store)
	require.NoError(t, err)
	require.True(t, len(keys) == 2 && keys[0] == replacement && keys[1] == first)
	require.ErrorIs(t, m.RevokePrevious(ctx, 3), ErrSigning)
	require.NoError(t, m.DB.Exec("UPDATE audit_stream_state SET tested_revision = revision").Error)
	refused, err := m.Rotate(ctx, 3)
	require.ErrorIs(t, err, ErrSigning)
	require.Empty(t, refused)
	require.NoError(t, m.RevokePrevious(ctx, 3))
	_, err = m.Rotate(ctx, 4)
	require.NoError(t, err)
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
	status, err := m.Status(ctx)
	require.NoError(t, err)
	require.True(t, status.URL == d.URL && !strings.Contains(status.URL, key), "key in status")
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
