// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/providerdb"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// Provider fixtures already have the ordinary IAM tables.
func migrateProviderTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, migration := range providerdb.Migrations[len(schema.Migrations):] {
		require.NoError(t, migration.Migrate(db.WithContext(core.WithSystemContext(t.Context()))))
	}
}

func realmFixture(t *testing.T) (ProviderOperator, *Manager, string) {
	t.Helper()
	db := keysTestDB(t)
	migrateProviderTables(t, db)
	m, store := keysTestManager(t, db, rootKeyConfig(t))
	p := ProviderOperator{DB: db.WithContext(core.WithSystemContext(t.Context())), Store: store, Issuer: "https://login.example.org", Client: "fleet", Callback: "https://fleet.example.org/auth/callback/builtin", First: "admin@example.org", Binding: "plan", Cluster: "cluster", Fingerprint: "fingerprint", Operator: "operator"}
	var err error
	m.credentials, err = credential.NewChecker(credentialtest.NewStore(), map[credential.Kind]credential.Policy{credential.KindIdentity: CredentialPolicies[credential.KindIdentity], credential.KindTotp: CredentialPolicies[credential.KindTotp]})
	require.NoError(t, err)
	m.refreshKV = &stubRefreshKV{}
	m.issuerName, m.issuerUrl = p.Issuer, p.Issuer
	require.Error(t, m.RegisterProviderEnrollment(http.NewServeMux()))
	m.providerOnly = true
	require.NoError(t, m.RegisterProviderEnrollment(http.NewServeMux()))
	return p, m, rand.Text()
}

func TestProviderBeginEnrollmentComparesOnceForEveryAccountState(t *testing.T) {
	testProviderEnrollmentCompares(t, false)
}

func TestProviderConfirmEnrollmentComparesOnceForEveryAccountState(t *testing.T) {
	testProviderEnrollmentCompares(t, true)
}

func testProviderEnrollmentCompares(t *testing.T, confirm bool) {
	t.Helper()
	p, m, temp := realmFixture(t)
	ctx := t.Context()
	require.NoError(t, p.Seed(ctx, "seed", temp, false))
	known, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	storedCost, err := bcrypt.Cost([]byte(known.PasswordHash))
	require.NoError(t, err)
	const disabled = "disabled@example.org"
	const passwordless = "passwordless@example.org"
	const enabled = "enabled@example.org"
	require.NoError(t, m.iam.CreateIdentity(ctx, &iam.Identity{Email: disabled, PasswordHash: known.PasswordHash}))
	require.NoError(t, m.iam.CreateIdentity(ctx, &iam.Identity{Email: enabled, PasswordHash: known.PasswordHash, Enabled: true}))
	require.NoError(t, p.Account(ctx, "create-passwordless", "create", passwordless, "", rand.Text(), ""))
	require.NoError(t, p.DB.Model(&iam.Identity{}).Where("email = ?", passwordless).Update("password_hash", "").Error)

	const expired = "expired@example.org"
	require.NoError(t, p.Account(ctx, "create-expired", "create", expired, "", rand.Text(), ""))
	expiredId, err := m.iam.IdentityByEmail(ctx, expired)
	require.NoError(t, err)
	require.NoError(t, p.DB.Model(&providerEnrollment{}).Where("identity_id = ?", expiredId.ID).Update("expires_at", time.Now().Add(-time.Hour)).Error)

	attempts := credentialtest.NewStore()
	start := time.Now()
	var hashes []string
	m.credentials, err = credential.NewChecker(attempts, map[credential.Kind]credential.Policy{
		credential.KindIdentity: CredentialPolicies[credential.KindIdentity],
		credential.KindTotp:     CredentialPolicies[credential.KindTotp],
	}, credential.WithCompareObserver(func(hash []byte) { hashes = append(hashes, string(hash)) }),
		// The throttle's first delay is one second: on a standing clock it cannot run out
		// between the attempt that starts it and the one that must be refused by it.
		credential.WithClock(func() time.Time { return start }))
	require.NoError(t, err)
	mux := http.NewServeMux()
	require.NoError(t, m.RegisterProviderEnrollment(mux))
	var dummy string
	for _, tc := range []struct {
		email     string
		charged   bool
		throttled bool
		repeat    bool
	}{
		{p.First, true, false, false},
		{"unknown@example.org", false, false, false},
		{disabled, false, false, false},
		{enabled, false, false, false},
		{passwordless, true, false, false},
		{expired, false, false, false},
		// The password policy allows five attempts before it delays: these use up the rest, and the
		// next one is refused by the throttle without a compare of its own.
		{p.First, false, false, true},
		{p.First, false, false, true},
		{p.First, false, false, true},
		{p.First, false, false, true},
		{p.First, false, true, false},
	} {
		t.Run(tc.email, func(t *testing.T) {
			hashes = nil
			before := len(attempts.Ops())
			form := map[string]string{"email": tc.email, "temporary": "incorrect-temporary-password"}
			if confirm {
				form["password"], form["code"] = "new-permanent-password", "123456"
			}
			body, err := json.Marshal(form)
			require.NoError(t, err)
			r := httptest.NewRequest(http.MethodPost, "https://login.example.org/provider/enroll", strings.NewReader(string(body)))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Empty(t, w.Body.String())
			// Attempts counted against the throttle are not asserted one by one; the compare count below is.
			if !tc.throttled && !tc.repeat {
				if tc.charged {
					require.Equal(t, []string{"get:not-found", "create:ok"}, attempts.Ops()[before:])
				} else {
					require.Empty(t, attempts.Ops()[before:])
				}
			}
			require.Len(t, hashes, 1)
			cost, err := bcrypt.Cost([]byte(hashes[0]))
			require.NoError(t, err)
			require.Equal(t, storedCost, cost)
			if tc.email == p.First && !tc.throttled {
				require.Equal(t, known.PasswordHash, hashes[0])
			} else {
				require.NotEqual(t, known.PasswordHash, hashes[0])
				if dummy == "" {
					dummy = hashes[0]
				}
				require.Equal(t, dummy, hashes[0])
			}
		})
	}
}

func TestProviderEnrollmentStorageFailure(t *testing.T) {
	t.Run("begin", func(t *testing.T) { testProviderEnrollmentStorageFailure(t, false) })
	t.Run("confirm", func(t *testing.T) { testProviderEnrollmentStorageFailure(t, true) })
}

func testProviderEnrollmentStorageFailure(t *testing.T, confirm bool) {
	t.Helper()
	p, m, temp := realmFixture(t)
	require.NoError(t, p.Seed(t.Context(), "run", temp, false))
	if confirm {
		_, err := m.providerEnroll(t.Context(), p.First, temp, "", "")
		require.NoError(t, err)
	}
	attempts := credentialtest.NewStore()
	var compares int
	var err error
	m.credentials, err = credential.NewChecker(attempts, map[credential.Kind]credential.Policy{
		credential.KindIdentity: CredentialPolicies[credential.KindIdentity],
		credential.KindTotp:     CredentialPolicies[credential.KindTotp],
	}, credential.WithCompareObserver(func([]byte) { compares++ }))
	require.NoError(t, err)
	mux := http.NewServeMux()
	require.NoError(t, m.RegisterProviderEnrollment(mux))
	post := func(t *testing.T, email, temporary string, status, wantCompares int) {
		t.Helper()
		form := map[string]string{"email": email, "temporary": temporary}
		if confirm {
			form["password"], form["code"] = "new-permanent-password", "123456"
		}
		body, err := json.Marshal(form)
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPost, "https://login.example.org/provider/enroll", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		compares = 0
		mux.ServeHTTP(w, r)
		require.Equal(t, status, w.Code)
		require.Empty(t, w.Body.String())
		require.Equal(t, wantCompares, compares)
	}
	post(t, "missing@example.org", temp, http.StatusForbidden, 1)
	post(t, p.First, rand.Text(), http.StatusForbidden, 1)
	var fails func(tx *gorm.DB) bool
	require.NoError(t, p.DB.Callback().Query().Before("gorm:query").Register("test:storage", func(tx *gorm.DB) {
		if fails(tx) {
			tx.AddError(errors.New("private database diagnostic"))
		}
	}))
	// Whatever fails, an address that exists and one that does not get the same answer.
	for name, c := range map[string]struct {
		fails    func(tx *gorm.DB) bool
		status   int
		compares int
	}{
		"identity lookup": {func(*gorm.DB) bool { return true }, http.StatusServiceUnavailable, 0},
		"identity lock": {func(tx *gorm.DB) bool {
			_, locking := tx.Statement.Clauses["FOR"]
			return locking
		}, http.StatusForbidden, 1},
		"pending enrollment": {func(tx *gorm.DB) bool {
			_, pending := tx.Statement.Dest.(*providerEnrollment)
			return pending
		}, http.StatusForbidden, 1},
	} {
		t.Run(name, func(t *testing.T) {
			reached := false
			fails = func(tx *gorm.DB) bool { reached = c.fails(tx) || reached; return c.fails(tx) }
			post(t, p.First, temp, c.status, c.compares)
			require.True(t, reached)
			post(t, "missing@example.org", temp, c.status, c.compares)
		})
	}
	// The attempt store fails before it can say whether the password matches.
	fails = func(*gorm.DB) bool { return false }
	t.Run("attempt store", func(t *testing.T) {
		attempts.Fail = errors.New("attempt store unavailable")
		defer func() { attempts.Fail = nil }()
		post(t, p.First, temp, http.StatusForbidden, 1)
		post(t, "missing@example.org", temp, http.StatusForbidden, 1)
	})
	t.Run("one compare per budget unit", func(t *testing.T) {
		password, code := "", ""
		if confirm {
			password, code = "new-permanent-password", "123456"
		}
		for _, unavailable := range []error{nil, errors.New("attempt store unavailable")} {
			attempts.Fail = unavailable
			for _, email := range []string{p.First, "missing@example.org"} {
				ctx := credential.WithRequestBudget(t.Context(), 1)
				compares = 0
				for range 3 {
					_, err := m.providerEnroll(ctx, email, strings.Repeat("x", 24), password, code)
					require.ErrorIs(t, err, errRealm)
				}
				require.Equal(t, 1, compares)
			}
		}
		attempts.Fail = nil
	})
	// Once the password has matched, the caller is told of a failure.
	fails = func(tx *gorm.DB) bool {
		return tx.Statement.Schema != nil && strings.Contains(tx.Statement.Schema.Table, "mfa")
	}
	post(t, p.First, temp, http.StatusServiceUnavailable, 1)
}

func TestProviderSeedAndRefusals(t *testing.T) {
	ctx := t.Context()
	p, m, temp := realmFixture(t)
	require.Error(t, p.Seed(ctx, "run", "", false))
	var n int64
	require.NoError(t, p.DB.Model(&iam.OAuthClient{}).Count(&n).Error)
	require.Zero(t, n)
	require.Empty(t, storedSigningKeys(t, p.DB))
	require.NoError(t, p.Seed(ctx, "run", temp, false))
	require.ErrorIs(t, p.Seed(ctx, "run", rand.Text(), false), ErrProviderLive)
	require.NoError(t, p.Seed(ctx, "run", temp, true))
	require.Error(t, p.Seed(ctx, "other", temp, true))
	id, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.False(t, id.Enabled)
	require.Empty(t, id.Memberships)
	require.Empty(t, id.SystemRoles)
	require.Error(t, p.Resolve(ctx, p.First, true, true, func(string) error { t.Fatal("temporary user granted"); return nil }))
	p.Operator = ""
	require.Error(t, p.Resolve(ctx, p.First, true, true, nil))
	p.Operator = "operator"
	p.Callback += "/wrong"
	require.Error(t, p.Seed(ctx, "run", temp, true))
	p.Callback = "https://fleet.example.org/auth/callback/builtin"
	require.NoError(t, m.iam.CreateOAuthClient(ctx, &iam.OAuthClient{ClientId: "extra"}))
	require.Error(t, p.Seed(ctx, "run", temp, true))
}

func enrollProvider(t *testing.T, p ProviderOperator, m *Manager, temp string) string {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, p.Seed(ctx, "run", temp, false))
	before, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	first, err := m.providerEnroll(ctx, p.First, temp, "", "")
	require.NoError(t, err)
	seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(first.Seed)
	require.NoError(t, err)
	code := credential.GenerateTOTP(seed, time.Now())
	_, err = m.providerEnroll(ctx, p.First, temp, temp, code)
	require.Error(t, err)
	id, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.False(t, id.Enabled)
	res, err := m.providerEnroll(ctx, p.First, temp, rand.Text(), code)
	require.NoError(t, err)
	require.Len(t, res.Recovery, MfaRecoveryCodeCount)
	_, err = m.providerEnroll(ctx, p.First, temp, "", "")
	require.Error(t, err)
	var inc string
	require.NoError(t, p.Resolve(ctx, p.First, true, true, func(s string) error { inc = s; return nil }))
	require.NotEqual(t, identityIncarnation(before.SessionEpoch), inc)
	return inc
}

func TestProviderRecoveryAndSession(t *testing.T) {
	p, m, temp := realmFixture(t)
	inc := enrollProvider(t, p, m, temp)
	ctx := t.Context()
	id, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	sid, err := m.startSession(p.First, id.SessionEpoch, auth.AmrPasswordOTP())
	require.NoError(t, err)
	standing := func() bool {
		rows, err := m.IdentitySessionStanding(ctx, []IdentitySession{{Principal: p.First, Sid: string(sid)}})
		require.NoError(t, err)
		return rows[0].Qualifies
	}
	require.True(t, standing())
	require.NoError(t, p.Account(ctx, "session", "revoke-session", p.First, inc, "", string(sid)))
	require.False(t, standing())
	_, err = m.loadSession(sid, p.First)
	require.ErrorIs(t, err, errSessionEnded)
	require.NoError(t, p.Account(ctx, "reset", "recover", p.First, inc, rand.Text(), ""))
	require.Error(t, p.Account(ctx, "reset", "recover", p.First, inc, rand.Text(), ""))
	id, err = m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.False(t, id.Enabled)
	require.NotEqual(t, inc, identityIncarnation(id.SessionEpoch))
	factor, err := m.iam.ActiveMfaFactorFor(ctx, id.ID)
	require.ErrorIs(t, err, iam.ErrMfaFactorNotFound)
	require.Nil(t, factor)
}

func TestRestoreMustOpenSealedSigner(t *testing.T) {
	p, _, temp := realmFixture(t)
	ctx := t.Context()
	require.NoError(t, p.Seed(ctx, "run", temp, false))
	wrong := make([]byte, 32)
	rand.Read(wrong)
	kp, err := secrets.NewInstanceKeyProvider(wrong)
	require.NoError(t, err)
	p.Store = secrets.NewStore(p.DB, kp)
	p.Cluster = "fresh"
	require.Error(t, p.Restore(ctx, "restore", func() error { return nil }))
}

func TestInterruptedProviderEnrollment(t *testing.T) {
	p, m, temp := realmFixture(t)
	ctx := t.Context()
	require.NoError(t, p.Seed(ctx, "run", temp, false))
	const email = "second@example.org"
	oneTime := rand.Text()
	require.NoError(t, p.Account(ctx, "second", "create", email, "", oneTime, ""))
	require.Error(t, p.Account(ctx, "second", "create", email, "", rand.Text(), ""))
	first, err := m.providerEnroll(ctx, email, oneTime, "", "")
	require.NoError(t, err)
	seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(first.Seed)
	require.NoError(t, err)
	// Interrupt the last write, after the password, active factor and enabled
	// bit were set. None of them should survive a failed confirmation.
	require.NoError(t, p.DB.Exec("CREATE TRIGGER stop BEFORE DELETE ON provider_enrollments BEGIN SELECT RAISE(ABORT,'interrupted'); END").Error)
	mux := http.NewServeMux()
	require.NoError(t, m.RegisterProviderEnrollment(mux))
	confirm := func() *httptest.ResponseRecorder {
		body := strings.NewReader(fmt.Sprintf(
			"{\"email\":%q,\"temporary\":%q,\"password\":%q,\"code\":%q}",
			email, oneTime, rand.Text(), credential.GenerateTOTP(seed, time.Now())))
		r := httptest.NewRequest(http.MethodPost, "https://login.example.org/provider/enroll", body)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	failed := confirm()
	require.Equal(t, http.StatusServiceUnavailable, failed.Code)
	require.Empty(t, failed.Body.String())
	id, err := m.iam.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	require.False(t, id.Enabled)
	_, err = m.iam.ActiveMfaFactorFor(ctx, id.ID)
	require.ErrorIs(t, err, iam.ErrMfaFactorNotFound)
	require.NoError(t, p.DB.Exec("DROP TRIGGER stop").Error)
	require.Equal(t, http.StatusOK, confirm().Code)
	require.Error(t, p.Resolve(ctx, email, true, true, func(string) error { return nil }))
}

func TestProviderExpiredEnrollment(t *testing.T) {
	p, m, temp := realmFixture(t)
	ctx := t.Context()
	require.NoError(t, p.Seed(ctx, "run", temp, false))
	require.NoError(t, p.DB.Model(&providerEnrollment{}).Where("identity_id > 0").Update("expires_at", time.Now().Add(-time.Minute)).Error)
	_, err := m.providerEnroll(ctx, p.First, temp, "", "")
	require.Error(t, err)
	id, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.False(t, id.Enabled)
	inc := identityIncarnation(id.SessionEpoch)
	next := rand.Text()
	require.NoError(t, p.Account(ctx, "next", "reset", p.First, inc, next, ""))
	_, err = m.providerEnroll(ctx, p.First, temp, "", "")
	require.Error(t, err)
	_, err = m.providerEnroll(ctx, p.First, next, "", "")
	require.NoError(t, err)
}

func TestProviderDisableAndRevokeAll(t *testing.T) {
	p, m, temp := realmFixture(t)
	current := enrollProvider(t, p, m, temp)
	ctx := t.Context()
	require.NoError(t, p.Account(ctx, "end", "revoke-all", p.First, current, "", ""))
	id, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	next := identityIncarnation(id.SessionEpoch)
	require.NotEqual(t, current, next)
	require.True(t, id.Enabled)
	require.Error(t, p.Account(ctx, "stale", "disable", p.First, current, "", ""))
	require.NoError(t, p.Account(ctx, "disable", "disable", p.First, next, "", ""))
	id, err = m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.NotEqual(t, next, identityIncarnation(id.SessionEpoch))
	require.False(t, id.Enabled)
}

func TestPreparedProviderRestore(t *testing.T) {
	p, m, temporary := realmFixture(t)
	ctx := t.Context()
	require.NoError(t, p.Seed(ctx, "seed", temporary, false))
	before := storedSigningKeys(t, p.DB)
	p.Cluster = "replacement"
	refuse := func() error { return errRealm }
	require.Error(t, p.Restore(ctx, "restore", refuse))
	require.Equal(t, before, storedSigningKeys(t, p.DB))
	require.NoError(t, p.Restore(ctx, "restore", func() error { return nil }))
	require.Error(t, p.Restore(ctx, "restore", refuse), "replay must validate Fleet too")
	var inc string
	require.NoError(t, p.Resolve(ctx, p.First, false, false, func(s string) error { inc = s; return nil }))
	fresh := rand.Text()
	require.NoError(t, p.Account(ctx, "recover", "recover", p.First, inc, fresh, ""))
	begin, err := m.providerEnroll(ctx, p.First, fresh, "", "")
	require.NoError(t, err)
	seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(begin.Seed)
	require.NoError(t, err)
	_, err = m.providerEnroll(ctx, p.First, fresh, rand.Text(), credential.GenerateTOTP(seed, time.Now()))
	require.NoError(t, err)
	require.NoError(t, p.Resolve(ctx, p.First, true, true, func(string) error { return nil }))
}

func TestProviderRestore(t *testing.T) {
	p, m, temp := realmFixture(t)
	inc := enrollProvider(t, p, m, temp)
	ctx := t.Context()
	before := storedSigningKeys(t, p.DB)
	require.Error(t, p.Restore(ctx, "restore", func() error { return nil }))
	p.Cluster = "fresh"
	wrong := p
	key := make([]byte, 32)
	rand.Read(key)
	kp, err := secrets.NewInstanceKeyProvider(key)
	require.NoError(t, err)
	wrong.Store = secrets.NewStore(p.DB, kp)
	require.Error(t, wrong.Restore(ctx, "restore", func() error { return nil }))
	require.NoError(t, p.Restore(ctx, "restore", func() error { return nil }))
	require.NoError(t, p.Restore(ctx, "restore", func() error { return nil }))
	after := storedSigningKeys(t, p.DB)
	require.Len(t, after, 1)
	require.NotEqual(t, before[0].PublicKeyPem, after[0].PublicKeyPem)
	require.NoError(t, p.Resolve(ctx, p.First, true, true, func(s string) error { require.NotEqual(t, inc, s); return nil }))
}

func TestIndependentProviderCredentials(t *testing.T) {
	p, m, temp := realmFixture(t)
	ctx := t.Context()
	require.NoError(t, p.Seed(ctx, "run", temp, false))
	set, err := m.loadSigningKeysLocked(ctx)
	require.NoError(t, err)
	managed, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	p.ManagedKids = []string{auth.Thumbprint(&managed.PublicKey)}
	require.NoError(t, p.Seed(ctx, "run", temp, true))
	p.ManagedKids = []string{auth.Thumbprint(&set.active.PublicKey)}
	require.Error(t, p.Seed(ctx, "run", temp, true))
	for _, sameIssuer := range []bool{false, true} {
		issuer := "https://managed.example.org"
		if sameIssuer {
			issuer = p.Issuer
		}
		a, err := auth.NewIssuer(set.active, p.Issuer, time.Minute, time.Hour).IssueIdentity(p.First, "epoch", "sid", nil, nil, "jti")
		require.NoError(t, err)
		b, err := auth.NewIssuer(managed, issuer, time.Minute, time.Hour).IssueIdentity(p.First, "epoch", "sid", nil, nil, "jti")
		require.NoError(t, err)
		validator := func(keys []*rsa.PublicKey) *auth.Validator {
			raw, err := auth.BuildJWKS(keys)
			require.NoError(t, err)
			trust, err := auth.ParseJWKS(raw)
			require.NoError(t, err)
			byID := make(map[string]*rsa.PublicKey)
			for _, jwk := range trust.Keys {
				pub, err := jwk.PublicKey()
				require.NoError(t, err)
				byID[jwk.Kid] = pub
			}
			return auth.NewValidatorFromKeys(byID)
		}
		providerValidator := validator(set.publicKeys)
		managedValidator := validator([]*rsa.PublicKey{&managed.PublicKey})
		_, err = providerValidator.ValidateIdentity(a.Token)
		require.NoError(t, err)
		_, err = managedValidator.ValidateIdentity(b.Token)
		require.NoError(t, err)
		_, err = providerValidator.ValidateIdentity(b.Token)
		require.Error(t, err)
		_, err = managedValidator.ValidateIdentity(a.Token)
		require.Error(t, err)
	}
}

func TestProviderSeedLeaseRollback(t *testing.T) {
	p, _, temp := realmFixture(t)
	lost := errors.New("lease lost")
	p.BeforeCommit = func(context.Context) error { return lost }
	require.ErrorIs(t, p.Seed(t.Context(), "run", temp, false), lost)
	p.BeforeCommit = nil
	require.NoError(t, p.Seed(t.Context(), "run", temp, false))
}

func TestProviderResumeEnrollment(t *testing.T) {
	p, _, temp := realmFixture(t)
	ctx := t.Context()
	require.NoError(t, p.Seed(ctx, "run", temp, false))
	require.ErrorIs(t, p.Seed(ctx, "run", rand.Text(), true), ErrProviderEnrollment)
	require.NoError(t, p.Seed(ctx, "run", temp, true))
	require.NoError(t, p.DB.Exec("UPDATE provider_enrollments SET expires_at = ?", time.Now().Add(-time.Hour)).Error)
	require.ErrorIs(t, p.Seed(ctx, "run", temp, true), ErrProviderEnrollment)
	var inc string
	require.NoError(t, p.Resolve(ctx, p.First, false, false, func(s string) error { inc = s; return nil }))
	next := rand.Text()
	require.NoError(t, p.Account(ctx, "recovery", "recover", p.First, inc, next, ""))
	require.NoError(t, p.Seed(ctx, "run", next, true))
	// An enabled account is already in use. The password still matching, with its
	// enrollment row left behind, does not make it resumable.
	require.NoError(t, p.DB.Model(&iam.Identity{}).Where("email = ?", p.First).Update("enabled", true).Error)
	require.ErrorIs(t, p.Seed(ctx, "run", next, true), ErrProviderEnrollment)
}
