// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Decisions about a SAML connection's trust against the writers they race, on a REAL
// PostgreSQL: SQLite drops the row locks that serialize them. In each test one side is stopped
// inside its transaction, the other must WAIT, and both orders must end in a state one of the
// two orders alone could have produced.
//
//	DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT=$PORT go test -tags "integration claims_dormant" -count=1 -run SamlPg ./iam/ -v
package iam

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-user-management/internal/concurrencytest"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type samlPg struct {
	s    *Store
	sec  secrets.SecretStore
	db   *gorm.DB
	conn *IdpConnection
}

func samlPgCert(name string) SamlCertificate {
	return SamlCertificate{Fingerprint: name, KeyDigest: "key-" + name, Certificate: "pem",
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
}

func samlPgProposal(certs ...string) SamlProposal {
	p := SamlProposal{EntityID: "https://idp.example/entity", SsoURL: "https://idp.example/sso"}
	for _, c := range certs {
		p.Certificates = append(p.Certificates, samlPgCert(c))
	}
	return p
}

// newSamlPg is a live tenant with one SAML connection whose only certificate waits.
func newSamlPg(t *testing.T) *samlPg {
	t.Helper()
	s, sec := newMfaPostgres(t)
	ctx := context.Background()
	tier, err := s.TenantTierByToken(ctx, "silver")
	require.NoError(t, err)
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "acme", Enabled: true, TierID: tier.ID, PurgeState: PurgeActive}))
	f := &samlPg{s: s, sec: sec, db: s.sys(ctx)}
	f.conn = f.connection("acme-saml")
	require.NoError(t, f.create(ctx, f.conn))
	return f
}

func (f *samlPg) connection(token string) *IdpConnection {
	return &IdpConnection{Token: token, Name: token, Kind: IdpKindTenant}
}

func (f *samlPg) create(ctx context.Context, c *IdpConnection) error {
	_, err := f.s.CreateSamlConnection(ctx, f.sec, []byte("key"), c, &SamlConnection{TenantId: "acme"}, samlPgProposal("first"), "op")
	return err
}

func (f *samlPg) confirm(ctx context.Context) error {
	_, _, err := f.s.ConfirmSamlCertificate(ctx, f.conn.ID, "first", 1, "op")
	return err
}

func (f *samlPg) retire(ctx context.Context) error {
	_, _, err := f.s.RetireSamlCertificate(ctx, f.conn.ID, "first", "op")
	return err
}

func (f *samlPg) propose(ctx context.Context) error {
	_, _, err := f.s.ProposeSamlTrust(ctx, f.conn.ID, samlPgProposal("second"), "op")
	return err
}

func (f *samlPg) remove(ctx context.Context) error {
	return f.s.DeleteIdpConnection(ctx, f.sec, f.conn)
}

// cut begins the tenant's deletion the way the admin API does.
func (f *samlPg) cut(ctx context.Context) error {
	return f.s.InTransaction(ctx, func(tx *Store) error {
		tenant, err := tx.LockTenant(ctx, "acme")
		if err != nil {
			return err
		}
		return tx.BeginLockedTenantPurge(ctx, tenant)
	})
}

// states is every certificate's state, by fingerprint.
func (f *samlPg) states(t *testing.T) map[string]SamlCertificateState {
	t.Helper()
	var rows []SamlCertificate
	require.NoError(t, f.db.Find(&rows).Error)
	out := map[string]SamlCertificateState{}
	for _, r := range rows {
		out[r.Fingerprint] = r.State
	}
	return out
}

type samlPgWrite func(ctx context.Context) error

// beforeMembershipUpdate is where a connection's deletion is stopped instead: it reads nothing
// after its lock, and its first write is to the memberships the connection manages.
const beforeMembershipUpdate = "iam_memberships"

// race stops first right after it read the table, runs second into it, and lets go once
// second is seen waiting for a lock. It returns what each of them answered.
func (f *samlPg) race(t *testing.T, first, second samlPgWrite, table string) (error, error) {
	t.Helper()
	return f.raceWaiting(t, first, second, table, 2)
}

// raceWaiting is race where the barrier sees waiting sessions: it does not count one that waits
// in a DELETE.
func (f *samlPg) raceWaiting(t *testing.T, first, second samlPgWrite, table string, waiting int) (error, error) {
	t.Helper()
	ctx := context.Background()
	release := concurrencytest.Park(t, f.db, table == beforeMembershipUpdate, func(tx *gorm.DB) bool {
		return tx.Statement.Table == table
	})
	a := async(func() error { return first(concurrencytest.Context(ctx, false)) })
	requireLockWaiter(t, f.db)
	requireWaiting(t, a, "the first writer, at the barrier,")
	b := async(func() error { return second(ctx) })
	requireWaiting(t, b, "the second writer")
	release(waiting)
	return receive(t, a), receive(t, b)
}

func TestSamlPgConfirmAgainstRetire(t *testing.T) {
	t.Run("confirm first", func(t *testing.T) {
		f := newSamlPg(t)
		confirmed, retired := f.race(t, f.confirm, f.retire, "iam_saml_certificates")
		require.NoError(t, confirmed)
		require.NoError(t, retired)
		require.Equal(t, map[string]SamlCertificateState{"first": SamlCertificateRetired}, f.states(t))
	})
	t.Run("retire first", func(t *testing.T) {
		f := newSamlPg(t)
		retired, confirmed := f.race(t, f.retire, f.confirm, "iam_saml_certificates")
		require.NoError(t, retired)
		require.ErrorIs(t, confirmed, ErrSamlStale)
		require.Equal(t, map[string]SamlCertificateState{"first": SamlCertificateRetired}, f.states(t))
	})
}

// The new metadata no longer names the certificate being confirmed.
func TestSamlPgConfirmAgainstImport(t *testing.T) {
	t.Run("confirm first", func(t *testing.T) {
		f := newSamlPg(t)
		confirmed, proposed := f.race(t, f.confirm, f.propose, "iam_saml_certificates")
		require.NoError(t, confirmed)
		require.NoError(t, proposed)
		require.Equal(t, map[string]SamlCertificateState{"first": SamlCertificateActive, "second": SamlCertificateStaged}, f.states(t),
			"an import judged on the state before the confirmation removed a trusted certificate")
	})
	t.Run("import first", func(t *testing.T) {
		f := newSamlPg(t)
		proposed, confirmed := f.race(t, f.propose, f.confirm, "iam_saml_certificates")
		require.NoError(t, proposed)
		require.ErrorIs(t, confirmed, ErrSamlStale)
		require.Equal(t, map[string]SamlCertificateState{"second": SamlCertificateStaged}, f.states(t))
	})
}

func TestSamlPgConfirmAgainstDelete(t *testing.T) {
	gone := func(t *testing.T, f *samlPg) {
		t.Helper()
		require.Empty(t, f.states(t))
		require.Zero(t, count(t, f.s, &SamlConnection{}))
		require.Zero(t, count(t, f.s, &IdpConnection{}))
	}
	t.Run("confirm first", func(t *testing.T) {
		f := newSamlPg(t)
		confirmed, removed := f.race(t, f.confirm, f.remove, "iam_saml_certificates")
		require.NoError(t, confirmed)
		require.NoError(t, removed)
		gone(t, f)
	})
	t.Run("delete first", func(t *testing.T) {
		f := newSamlPg(t)
		removed, confirmed := f.race(t, f.remove, f.confirm, beforeMembershipUpdate)
		require.NoError(t, removed)
		require.ErrorIs(t, confirmed, gorm.ErrRecordNotFound)
		gone(t, f)
	})
}

// cutFirst holds a deletion of the tenant that has begun but not committed, runs write into it,
// and returns what write answered once the deletion committed.
func (f *samlPg) cutFirst(t *testing.T, write samlPgWrite) error {
	t.Helper()
	ctx := context.Background()
	held, commit := make(chan struct{}), make(chan struct{})
	cut := async(func() error {
		return f.s.InTransaction(ctx, func(tx *Store) error {
			tenant, err := tx.LockTenant(ctx, "acme")
			if err == nil {
				err = tx.BeginLockedTenantPurge(ctx, tenant)
			}
			close(held)
			<-commit
			return err
		})
	})
	<-held
	done := async(func() error { return write(ctx) })
	defer func() {
		select {
		case <-commit:
		default:
			close(commit)
		}
	}()
	requireWaiting(t, done, "the SAML writer")
	requireLockWaiter(t, f.db)
	close(commit)
	require.NoError(t, receive(t, cut))
	return receive(t, done)
}

// sweep is the real relational sweep of the tenant, whose deletion has begun.
func (f *samlPg) sweep(t *testing.T) samlPgWrite {
	t.Helper()
	ctx := context.Background()
	tenant, err := f.s.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, PurgePurging, tenant.PurgeState)
	plan, err := tenantpurge.Classify(ctx, f.db)
	require.NoError(t, err)
	return func(ctx context.Context) error {
		_, err := tenantpurge.Sweep(ctx, f.db, plan, "acme", *tenant.PurgeEpoch, nil)
		return err
	}
}

// erase runs the sweep, and nothing of the tenant's SAML trust may be left.
func (f *samlPg) erase(t *testing.T) {
	t.Helper()
	require.NoError(t, f.sweep(t)(context.Background()))
	require.Empty(t, f.states(t))
	require.Zero(t, count(t, f.s, &SamlConnection{}))
}

func TestSamlPgConfirmAgainstTenantPurge(t *testing.T) {
	t.Run("confirm first", func(t *testing.T) {
		f := newSamlPg(t)
		confirmed, cut := f.race(t, f.confirm, f.cut, "iam_tenants")
		require.NoError(t, confirmed)
		require.NoError(t, cut)
		require.Equal(t, map[string]SamlCertificateState{"first": SamlCertificateActive}, f.states(t))
		// Withdrawing still works for a tenant that is being deleted.
		require.NoError(t, f.retire(context.Background()))
		f.erase(t)
	})
	t.Run("purge first", func(t *testing.T) {
		f := newSamlPg(t)
		require.ErrorIs(t, f.cutFirst(t, f.confirm), ErrUnknownTenant)
		require.Equal(t, map[string]SamlCertificateState{"first": SamlCertificateStaged}, f.states(t))
		f.erase(t)
	})
}

func TestSamlPgCreateAgainstTenantPurge(t *testing.T) {
	create := func(f *samlPg) samlPgWrite {
		return func(ctx context.Context) error { return f.create(ctx, f.connection("late")) }
	}
	t.Run("create first", func(t *testing.T) {
		f := newSamlPg(t)
		created, cut := f.race(t, create(f), f.cut, "iam_tenants")
		require.NoError(t, created)
		require.NoError(t, cut)
		require.EqualValues(t, 2, count(t, f.s, &SamlConnection{}))
		f.erase(t)
	})
	t.Run("purge first", func(t *testing.T) {
		f := newSamlPg(t)
		require.ErrorIs(t, f.cutFirst(t, create(f)), ErrUnknownTenant)
		_, err := f.s.IdpConnectionByToken(context.Background(), "late")
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		f.erase(t)
	})
}

// Withdrawing a certificate stays allowed while the tenant is being erased, so it meets the
// erasure itself. It either finishes first or finds nothing; it never reports, and has audited,
// a change that met no row.
func TestSamlPgRetireAgainstTheErasure(t *testing.T) {
	t.Run("retire first", func(t *testing.T) {
		f := newSamlPg(t)
		require.NoError(t, f.cut(context.Background()))
		retired, swept := f.raceWaiting(t, f.retire, f.sweep(t), "iam_saml_certificates", 1)
		require.NoError(t, retired)
		require.NoError(t, swept)
		require.Empty(t, f.states(t))
	})
	t.Run("erasure first", func(t *testing.T) {
		f := newSamlPg(t)
		require.NoError(t, f.cut(context.Background()))
		// The sweep's own statements in its order, held before it commits.
		erasing := f.db.Begin()
		require.NoError(t, erasing.Error)
		defer erasing.Rollback()
		for _, table := range []string{"iam_saml_certificates", "iam_saml_connections", "iam_idp_connection_tenants"} {
			require.NoError(t, erasing.Exec(`DELETE FROM "user-management".`+table+` WHERE tenant_id = 'acme'`).Error)
		}
		retired := async(func() error { return f.retire(context.Background()) })
		requireWaiting(t, retired, "withdrawing the certificate")
		require.NoError(t, erasing.Commit().Error)
		require.ErrorIs(t, receive(t, retired), gorm.ErrRecordNotFound)
	})
}

// Two pods are handed the same assertion at once: the second waits for the first and is refused.
// Sign-ins with others wait for nobody, not even over the ended rows both would clear away.
func TestSamlPgAnAssertionIsUsedOnceAcrossPods(t *testing.T) {
	f := newSamlPg(t)
	ctx := context.Background()
	c := &SamlConnection{ConnectionID: f.conn.ID, TenantId: "acme"}
	later := time.Now().Add(time.Hour)
	require.NoError(t, f.s.UseSamlAssertion(ctx, c, "ended", later))
	require.NoError(t, f.db.Model(&SamlAssertion{}).Where("assertion_id = 'ended'").Update("expires_at", time.Now().Add(-time.Hour)).Error)
	use := func(id string) <-chan error {
		return async(func() error { return f.s.UseSamlAssertion(ctx, c, id, later) })
	}

	held, commit := make(chan struct{}), make(chan struct{})
	first := async(func() error {
		return f.s.InTransaction(ctx, func(tx *Store) error {
			err := tx.UseSamlAssertion(ctx, c, "same", later)
			close(held)
			<-commit
			return err
		})
	})
	<-held
	second := use("same")
	requireWaiting(t, second, "the same assertion")
	require.NoError(t, receive(t, use("other")))
	close(commit)
	require.NoError(t, receive(t, first))
	require.ErrorIs(t, receive(t, second), ErrSamlReplayed)

	var left []string
	require.NoError(t, f.db.Model(&SamlAssertion{}).Order("assertion_id").Pluck("assertion_id", &left).Error)
	require.Equal(t, []string{"other", "same"}, left)
	require.NoError(t, f.remove(ctx))
	require.Zero(t, count(t, f.s, &SamlAssertion{}))
}

func TestSamlPgATakenTokenIsRefusedInOurOwnWords(t *testing.T) {
	f := newSamlPg(t)
	err := f.create(context.Background(), f.connection("acme-saml"))
	require.ErrorIs(t, err, ErrInvalidIdpConnection)
	require.ErrorContains(t, err, `the token "acme-saml" is already used`)
	require.NotContains(t, err.Error(), "SQLSTATE")
	require.NotContains(t, err.Error(), "idx_")
}

// The migration on a database from before it, while a sign-in reads which tenants a connection
// serves: that reader is not waited for, and so nobody queues behind the migration there.
func TestSamlPgTheMigrationDoesNotWaitForReadersOfTheServedTenants(t *testing.T) {
	s, _ := newMfaPostgres(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db := s.sys(ctx)
	for _, undo := range []string{
		`DROP TABLE "user-management".iam_saml_assertions`,
		`DROP TABLE "user-management".iam_saml_certificates`, `DROP TABLE "user-management".iam_saml_connections`,
		`ALTER TABLE "user-management".iam_idp_connections DROP COLUMN protocol`,
	} {
		require.NoError(t, db.Exec(undo).Error)
	}
	reader := s.sys(context.Background()).Begin()
	require.NoError(t, reader.Error)
	defer reader.Rollback()
	var served int64
	require.NoError(t, reader.Model(&IdpConnectionTenant{}).Count(&served).Error)
	require.NoError(t, schema.NewSamlMigration().Migrate(db))
	require.NoError(t, reader.Model(&IdpConnectionTenant{}).Count(&served).Error, "the reader was still there")
	require.True(t, db.Migrator().HasTable(&SamlCertificate{}))
}
