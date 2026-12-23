// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"maps"
	"net"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/require"
)

// stalledLogin is a SCRAM-SHA-256 client that has sent its first message
// and holds the final one, so the server has already read the verifier.
type stalledLogin struct {
	conn  net.Conn
	fe    *pgproto3.Frontend
	final []byte
}

// settings are startup parameters any client may choose for its own session.
func startStalledLogin(t *testing.T, dsn, database, user, password string, settings map[string]string) *stalledLogin {
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	conn, err := net.DialTimeout("tcp", u.Host, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(3*time.Minute)))
	fe := pgproto3.NewFrontend(conn, conn)
	params := map[string]string{"user": user, "database": database}
	maps.Copy(params, settings)
	fe.Send(&pgproto3.StartupMessage{ProtocolVersion: pgproto3.ProtocolVersionNumber, Parameters: params})
	require.NoError(t, fe.Flush())
	msg, err := fe.Receive()
	require.NoError(t, err)
	sasl, ok := msg.(*pgproto3.AuthenticationSASL)
	require.True(t, ok, "server did not offer SASL: %T", msg)
	require.Contains(t, sasl.AuthMechanisms, "SCRAM-SHA-256")
	raw := make([]byte, 18)
	_, _ = rand.Read(raw)
	bare := "n=,r=" + base64.StdEncoding.EncodeToString(raw)
	fe.Send(&pgproto3.SASLInitialResponse{AuthMechanism: "SCRAM-SHA-256", Data: []byte("n,," + bare)})
	require.NoError(t, fe.Flush())
	msg, err = fe.Receive()
	require.NoError(t, err)
	cont, ok := msg.(*pgproto3.AuthenticationSASLContinue)
	require.True(t, ok, "no server-first message: %T", msg)
	first := string(cont.Data)
	fields := map[string]string{}
	for _, f := range strings.Split(first, ",") {
		if k, v, found := strings.Cut(f, "="); found {
			fields[k] = v
		}
	}
	salt, err := base64.StdEncoding.DecodeString(fields["s"])
	require.NoError(t, err)
	iter, err := strconv.Atoi(fields["i"])
	require.NoError(t, err)
	salted, err := pbkdf2.Key(sha256.New, password, salt, iter, 32)
	require.NoError(t, err)
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	clientKey := mac(salted, "Client Key")
	stored := sha256.Sum256(clientKey)
	without := "c=biws,r=" + fields["r"]
	sig := mac(stored[:], bare+","+first+","+without)
	for i := range clientKey {
		clientKey[i] ^= sig[i]
	}
	return &stalledLogin{conn: conn, fe: fe, final: []byte(without + ",p=" + base64.StdEncoding.EncodeToString(clientKey))}
}

// alive reports whether the opened session still answers a query.
func (l *stalledLogin) alive() bool {
	l.fe.Send(&pgproto3.Query{String: "SELECT 1"})
	if l.fe.Flush() != nil {
		return false
	}
	for {
		msg, err := l.fe.Receive()
		if err != nil {
			return false
		}
		switch msg.(type) {
		case *pgproto3.ErrorResponse:
			return false
		case *pgproto3.DataRow:
			return true
		}
	}
}

// finish sends the held proof and reports whether a session opened.
func (l *stalledLogin) finish() bool {
	l.fe.Send(&pgproto3.SASLResponse{Data: l.final})
	if l.fe.Flush() != nil {
		return false
	}
	for {
		msg, err := l.fe.Receive()
		if err != nil {
			return false
		}
		switch msg.(type) {
		case *pgproto3.AuthenticationOk:
			return true
		case *pgproto3.ErrorResponse:
			return false
		}
	}
}

// heldLogin is a login the server has accepted but does not list yet.
type heldLogin struct {
	*stalledLogin
	pid int32
	// release lets the login go on and reports whether it opened a session
	// that answers. The server sends its acceptance even to a login it ends.
	release func() bool
}

// holdUnlistedLogin opens a login of user that PostgreSQL accepts and then
// holds before pg_stat_activity lists it. A client can do that to its own
// login with post_auth_delay. Any signal to the backend ends that pause early,
// so hold the login on a catalog lock instead: one that asks for another
// client encoding reads pg_conversion before it is listed.
//
// The lock is in the identity database. In dcctl's own database it would also
// hold a login of dcctl that has to rebuild the catalog cache file.
func holdUnlistedLogin(t *testing.T, f installFixture, user, password string) heldLogin {
	require.NoError(t, f.fleet.Gorm.Exec("GRANT CONNECT ON DATABASE "+f.Identity.Database+" TO "+rdb.QuoteIdentifier(user)).Error)
	lock := f.um.Gorm.Begin()
	require.NoError(t, lock.Error)
	t.Cleanup(func() { lock.Rollback() })
	require.NoError(t, lock.Exec("LOCK TABLE pg_catalog.pg_conversion IN ACCESS EXCLUSIVE MODE").Error)
	h := heldLogin{stalledLogin: startStalledLogin(t, f.fleet.DSN, f.Identity.Database, user, password, map[string]string{"client_encoding": "LATIN1"})}
	opened := make(chan bool, 1)
	go func() { opened <- h.finish() }()
	var pids []int32
	for end := time.Now().Add(10 * time.Second); len(pids) != 1; time.Sleep(20 * time.Millisecond) {
		require.True(t, time.Now().Before(end), "no unlisted login waits for the lock, so this case proves nothing")
		require.NoError(t, f.fleet.Gorm.Raw(`SELECT pid FROM pg_locks WHERE relation = 'pg_conversion'::regclass AND NOT granted
AND database = (SELECT oid FROM pg_database WHERE datname = ?) AND pid NOT IN (SELECT pid FROM pg_stat_activity)`, f.Identity.Database).Scan(&pids).Error)
	}
	h.pid = pids[0]
	h.release = func() bool {
		require.NoError(t, lock.Rollback().Error)
		return <-opened && h.alive()
	}
	return h
}

// queryHook runs before each statement of a connection.
type queryHook func(sql string)

func (h queryHook) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	h(d.SQL)
	return ctx
}
func (queryHook) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// The proof that no session of the role remains must hold on a busy server,
// where logins of other roles come and go, and must not take a login that
// refuses to end for one that is gone.
func TestFleetPGRotateProofOfNoSession(t *testing.T) {
	t.Parallel()
	f := newInstallFixture(t)
	user := rdb.AreaRoleName(f.Fleet.Database, "fleet")
	connect := func(t *testing.T, hook queryHook) *pgx.Conn {
		cfg, err := pgx.ParseConfig(f.fleet.DSN)
		require.NoError(t, err)
		cfg.User, cfg.Password, cfg.Tracer = user, f.Fleet.RuntimePassword, hook
		c, err := pgx.ConnectConfig(t.Context(), cfg)
		require.NoError(t, err)
		t.Cleanup(func() { c.Close(context.Background()) })
		return c
	}

	t.Run("a login of another role that ends meanwhile", func(t *testing.T) {
		var held *heldLogin
		vanished := 0
		conn := connect(t, func(sql string) {
			switch {
			case strings.Contains(sql, "FROM pg_locks WHERE pid IS NOT NULL"):
				h := holdUnlistedLogin(t, f, f.Identity.Database, f.Identity.OwnerPassword)
				held = &h
			case strings.Contains(sql, "pg_terminate_backend($1") && held != nil:
				var ended bool
				require.NoError(t, f.fleet.Gorm.Raw("SELECT pg_terminate_backend(?, 5000)", held.pid).Scan(&ended).Error)
				require.True(t, ended)
				require.False(t, held.release())
				held = nil
				vanished++
			}
		})
		require.NoError(t, endOtherSessions(t.Context(), conn))
		require.NotZero(t, vanished, "no login ended before its termination, so this case proves nothing")
	})

	t.Run("a login that does not end", func(t *testing.T) {
		held := holdUnlistedLogin(t, f, user, f.Fleet.RuntimePassword)
		signal := func(name string) error {
			return f.fleet.Gorm.Exec(fmt.Sprintf("COPY (SELECT 1) TO PROGRAM 'kill -%s %d'", name, held.pid)).Error
		}
		conn := connect(t, func(string) {})
		require.NoError(t, signal("STOP"))
		t.Cleanup(func() { _ = signal("CONT") })
		require.ErrorIs(t, endOtherSessions(t.Context(), conn), errRotation)
		require.NoError(t, signal("CONT"))
		require.NoError(t, endOtherSessions(t.Context(), conn))
		require.False(t, held.release(), "the login opened a session after the proof")
	})
}

// A holder of the leaked runtime password must neither block the rotation
// nor survive it, and a password the holder changed must stop the rotation
// with the database administrator's step named.
func TestFleetPGRotateRuntimePasswordAgainstAHolder(t *testing.T) {
	const candidate = "candidate-password-0123456789"
	setup := func(t *testing.T) (installFixture, *x509.CertPool, string) {
		f := newInstallFixture(t)
		f.prepare(t)
		role := rdb.QuoteIdentifier(rdb.AreaRoleName(f.Fleet.Database, "fleet"))
		for _, q := range []string{"ALTER ROLE " + role + " SET log_parameter_max_length = 0", "ALTER ROLE " + role + " SET log_parameter_max_length_on_error = 0"} {
			require.NoError(t, f.fleet.Gorm.Exec(q).Error)
		}
		roots := x509.NewCertPool()
		require.True(t, roots.AppendCertsFromPEM(f.CA))
		return f, roots, rdb.AreaRoleName(f.Fleet.Database, "fleet")
	}
	holder := func(t *testing.T, f installFixture, roots *x509.CertPool, user, password string) *pgx.Conn {
		c, err := f.Fleet.connect(t.Context(), roots, user, password)
		require.NoError(t, err)
		t.Cleanup(func() { c.Close(context.Background()) })
		return c
	}
	alive := func(c *pgx.Conn) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var one int
		return c.QueryRow(ctx, "SELECT 1").Scan(&one) == nil
	}
	plain := func(p string) (string, error) { return p, nil }
	offline := func(context.Context) error { return nil }

	t.Run("an open session neither blocks nor survives the cutover", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		h := holder(t, f, roots, user, f.Fleet.RuntimePassword)
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, offline)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, alive(h), "the holder's session survived the rotation")
		_, err = f.Fleet.connect(t.Context(), roots, user, f.Fleet.RuntimePassword)
		require.Error(t, err, "the old password still logs in")
	})

	t.Run("a password the holder changed names the administrator's step", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		h := holder(t, f, roots, user, f.Fleet.RuntimePassword)
		_, err := h.Exec(t.Context(), "ALTER ROLE CURRENT_USER PASSWORD 'attacker-chosen-0123456789'")
		require.NoError(t, err)
		_, err = f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, offline)
		require.ErrorIs(t, err, ErrRuntimePasswordUnknown)
	})

	t.Run("a candidate the administrator already set is accepted and ends other sessions", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		h := holder(t, f, roots, user, f.Fleet.RuntimePassword)
		role := rdb.QuoteIdentifier(user)
		require.NoError(t, f.fleet.Gorm.Exec("ALTER ROLE "+role+" PASSWORD '"+candidate+"'").Error)
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, nil, offline)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, alive(h), "a session opened before the administrator's change survived")
		// A probe without the offline fence only reports the state.
		changed, err = f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, nil, nil)
		require.NoError(t, err)
		require.True(t, changed)
	})

	// The holder reconnects with the old password after dcctl ended its
	// sessions inside the transaction and before the commit. That neither
	// blocks the change nor leaves a session behind.
	t.Run("a reconnect before the commit neither blocks nor survives", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		var opened []*pgx.Conn
		reconnect := func(ctx context.Context) error {
			if c, err := f.Fleet.connect(ctx, roots, user, f.Fleet.RuntimePassword); err == nil {
				opened = append(opened, c)
				t.Cleanup(func() { c.Close(context.Background()) })
			}
			return nil
		}
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, reconnect)
		require.NoError(t, err)
		require.True(t, changed)
		require.NotEmpty(t, opened, "the holder never reconnected before the commit")
		for i, c := range opened {
			require.False(t, alive(c), "holder session %d survived the rotation", i)
		}
	})

	// The holder starts an old-password handshake before the change and
	// holds its final message until the rotation reports success.
	t.Run("a handshake stalled across the commit does not open a session", func(t *testing.T) {
		t.Parallel()
		f, _, user := setup(t)
		stalled := startStalledLogin(t, f.fleet.DSN, f.Fleet.Database, user, f.Fleet.RuntimePassword, nil)
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, offline)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, stalled.finish(), "an old-password handshake begun before the change opened a session after it")
	})

	// The stalled handshake completes a few seconds after the commit, well
	// inside the server's own timeout, so the session really opens. It must
	// not outlive the rotation.
	t.Run("a handshake completed after the commit does not survive", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		stalled := startStalledLogin(t, f.fleet.DSN, f.Fleet.Database, user, f.Fleet.RuntimePassword, nil)
		opened := make(chan bool, 1)
		started := false
		committed := func(ctx context.Context) error {
			if started {
				return nil
			}
			// The candidate logs in only once the change has committed. Only
			// a refused password means it has not. The rotation calls this
			// once after the commit, so another error must not pass for that.
			c, err := f.Fleet.connect(ctx, roots, user, candidate)
			if rdb.IsInvalidPassword(err) {
				return nil
			}
			if err != nil {
				t.Errorf("the probe for the commit could not connect: %v", err)
				return err
			}
			c.Close(ctx)
			started = true
			go func() {
				time.Sleep(3 * time.Second)
				opened <- stalled.finish()
			}()
			return nil
		}
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, committed)
		require.NoError(t, err)
		require.True(t, changed)
		require.True(t, started, "the fence never saw the commit")
		require.True(t, <-opened, "the held handshake did not open a session, so this case proves nothing")
		require.False(t, stalled.alive(), "a session opened with the old password after the change survived the rotation")
	})

	t.Run("a login held after authentication does not survive", func(t *testing.T) {
		t.Parallel()
		f, _, user := setup(t)
		held := holdUnlistedLogin(t, f, user, f.Fleet.RuntimePassword)
		// Drop the catalog cache file of dcctl's database before and during the
		// rotation, as autovacuum may at any moment. dcctl's next login opens
		// every cached catalog to rebuild it.
		vacuum := func(ctx context.Context) error {
			return f.fleet.Gorm.WithContext(ctx).Exec("VACUUM (FREEZE) pg_catalog.pg_class").Error
		}
		require.NoError(t, vacuum(t.Context()))
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, vacuum)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, held.release(), "a login let in with the old password before the change opened a session after the rotation")
	})

	// A holder with a session from before the commit keeps ending every
	// session of the role, dcctl's included. dcctl either wins and leaves no
	// holder session, or stops with the administrator's step; after that
	// step the same request completes.
	t.Run("a holder ending dcctl's sessions gets the administrator's step", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		// On success the last fence runs after the password change is visible
		// and before settleSessions opens its candidate-password connection.
		// Use the server clock so the fence and backend_start are comparable.
		var fencedAt time.Time
		stampFence := func(ctx context.Context) error {
			var err error
			fencedAt, err = rdb.WallNow(f.fleet.Gorm.WithContext(ctx), time.Now)
			return err
		}
		var holders []*pgx.Conn
		killer := func(ctx context.Context) error {
			if err := stampFence(ctx); err != nil {
				return err
			}
			c, err := f.Fleet.connect(ctx, roots, user, f.Fleet.RuntimePassword)
			if err != nil {
				return nil
			}
			holders = append(holders, c)
			go func() {
				for {
					if _, err := c.Exec(context.Background(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
WHERE usename = current_user AND pid <> pg_backend_pid()`); err != nil {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
			return nil
		}
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, killer)
		if err == nil {
			t.Log("dcctl ended the holder before the holder ended dcctl")
			require.True(t, changed)
		} else {
			t.Log("the holder kept ending dcctl's sessions")
			require.ErrorIs(t, err, ErrRuntimeSessionsHeld)
			// The administrator's step: end the role's sessions as a superuser.
			require.NoError(t, f.fleet.Gorm.Exec("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = ?", user).Error)
			// If the first attempt stopped before commit, a holder can log
			// in again before the retry. Leave that session open for the drain.
			reconnected, reconnectErr := f.Fleet.connect(t.Context(), roots, user, f.Fleet.RuntimePassword)
			if reconnectErr == nil {
				t.Logf("the holder reconnected before the retry (pid %d)", reconnected.PgConn().PID())
				t.Cleanup(func() { reconnected.Close(context.Background()) })
			} else {
				require.True(t, rdb.IsInvalidPassword(reconnectErr), "checking the holder's reconnect: %v", reconnectErr)
			}
			fencedAt = time.Time{}
			changed, err = f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, stampFence)
			require.NoError(t, err)
			require.True(t, changed)
		}
		require.NotEmpty(t, holders, "the holder never connected")
		require.False(t, fencedAt.IsZero(), "successful rotation never reached the offline fence")

		// The candidate connection can still be listed while PostgreSQL
		// processes its close. An old-password backend started before the
		// post-commit fence, even if it finished authentication later.
		var sessions []struct {
			PID             int32 `gorm:"column:pid"`
			BackendStart    time.Time
			State           string
			BackendType     string
			ApplicationName string
		}
		require.NoError(t, f.fleet.Gorm.Raw(`SELECT pid, backend_start, state, backend_type, application_name
FROM pg_stat_activity WHERE usename = ? ORDER BY pid`, user).Scan(&sessions).Error)
		oldSessions := 0
		for _, s := range sessions {
			t.Logf("pid=%d backend_start=%s state=%q backend_type=%q application_name=%q",
				s.PID, s.BackendStart.Format(time.RFC3339Nano), s.State, s.BackendType, s.ApplicationName)
			if !s.BackendStart.After(fencedAt) {
				oldSessions++
			}
		}
		require.Zero(t, oldSessions, "a session started at or before the post-commit fence (%s) survived the rotation", fencedAt.Format(time.RFC3339Nano))
		old, err := f.Fleet.connect(t.Context(), roots, user, f.Fleet.RuntimePassword)
		if old != nil {
			old.Close(t.Context())
		}
		require.True(t, rdb.IsInvalidPassword(err), "the server did not reject a new login with the old password: %v", err)
	})

	// Nobody ends dcctl's connections here, so the refusal must not say so.
	t.Run("a server that does not answer dcctl's logins", func(t *testing.T) {
		t.Parallel()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		require.NoError(t, err)
		defer l.Close()
		d := InstallDatabase{Host: "127.0.0.1", Port: uint16(l.Addr().(*net.TCPAddr).Port), Database: "silent"}
		err = d.settleSessions(t.Context(), x509.NewCertPool(), "fleet", candidate)
		require.ErrorIs(t, err, errTimedOut)
		require.NotErrorIs(t, err, ErrRuntimeSessionsHeld)
	})
}

// The rotation binds the new password's verifier and passes it to a nested
// ALTER ROLE. Neither the server log nor an error may carry it. The verifier
// here is a canary that migration-diff looks for in the server's output.
func TestFleetPGRotatePasswordKeepsVerifierPrivate(t *testing.T) {
	const verifier = "password-verifier-that-must-not-reach-a-log"
	f := newInstallFixture(t)
	f.prepare(t)
	ctx, role := t.Context(), rdb.QuoteIdentifier(rdb.AreaRoleName(f.Fleet.Database, "fleet"))
	for _, setting := range []string{"log_statement = 'all'", "plan_cache_mode = force_custom_plan",
		"debug_print_parse = on", "debug_print_rewritten = on", "debug_print_plan = on"} {
		require.NoError(t, f.fleet.Gorm.Exec("ALTER ROLE "+role+" SET "+setting).Error)
	}
	rotate := func() (int, error) {
		calls := 0
		_, err := f.Fleet.RotateRuntimePassword(ctx, f.CA, "fleet", "candidate-password-0123456789",
			func(string) (string, error) { return verifier, nil },
			func(context.Context) error {
				// The third check follows the change. Failing it rolls back.
				if calls++; calls == 3 {
					return context.Canceled
				}
				return nil
			})
		return calls, err
	}
	calls, err := rotate()
	require.ErrorIs(t, err, errRotation)
	require.Equal(t, 3, calls, "the password change did not run with debug logging enabled on the role")

	require.NoError(t, f.fleet.Gorm.Exec("ALTER ROLE "+role+" SET default_transaction_read_only = on").Error)
	calls, err = rotate()
	require.ErrorIs(t, err, errRotation)
	require.Equal(t, 2, calls, "the read-only server did not refuse the change")

	// The client receives the same context as the server log.
	tx, err := f.login(t, true).Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, "SELECT set_config('devicechain.rotation',$1,true)", verifier)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, changeRuntimePassword)
	var refused *pgconn.PgError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, "25006", refused.Code)
	require.NotContains(t, fmt.Sprintf("%+v", *refused), verifier, "the refused change reported the verifier")
}
