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
	"net"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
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

func startStalledLogin(t *testing.T, dsn, database, user, password string) *stalledLogin {
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	conn, err := net.DialTimeout("tcp", u.Host, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(3*time.Minute)))
	fe := pgproto3.NewFrontend(conn, conn)
	fe.Send(&pgproto3.StartupMessage{ProtocolVersion: pgproto3.ProtocolVersionNumber, Parameters: map[string]string{"user": user, "database": database}})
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
		stalled := startStalledLogin(t, f.fleet.DSN, f.Fleet.Database, user, f.Fleet.RuntimePassword)
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, offline)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, stalled.finish(), "an old-password handshake begun before the change opened a session after it")
	})
}
