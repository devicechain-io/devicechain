// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// Rotation uses the same isolated, password-only connections as installation.
// Only a server rejection of the password is a successful negative probe.
func (d InstallDatabase) runtimeLogin(ctx context.Context, roots *x509.CertPool, area, password string) (*pgx.Conn, error) {
	user := rdb.AreaRoleName(d.Database, area)
	conn, err := d.connect(ctx, roots, user, password)
	if err != nil {
		if rdb.IsInvalidPassword(err) {
			return nil, nil
		}
		return nil, errRotation
	}
	var report DatabaseReport
	report.inspect(ctx, conn, d, user, area, false, Prepared)
	var safe bool
	if len(report.Problems) > 0 || conn.QueryRow(ctx, `SELECT current_setting('log_parameter_max_length')='0' AND current_setting('log_parameter_max_length_on_error')='0'`).Scan(&safe) != nil || !safe {
		conn.Close(ctx)
		return nil, errRotation
	}
	return conn, nil
}

var errRotation = errors.New("provider runtime password state unverified")

// ErrRuntimePasswordUnknown means the server refused both the current and the
// candidate password, so dcctl cannot log in as the role to change it. Only a
// database administrator can recover: set the role's password to the
// candidate, end the role's sessions, and retry with the same request.
var ErrRuntimePasswordUnknown = errors.New("the database refuses both the current and the candidate runtime password. A database administrator must set the runtime role's password to the candidate and end the role's sessions, then retry with the same request")

func passwordState(oldOK, newOK bool, oldErr, newErr error) (bool, error) {
	if oldErr != nil || newErr != nil || oldOK && newOK {
		return false, errRotation
	}
	if !oldOK && !newOK {
		return false, ErrRuntimePasswordUnknown
	}
	return newOK, nil
}

// endOtherSessions ends every other backend of the connection's role and
// proves none remains. Changing a password does not end existing sessions,
// so a holder of the old one would otherwise keep its connection.
func endOtherSessions(ctx context.Context, conn *pgx.Conn) error {
	for range 3 {
		if _, err := conn.Exec(ctx, `SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity
WHERE usename = current_user AND pid <> pg_backend_pid()`); err != nil {
			return errRotation
		}
		// Activity statistics are a snapshot for the rest of a transaction.
		if _, err := conn.Exec(ctx, `SELECT pg_stat_clear_snapshot()`); err != nil {
			return errRotation
		}
		var left int
		if conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE usename = current_user AND pid <> pg_backend_pid()`).Scan(&left) != nil {
			return errRotation
		}
		if left == 0 {
			return nil
		}
	}
	return errRotation
}

// settleSessions runs once only the candidate works. PostgreSQL reads a
// login's verifier when authentication starts, and the client may take up
// to authentication_timeout to finish, while pg_stat_activity does not yet
// name the role. So a handshake begun with the old password before the
// change can still open a session after it. Keep ending the role's other
// sessions for that whole window plus a margin, reconnecting with the
// candidate if a holder ends ours, then prove none remains.
func (d InstallDatabase) settleSessions(ctx context.Context, roots *x509.CertPool, area, candidate string) error {
	var conn *pgx.Conn
	defer func() {
		if conn != nil {
			conn.Close(context.WithoutCancel(ctx))
		}
	}()
	connect := func() error {
		if conn != nil {
			conn.Close(ctx)
		}
		var err error
		if conn, err = d.runtimeLogin(ctx, roots, area, candidate); err != nil || conn == nil {
			conn = nil
			return errRotation
		}
		return nil
	}
	if err := connect(); err != nil {
		return err
	}
	var secs int
	if conn.QueryRow(ctx, `SELECT setting::int FROM pg_settings WHERE name = 'authentication_timeout'`).Scan(&secs) != nil || secs < 1 {
		return errRotation
	}
	deadline := time.Now().Add(time.Duration(secs)*time.Second + authenticationMargin)
	reconnects := 0
	for {
		if _, err := conn.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
WHERE usename = current_user AND pid <> pg_backend_pid()`); err != nil {
			if ctx.Err() != nil || reconnects == 10 || connect() != nil {
				return errRotation
			}
			reconnects++
			continue
		}
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return errRotation
		case <-time.After(500 * time.Millisecond):
		}
	}
	return endOtherSessions(ctx, conn)
}

// authenticationMargin covers clock and scheduling slack past the server's
// authentication_timeout.
const authenticationMargin = 2 * time.Second

// RotateRuntimePassword returns true only when the new password alone works.
// Passing a verifier generator and an offline fence permits one cutover.
// With the offline fence, a candidate that already works (an earlier cutover
// whose reply was lost, or an administrator's change) is accepted only after
// every other session of the role has been ended, through the whole window
// in which an old-password handshake could still complete.
// An ordinary role can change its own password. No owner privilege is added.
func (d InstallDatabase) RotateRuntimePassword(ctx context.Context, ca []byte, area, candidate string, verifier func(string) (string, error), fence func(context.Context) error) (bool, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) || candidate == d.RuntimePassword || len(candidate) < 16 || (area != "fleet" && area != "user-management") {
		return false, errRotation
	}
	old, e1 := d.runtimeLogin(ctx, roots, area, d.RuntimePassword)
	if old != nil {
		defer old.Close(ctx)
	}
	next, e2 := d.runtimeLogin(ctx, roots, area, candidate)
	if next != nil {
		defer next.Close(ctx)
	}
	changed, err := passwordState(old != nil, next != nil, e1, e2)
	if err != nil || fence == nil {
		return changed, err
	}
	if changed {
		if fence(ctx) != nil || d.settleSessions(ctx, roots, area, candidate) != nil {
			return false, errRotation
		}
		return true, nil
	}
	if verifier == nil || fence(ctx) != nil {
		return false, errRotation
	}
	v, err := verifier(candidate)
	if err != nil {
		return false, errRotation
	}
	// Bind even the SCRAM verifier. Utility statements cannot take a
	// parameter directly. The setting lasts only until this transaction ends.
	err = pgx.BeginFunc(ctx, old, func(tx pgx.Tx) error {
		// Another session of the role cannot block the change. Ending them
		// here is best effort: a holder can reconnect until the commit, so
		// the proof that none remains comes after it, in settleSessions.
		var exclusive bool
		if tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1) AND
 current_setting('log_parameter_max_length')='0' AND current_setting('log_parameter_max_length_on_error')='0'`,
			rdb.AdvisoryLockKey("fleet.provider.password."+area)).Scan(&exclusive) != nil || !exclusive || fence(ctx) != nil {
			return errRotation
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('devicechain.rotation',$1,true)", v); err != nil {
			return errRotation
		}
		if _, err := tx.Exec(ctx, `DO $rotate$ BEGIN EXECUTE format('ALTER ROLE CURRENT_USER PASSWORD %L',current_setting('devicechain.rotation')); END $rotate$`); err != nil {
			return errRotation
		}
		if _, err := tx.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
WHERE usename = current_user AND pid <> pg_backend_pid()`); err != nil {
			return errRotation
		}
		return fence(ctx)
	})
	if err != nil {
		return false, errRotation
	}
	// Now only the candidate works: the changed branch settles every
	// session a holder of the old password opened or is still opening.
	return d.RotateRuntimePassword(ctx, ca, area, candidate, nil, fence)
}

// RotateAdoption binds exactly one project verifier under the same project
// lock and receipt checks as grant changes. An overlap is never accepted.
func (g GrantOperator) RotateAdoption(ctx context.Context, old, next []byte, apply bool) (changed bool, err error) {
	if len(old) != 32 || len(next) != 32 || bytes.Equal(old, next) || apply && g.BeforeCommit == nil {
		return false, errGrant
	}
	err = g.locked(ctx, func(tx *gorm.DB) error {
		if ok, e := g.receipt(tx); e != nil || !ok {
			return errGrant
		}
		if g.matchesVerifier(tx, next) {
			changed = true
			return nil
		}
		if !g.matchesVerifier(tx, old) {
			return errGrant
		}
		if !apply {
			return nil
		}
		if g.BeforeCommit(ctx) != nil {
			return errGrant
		}
		result := tx.Model(&providerAdoptionKey{}).Where("project_id = ? AND key_hash = ?", g.Project, old).Update("key_hash", next)
		if result.Error != nil || result.RowsAffected != 1 || !g.matchesVerifier(tx, next) {
			return errGrant
		}
		changed = true
		return nil
	})
	return changed && err == nil, err
}

// EndBrowserSessions keeps logout tombstones for unexpired cookies. Rotation
// also replaces the cookie key, invalidating outstanding authorization flows.
func (g GrantOperator) EndBrowserSessions(ctx context.Context, apply bool) error {
	return g.locked(ctx, func(tx *gorm.DB) error {
		if ok, e := g.receipt(tx); e != nil || !ok {
			return errGrant
		}
		if apply {
			if g.BeforeCommit == nil || g.BeforeCommit(ctx) != nil {
				return errGrant
			}
			if tx.Model(&providerBrowserState{}).Where("ended_at IS NULL").Update("ended_at", rdb.WallNowExpr(tx, time.Now)).Error != nil {
				return errGrant
			}
		}
		var n int64
		if tx.Model(&providerBrowserState{}).Where("ended_at IS NULL").Count(&n).Error != nil || n != 0 {
			return errGrant
		}
		return nil
	})
}

// BuiltinSigner reports only a fresh, unambiguous built-in snapshot.
func (t *KeyTrust) BuiltinSigner() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.issuers[IdentityIssuerBuiltin]
	if b == nil || b.blocked != nil || b.snapshot == nil || len(b.snapshot.keys) != 1 || t.now().Sub(b.freshAt) >= keyHardAge {
		return ""
	}
	for kid := range b.snapshot.keys {
		return kid
	}
	return ""
}
