// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"crypto/x509"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
)

// An abort decides only while no runtime password change can commit: one
// already committed fails the hold, one whose transaction is still open (its
// COMMIT in flight) holds the lock and fails it too, and one attempted during
// the hold cannot change the password.
func TestFleetPGAbortHoldsRuntimePassword(t *testing.T) {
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
	plain := func(p string) (string, error) { return p, nil }
	offline := func(context.Context) error { return nil }
	oldWorks := func(t *testing.T, f installFixture, roots *x509.CertPool, user string) bool {
		c, err := f.Fleet.connect(t.Context(), roots, user, f.Fleet.RuntimePassword)
		if err != nil {
			return false
		}
		c.Close(context.Background())
		return true
	}

	// A password changed after the hold's first login, before its lock, is
	// seen by the second login, taken under the lock. dcctl's own writer ends
	// the role's sessions first, so this is a change made out of band, by an
	// administrator. Not parallel: the seam is package state, and the
	// parallel subtests start after this one.
	t.Run("a change committed before the lock refuses", func(t *testing.T) {
		f, _, user := setup(t)
		holdLocking = func(context.Context) {
			require.NoError(t, f.fleet.Gorm.Exec("ALTER ROLE "+rdb.QuoteIdentifier(user)+" PASSWORD '"+candidate+"'").Error)
		}
		defer func() { holdLocking = nil }()
		err := f.Fleet.HoldRuntimePassword(t.Context(), f.CA, "fleet", func(context.Context) error { t.Fatal("decided over a switched password"); return nil })
		require.ErrorIs(t, err, ErrSwitchUnexcluded)
	})

	t.Run("baseline holds and writes nothing", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		called := false
		require.NoError(t, f.Fleet.HoldRuntimePassword(t.Context(), f.CA, "fleet", func(context.Context) error { called = true; return nil }))
		require.True(t, called)
		require.True(t, oldWorks(t, f, roots, user))
	})

	t.Run("a change attempted during the hold cannot commit", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		require.NoError(t, f.Fleet.HoldRuntimePassword(t.Context(), f.CA, "fleet", func(ctx context.Context) error {
			changed, err := f.Fleet.RotateRuntimePassword(ctx, f.CA, "fleet", candidate, plain, offline)
			require.Error(t, err)
			require.False(t, changed)
			return nil
		}))
		require.True(t, oldWorks(t, f, roots, user), "a password change committed during the hold")
	})

	t.Run("a committed change refuses", func(t *testing.T) {
		t.Parallel()
		f, _, _ := setup(t)
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, offline)
		require.NoError(t, err)
		require.True(t, changed)
		err = f.Fleet.HoldRuntimePassword(t.Context(), f.CA, "fleet", func(context.Context) error { t.Fatal("decided over a switched password"); return nil })
		require.ErrorIs(t, err, ErrSwitchUnexcluded)
	})

	// The forward writer's transaction is open with the new password set and
	// its COMMIT not yet applied. The old password still logs in, so a
	// read-only proof would pass. The hold must refuse, and after the commit
	// lands it must refuse again.
	t.Run("an open switch transaction across the final proof refuses", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		writer, err := f.Fleet.connect(t.Context(), roots, user, f.Fleet.RuntimePassword)
		require.NoError(t, err)
		defer writer.Close(context.Background())
		tx, err := writer.Begin(t.Context())
		require.NoError(t, err)
		var held bool
		require.NoError(t, tx.QueryRow(t.Context(), "SELECT pg_try_advisory_xact_lock($1)", rdb.AdvisoryLockKey("fleet.provider.password.fleet")).Scan(&held))
		require.True(t, held)
		_, err = tx.Exec(t.Context(), "ALTER ROLE CURRENT_USER PASSWORD '"+candidate+"'")
		require.NoError(t, err)
		require.True(t, oldWorks(t, f, roots, user), "the uncommitted change is already visible")
		decided := false
		err = f.Fleet.HoldRuntimePassword(t.Context(), f.CA, "fleet", func(context.Context) error { decided = true; return nil })
		require.ErrorIs(t, err, ErrSwitchLocked, "lock contention must not read as a changed credential")
		require.False(t, decided)
		require.NoError(t, tx.Commit(t.Context()))
		err = f.Fleet.HoldRuntimePassword(t.Context(), f.CA, "fleet", func(context.Context) error { decided = true; return nil })
		require.ErrorIs(t, err, ErrSwitchUnexcluded)
		require.False(t, decided)
	})
}

// What the hold does not exclude, and how its caller learns of it.
func TestFleetPGAbortHoldLimits(t *testing.T) {
	const candidate = "candidate-password-0123456789"
	setup := func(t *testing.T) (installFixture, *x509.CertPool, string) {
		f := newInstallFixture(t)
		f.prepare(t)
		roots := x509.NewCertPool()
		require.True(t, roots.AppendCertsFromPEM(f.CA))
		return f, roots, rdb.AreaRoleName(f.Fleet.Database, "fleet")
	}
	// The runtime role changes its own password without the advisory lock,
	// after the hold's second login. The hold cannot see it. The proof its
	// caller takes before anything destructive does.
	t.Run("a self-ALTER inside the hold is caught by the next proof", func(t *testing.T) {
		t.Parallel()
		f, roots, user := setup(t)
		require.NoError(t, f.Fleet.HoldRuntimePassword(t.Context(), f.CA, "fleet", func(ctx context.Context) error {
			c, err := f.Fleet.connect(ctx, roots, user, f.Fleet.RuntimePassword)
			require.NoError(t, err)
			defer c.Close(context.Background())
			_, err = c.Exec(ctx, "ALTER ROLE CURRENT_USER PASSWORD '"+candidate+"'")
			require.NoError(t, err, "the runtime role could not change its own password")
			return nil
		}))
		err := f.Fleet.HoldRuntimePassword(t.Context(), f.CA, "fleet", func(context.Context) error { t.Fatal("decided over a changed password"); return nil })
		require.ErrorIs(t, err, ErrSwitchUnexcluded)
	})
	// The hold's session dies while fn runs: PostgreSQL releases the lock.
	// The hold reports it instead of returning fn's success.
	t.Run("a lost session is reported", func(t *testing.T) {
		t.Parallel()
		failed := errors.New("decision failed")
		for _, fnErr := range []error{nil, failed} {
			f, _, user := setup(t)
			err := f.Fleet.HoldRuntimePassword(t.Context(), f.CA, "fleet", func(context.Context) error {
				var n int
				require.NoError(t, f.fleet.Gorm.Raw("SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE usename = ?", user).Scan(&n).Error)
				require.Equal(t, 1, n)
				return fnErr
			})
			require.ErrorIs(t, err, ErrHoldLost, "fn returned %v", fnErr)
			if fnErr != nil {
				require.ErrorIs(t, err, fnErr)
			}
		}
	})
}

// The same for the adoption verifier, under the project row lock.
func TestFleetPGAbortHoldsAdoption(t *testing.T) {
	setup := func(t *testing.T) (GrantOperator, []byte, []byte) {
		db := pgtest.OpenArea(t, "fleet").Gorm
		require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
		g := GrantOperator{DB: db, Project: "first", Issuer: "https://login.example.org", Operator: "operator", Binding: "plan"}
		old, next := make([]byte, 32), make([]byte, 32)
		next[0] = 1
		require.NoError(t, g.Prepare(t.Context(), old, false))
		require.NoError(t, g.Finalize(t.Context(), "admin@example.org", "inc1.initial"))
		return g, old, next
	}
	t.Run("baseline holds", func(t *testing.T) {
		g, old, _ := setup(t)
		called := false
		require.NoError(t, g.HoldAdoption(t.Context(), old, func(context.Context) error { called = true; return nil }))
		require.True(t, called)
	})
	t.Run("a committed change refuses", func(t *testing.T) {
		g, old, next := setup(t)
		g.BeforeCommit = func(context.Context) error { return nil }
		changed, err := g.RotateAdoption(t.Context(), old, next, true)
		require.NoError(t, err)
		require.True(t, changed)
		require.ErrorIs(t, g.HoldAdoption(t.Context(), old, func(context.Context) error { t.Fatal("decided over a switched key"); return nil }), ErrSwitchUnexcluded)
	})
	t.Run("an open switch transaction across the final proof refuses", func(t *testing.T) {
		g, old, next := setup(t)
		reached, release := make(chan struct{}), make(chan struct{})
		writer := g
		var once sync.Once
		// RotateAdoption fences before its update and again before COMMIT.
		// Stop at the second: the verifier is updated, the COMMIT not sent.
		var calls atomic.Int32
		writer.BeforeCommit = func(context.Context) error {
			if calls.Add(1) == 2 {
				once.Do(func() { close(reached); <-release })
			}
			return nil
		}
		done := make(chan error, 1)
		go func() { _, err := writer.RotateAdoption(context.Background(), old, next, true); done <- err }()
		<-reached
		decided := false
		held := make(chan error, 1)
		go func() {
			held <- g.HoldAdoption(t.Context(), old, func(context.Context) error { decided = true; return nil })
		}()
		select {
		case err := <-held:
			require.ErrorIs(t, err, ErrSwitchLocked, "lock contention must not read as a changed key")
		case <-time.After(10 * time.Second):
			t.Fatal("the hold waited for the open switch instead of refusing at once")
		}
		require.False(t, decided)
		close(release)
		require.NoError(t, <-done)
		require.ErrorIs(t, g.HoldAdoption(t.Context(), old, func(context.Context) error { decided = true; return nil }), ErrSwitchUnexcluded)
		require.False(t, decided)
	})
	t.Run("a change attempted during the hold checks its authorization after it", func(t *testing.T) {
		g, old, next := setup(t)
		var aborted atomic.Bool
		writer := g
		// The forward writer's fence: the receipt must still authorize it.
		writer.BeforeCommit = func(context.Context) error {
			if aborted.Load() {
				return errors.New("receipt changed")
			}
			return nil
		}
		done := make(chan error, 1)
		require.NoError(t, g.HoldAdoption(t.Context(), old, func(context.Context) error {
			go func() { _, err := writer.RotateAdoption(context.Background(), old, next, true); done <- err }()
			select {
			case err := <-done:
				t.Fatalf("the writer did not wait for the hold: %v", err)
			case <-time.After(500 * time.Millisecond):
			}
			aborted.Store(true) // the durable abort decision, inside the hold
			return nil
		}))
		require.Error(t, <-done)
		called := false
		require.NoError(t, g.HoldAdoption(t.Context(), old, func(context.Context) error { called = true; return nil }))
		require.True(t, called, "the writer changed the key after the abort decision")
	})
	t.Run("a lost session is reported", func(t *testing.T) {
		// Whether fn succeeded or failed, its session's loss is reported, and
		// fn's own error is kept beside it.
		failed := errors.New("decision failed")
		for _, fnErr := range []error{nil, failed} {
			g, old, _ := setup(t)
			err := g.HoldAdoption(t.Context(), old, func(context.Context) error {
				var n int
				require.NoError(t, g.DB.Raw("SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND state LIKE 'idle in transaction%'").Scan(&n).Error)
				require.Equal(t, 1, n)
				return fnErr
			})
			require.ErrorIs(t, err, ErrHoldLost, "fn returned %v", fnErr)
			if fnErr != nil {
				require.ErrorIs(t, err, fnErr)
			}
		}
	})
}
