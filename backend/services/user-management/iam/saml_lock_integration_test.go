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
	return f.s.CreateSamlConnection(ctx, c, &SamlConnection{TenantId: "acme"}, samlPgProposal("first"), "op")
}

func (f *samlPg) confirm(ctx context.Context) error {
	return f.s.ConfirmSamlCertificate(ctx, f.conn.ID, "first", 1, "op")
}

func (f *samlPg) retire(ctx context.Context) error {
	return f.s.RetireSamlCertificate(ctx, f.conn.ID, "first", "op")
}

func (f *samlPg) propose(ctx context.Context) error {
	return f.s.ProposeSamlTrust(ctx, f.conn.ID, samlPgProposal("second"), "op")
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
	ctx := context.Background()
	release := concurrencytest.Park(t, f.db, table == beforeMembershipUpdate, func(tx *gorm.DB) bool {
		return tx.Statement.Table == table
	})
	a := async(func() error { return first(concurrencytest.Context(ctx, false)) })
	requireLockWaiter(t, f.db)
	requireWaiting(t, a, "the first writer, at the barrier,")
	b := async(func() error { return second(ctx) })
	requireWaiting(t, b, "the second writer")
	release(2)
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

// erase runs the real relational sweep, and nothing of the tenant's SAML trust may be left.
func (f *samlPg) erase(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	tenant, err := f.s.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, PurgePurging, tenant.PurgeState)
	plan, err := tenantpurge.Classify(ctx, f.db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, f.db, plan, "acme", *tenant.PurgeEpoch, nil)
	require.NoError(t, err)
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
