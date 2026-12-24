// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// ProblemParameterLogging refuses to send the verifier or adoption key.
const ProblemParameterLogging = "disable fleet owner and runtime parameter logging on success and error"

const unsafeParameterLoggingSetting = `CASE
	WHEN current_setting('log_parameter_max_length') <> '0' THEN 'log_parameter_max_length'
	WHEN current_setting('log_parameter_max_length_on_error') <> '0' THEN 'log_parameter_max_length_on_error'
	ELSE ` + unsafePlanLoggingSetting + ` END`

const parametersPrivate = `(` + unsafeParameterLoggingSetting + `) = ''`

// Rotation uses the same isolated, password-only connections as installation.
// Only a server rejection of the password is a successful negative probe.
func (d InstallDatabase) runtimeLogin(ctx context.Context, roots *x509.CertPool, area, password string) (*pgx.Conn, error) {
	user := rdb.AreaRoleName(d.Database, area)
	conn, err := d.connect(ctx, roots, user, password)
	if err != nil {
		if rdb.IsInvalidPassword(err) {
			return nil, nil
		}
		return nil, unverified("the login", err)
	}
	var report DatabaseReport
	report.inspect(ctx, conn, d, user, area+" runtime ", false, Prepared)
	if len(report.Problems) > 0 {
		conn.Close(ctx)
		// Every problem is fixed text.
		return nil, fmt.Errorf("%w: %s", errRotation, report.Problems[0])
	}
	var safe bool
	if err := conn.QueryRow(ctx, `SELECT `+parametersPrivate).Scan(&safe); err != nil {
		conn.Close(ctx)
		return nil, unverified("the parameter logging check", err)
	}
	if !safe {
		conn.Close(ctx)
		return nil, ErrAdoptionKeyLogging
	}
	return conn, nil
}

// PostgreSQL adds the text of a statement run by EXECUTE to the context of
// its error, and here that text holds the verifier. A read-only server is
// enough to cause one. Catch the error before it is reported and raise one
// that keeps only its code.
const changeRuntimePassword = `DO $rotate$ BEGIN
	EXECUTE format('ALTER ROLE CURRENT_USER PASSWORD %L',current_setting('devicechain.rotation'));
EXCEPTION WHEN OTHERS OR query_canceled THEN
	RAISE EXCEPTION 'runtime password change refused' USING ERRCODE = SQLSTATE;
END $rotate$`

var errRotation = errors.New("provider runtime password state unverified")

var errTimedOut = errors.New("timed out")

// unverified names the step that failed. Of the cause it keeps only a timeout
// or the server's error code: the text can hold a login or a password verifier.
func unverified(step string, err error) error {
	var wait net.Error
	switch code := rdb.SQLState(err); {
	case code != "":
		return fmt.Errorf("%w: %s failed with SQLSTATE %s", errRotation, step, code)
	case errors.As(err, &wait) && wait.Timeout():
		return fmt.Errorf("%w: %s %w", errRotation, step, errTimedOut)
	}
	return fmt.Errorf("%w: %s failed", errRotation, step)
}

// The caller's fence may report anything, so its error is not repeated.
var errNotOffline = fmt.Errorf("%w: the check that the provider's writers are offline failed", errRotation)

// ErrRuntimeSessionsHeld means another session of the runtime role kept
// ending dcctl's connections, so dcctl could not prove that every session
// opened with the old password has ended. A role may end its own backends,
// so only a database administrator can break this: end the role's sessions
// as a superuser, then retry with the same request.
var ErrRuntimeSessionsHeld = errors.New("another session of the runtime role keeps ending dcctl's connections. A database administrator must end the runtime role's sessions as a superuser, then retry with the same request")

// ErrRuntimePasswordUnknown means the server refused both the current and the
// candidate password, so dcctl cannot log in as the role to change it. Only a
// database administrator can recover: set the role's password to the
// candidate, end the role's sessions, and retry with the same request.
var ErrRuntimePasswordUnknown = errors.New("the database refuses both the current and the candidate runtime password. A database administrator must set the runtime role's password to the candidate and end the role's sessions, then retry with the same request")

func passwordState(oldOK, newOK bool, oldErr, newErr error) (bool, error) {
	if errors.Is(oldErr, ErrAdoptionKeyLogging) || errors.Is(newErr, ErrAdoptionKeyLogging) {
		return false, ErrAdoptionKeyLogging
	}
	if oldErr != nil {
		return false, fmt.Errorf("%w, with the current password", oldErr)
	}
	if newErr != nil {
		return false, fmt.Errorf("%w, with the candidate password", newErr)
	}
	if oldOK && newOK {
		return false, fmt.Errorf("%w: the server accepts both the current and the candidate password", errRotation)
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
			return unverified("ending the role's sessions", err)
		}
		// Before the count: a backend that finishes starting in between is
		// no longer unlisted, and the count below sees it.
		remains, err := endUnlistedSessions(ctx, conn)
		if err != nil {
			return unverified("ending the role's logins that are not listed yet", err)
		}
		// Activity statistics are a snapshot for the rest of a transaction.
		if _, err := conn.Exec(ctx, `SELECT pg_stat_clear_snapshot()`); err != nil {
			return unverified("the count of the role's sessions", err)
		}
		var left int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE usename = current_user AND pid <> pg_backend_pid()`).Scan(&left); err != nil {
			return unverified("the count of the role's sessions", err)
		}
		if left == 0 && !remains {
			return nil
		}
	}
	return fmt.Errorf("%w: a session of the runtime role did not end", errRotation)
}

// endUnlistedSessions ends the role's backends that have passed
// authentication but are not in pg_stat_activity yet, and reports whether one
// may remain. A backend is listed only at the end of its startup, and a client
// can hold it before that for as long as it likes, for example with
// post_auth_delay, which any login may set for itself. Such a backend was let
// in with the old password and would open its session after the rotation.
//
// It does hold its startup transaction's locks, which pg_locks shows to
// everyone. The view does not name the role, so try each such backend: the
// server refuses the ones that belong to another role or have not
// authenticated.
//
// Backends of every role come and go on a busy server, so one can be gone
// before its turn. The server answers false for that, and also for a backend
// that did not end in time. Only the second still holds its locks.
func endUnlistedSessions(ctx context.Context, conn *pgx.Conn) (remains bool, err error) {
	rows, err := conn.Query(ctx, `SELECT DISTINCT pid FROM pg_locks WHERE pid IS NOT NULL AND pid <> pg_backend_pid()
AND pid NOT IN (SELECT pid FROM pg_stat_activity WHERE pid IS NOT NULL)`)
	if err != nil {
		return false, err
	}
	pids, err := pgx.CollectRows(rows, pgx.RowTo[int32])
	if err != nil {
		return false, err
	}
	for _, pid := range pids {
		var ended bool
		if err := conn.QueryRow(ctx, `SELECT pg_terminate_backend($1, 5000)`, pid).Scan(&ended); rdb.IsInsufficientPrivilege(err) {
			continue
		} else if err != nil {
			return false, err
		}
		if ended {
			continue
		}
		var present bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_locks WHERE pid = $1)`, pid).Scan(&present); err != nil {
			return false, err
		}
		remains = remains || present
	}
	return remains, nil
}

// settleSessions runs once only the candidate works. PostgreSQL reads a
// login's verifier when authentication starts, and the client may take up
// to authentication_timeout to finish, while pg_stat_activity does not yet
// name the role. So a handshake begun with the old password before the
// change can still open a session after it. Keep ending the role's other
// sessions for that whole window plus a margin, reconnecting with the
// candidate if a holder ends ours, then prove none remains.
//
// The window is read once, at the start. An operator who lowers
// authentication_timeout during it only shortens what a handshake can take.
//
// A holder that already has a session can keep ending ours, because a role
// may end its own backends. That fails closed with ErrRuntimeSessionsHeld,
// which names the administrator's step.
func (d InstallDatabase) settleSessions(ctx context.Context, roots *x509.CertPool, area, candidate string) error {
	var conn *pgx.Conn
	defer func() {
		if conn != nil {
			conn.Close(context.WithoutCancel(ctx))
		}
	}()
	budget := sessionReconnects
	// Every connection a holder ends counts against one budget, wherever it
	// is ended: during login, inspection, the drain or the final proof.
	connect := func() error {
		for {
			if conn != nil {
				conn.Close(ctx)
				conn = nil
			}
			if ctx.Err() != nil {
				return fmt.Errorf("%w: stopped while ending the role's sessions", errRotation)
			}
			c, err := d.runtimeLogin(ctx, roots, area, candidate)
			if c != nil {
				conn = c
				return nil
			}
			if err == nil {
				// The candidate itself is refused: the state changed.
				return fmt.Errorf("%w: the server stopped accepting the candidate password", errRotation)
			}
			if errors.Is(err, ErrAdoptionKeyLogging) {
				return err
			}
			if budget == 0 {
				// A login that timed out was not ended by another session.
				if errors.Is(err, errTimedOut) {
					return err
				}
				return ErrRuntimeSessionsHeld
			}
			budget--
		}
	}
	if err := connect(); err != nil {
		return err
	}
	var secs int
	for conn.QueryRow(ctx, `SELECT setting::int FROM pg_settings WHERE name = 'authentication_timeout'`).Scan(&secs) != nil {
		if err := connect(); err != nil {
			return err
		}
	}
	if secs < 1 {
		return fmt.Errorf("%w: the server's authentication_timeout is not usable", errRotation)
	}
	deadline := time.Now().Add(time.Duration(secs)*time.Second + authenticationMargin)
	for {
		if _, err := conn.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
WHERE usename = current_user AND pid <> pg_backend_pid()`); err != nil {
			if err := connect(); err != nil {
				return err
			}
			continue
		}
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: stopped while ending the role's sessions", errRotation)
		case <-time.After(500 * time.Millisecond):
		}
	}
	for {
		err := endOtherSessions(ctx, conn)
		if err == nil || !conn.IsClosed() {
			return err
		}
		if budget == 0 {
			return ErrRuntimeSessionsHeld
		}
		budget--
		if err := connect(); err != nil {
			return err
		}
	}
}

// sessionReconnects bounds how often a holder may end dcctl's connection
// before the rotation stops and names the administrator's step.
const sessionReconnects = 10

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
		return false, fmt.Errorf("%w: the database CA, the candidate password or the area is not usable", errRotation)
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
		if fence(ctx) != nil {
			return false, errNotOffline
		}
		if err := d.settleSessions(ctx, roots, area, candidate); err != nil {
			return false, err
		}
		return true, nil
	}
	if verifier == nil {
		return false, fmt.Errorf("%w: the change did not take effect", errRotation)
	}
	if fence(ctx) != nil {
		return false, errNotOffline
	}
	v, err := verifier(candidate)
	if err != nil {
		return false, fmt.Errorf("%w: the candidate password has no verifier", errRotation)
	}
	// Bind even the SCRAM verifier. Utility statements cannot take a
	// parameter directly. The setting lasts only until this transaction ends.
	err = pgx.BeginFunc(ctx, old, func(tx pgx.Tx) error {
		if err := suppressAdoptionDebugLogging(func(q string) error {
			_, err := tx.Exec(ctx, q)
			return err
		}); err != nil {
			return fmt.Errorf("%w: debug logging could not be turned off", errRotation)
		}
		// Another session of the role cannot block the change. Ending them
		// here is best effort: a holder can reconnect until the commit, so
		// the proof that none remains comes after it, in settleSessions.
		var exclusive, safe bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1), `+parametersPrivate,
			rdb.AdvisoryLockKey("fleet.provider.password."+area)).Scan(&exclusive, &safe); err != nil {
			return unverified("the rotation lock", err)
		}
		if !exclusive {
			return fmt.Errorf("%w: another rotation or abort holds the rotation lock", errRotation)
		}
		if !safe {
			return ErrAdoptionKeyLogging
		}
		if fence(ctx) != nil {
			return errNotOffline
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('devicechain.rotation',$1,true)", v); err != nil {
			return unverified("the password change", err)
		}
		if _, err := tx.Exec(ctx, changeRuntimePassword); err != nil {
			return unverified("the password change", err)
		}
		if _, err := tx.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
WHERE usename = current_user AND pid <> pg_backend_pid()`); err != nil {
			return unverified("ending the role's sessions", err)
		}
		if fence(ctx) != nil {
			return errNotOffline
		}
		return nil
	})
	if errors.Is(err, ErrAdoptionKeyLogging) {
		return false, err
	}
	if err != nil {
		if !old.IsClosed() {
			if !errors.Is(err, errRotation) {
				err = unverified("the commit of the password change", err)
			}
			return false, err
		}
		return recoverPasswordChange(ctx, func() (bool, error) {
			return d.RotateRuntimePassword(ctx, ca, area, candidate, nil, fence)
		})
	}
	// Now only the candidate works: the changed branch settles every
	// session a holder of the old password opened or is still opening.
	return d.RotateRuntimePassword(ctx, ca, area, candidate, nil, fence)
}

// A closed connection can mean a lost commit reply or cancellation.
// Check for cancellation on both sides of the second login attempt.
func recoverPasswordChange(ctx context.Context, recheck func() (bool, error)) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	changed, err := recheck()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil && changed {
		return true, nil
	}
	if errors.Is(err, ErrRuntimePasswordUnknown) || errors.Is(err, ErrAdoptionKeyLogging) {
		return false, err
	}
	return false, ErrRuntimeSessionsHeld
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
