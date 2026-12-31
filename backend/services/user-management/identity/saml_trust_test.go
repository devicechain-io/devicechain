// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// samlEnv is one SAML connection for acme, and its provider.
type samlEnv struct {
	*ssoEnv
	t   *testing.T
	ctx context.Context
	idp *SamlIdp
}

func newSamlEnv(t *testing.T) *samlEnv {
	t.Helper()
	e := &samlEnv{ssoEnv: newSsoEnv(t), t: t, ctx: context.Background(), idp: NewSamlIdp(t, "https://idp.example/entity")}
	e.m.SetSamlPreview(true)
	_, err := e.m.CreateSamlConnection(e.ctx, SamlConnectionInput{Token: "acme-saml", Name: "Acme", Tenant: "acme", Metadata: e.idp.Metadata()})
	require.NoError(t, err)
	return e
}

func (e *samlEnv) detail() *iam.SamlDetail {
	e.t.Helper()
	d, err := e.m.SamlConnection(e.ctx, "acme-saml")
	require.NoError(e.t, err)
	return d
}

func (e *samlEnv) revision() int64 { return e.detail().Settings.TrustRevision }

// states is every certificate's state by fingerprint.
func (e *samlEnv) states() map[string]iam.SamlCertificateState {
	out := map[string]iam.SamlCertificateState{}
	for _, c := range e.detail().Certificates {
		out[c.Fingerprint] = c.State
	}
	return out
}

func (e *samlEnv) trusted() []string {
	out := []string{}
	for _, c := range e.detail().Trusted() {
		out = append(out, c.Fingerprint)
	}
	return out
}

func (e *samlEnv) importAll() error {
	_, err := e.m.ImportSamlMetadata(e.ctx, "acme-saml", e.idp.Metadata())
	return err
}

func (e *samlEnv) confirm(c SamlCert) error {
	_, err := e.m.ConfirmSamlCertificate(e.ctx, "acme-saml", c.Fingerprint(), e.revision())
	return err
}

func (e *samlEnv) approve() {
	e.t.Helper()
	_, err := e.m.ApproveSamlEndpoint(e.ctx, "acme-saml", e.idp.SsoURL, e.revision())
	require.NoError(e.t, err)
}

func (e *samlEnv) retire(c SamlCert) {
	e.t.Helper()
	_, err := e.m.RetireSamlCertificate(e.ctx, "acme-saml", c.Fingerprint())
	require.NoError(e.t, err)
}

// An uploaded certificate is a proposal, on creation and on every later import. Only a person
// naming its fingerprint makes it trusted.
func TestAnUploadedSamlCertificateIsNotTrustedUntilAPersonConfirmsIt(t *testing.T) {
	e := newSamlEnv(t)
	first := e.idp.Certs[0]
	e.approve()
	require.Equal(t, iam.SamlCertificateStaged, e.states()[first.Fingerprint()])
	require.Empty(t, e.trusted())
	require.NoError(t, e.importAll())
	require.Empty(t, e.trusted(), "importing it twice is not a confirmation")

	for name, fp := range map[string]string{
		"empty": "", "short": first.Fingerprint()[:16], "another": strings.Repeat("0", 64),
	} {
		_, err := e.m.ConfirmSamlCertificate(e.ctx, "acme-saml", fp, e.revision())
		require.Error(t, err, name)
	}
	require.Empty(t, e.trusted())

	// As certificate tools print it.
	var colons []string
	for i := 0; i < 64; i += 2 {
		colons = append(colons, strings.ToUpper(first.Fingerprint()[i:i+2]))
	}
	d, err := e.m.ConfirmSamlCertificate(e.ctx, "acme-saml", strings.Join(colons, ":"), e.revision())
	require.NoError(t, err)
	require.Equal(t, "system", d.Certificates[0].ConfirmedBy)
	require.NotNil(t, d.Certificates[0].ConfirmedAt)
	require.Equal(t, []string{first.Fingerprint()}, e.trusted())
	require.ErrorIs(t, e.confirm(first), iam.ErrSamlNotStaged)
}

// A provider changes its key in three steps: both are published, both are trusted, the old one
// goes. What was retired does not come back, as itself or inside a new certificate.
func TestSamlKeysAreStagedOverlappedAndRetired(t *testing.T) {
	e := newSamlEnv(t)
	old := e.idp.Certs[0]
	e.approve()
	require.NoError(t, e.confirm(old))

	next := e.idp.AddCert(t)
	require.NoError(t, e.importAll())
	require.Equal(t, []string{old.Fingerprint()}, e.trusted(), "the new key waits, the old one goes on")
	require.NoError(t, e.confirm(next))
	require.ElementsMatch(t, []string{old.Fingerprint(), next.Fingerprint()}, e.trusted())

	// The provider stops naming the old key. Metadata alone withdraws nothing.
	both := e.idp.Certs
	e.idp.Certs = []SamlCert{next}
	require.NoError(t, e.importAll())
	require.ElementsMatch(t, []string{old.Fingerprint(), next.Fingerprint()}, e.trusted())
	e.retire(old)
	require.Equal(t, []string{next.Fingerprint()}, e.trusted())

	// The same certificate again: nothing changes, and it cannot be confirmed.
	e.idp.Certs = both
	before := e.revision()
	require.NoError(t, e.importAll())
	require.Equal(t, before, e.revision())
	require.Equal(t, iam.SamlCertificateRetired, e.states()[old.Fingerprint()])
	require.ErrorIs(t, e.confirm(old), iam.ErrSamlNotStaged)
	require.Equal(t, []string{next.Fingerprint()}, e.trusted())

	// A new certificate around the retired key: the whole document is refused, including the
	// harmless certificate beside it.
	harmless := NewSamlCert(t, nil)
	e.idp.Certs = []SamlCert{next, harmless, NewSamlCert(t, old.Key)}
	require.ErrorIs(t, e.importAll(), iam.ErrSamlRetiredKey)
	require.NotContains(t, e.states(), harmless.Fingerprint())
	require.Equal(t, before, e.revision())
}

// A certificate staged before its key was retired is judged again when it is confirmed.
func TestASamlCertificateStagedBeforeItsKeyWasRetiredCannotBeConfirmed(t *testing.T) {
	e := newSamlEnv(t)
	old := e.idp.Certs[0]
	renewed := NewSamlCert(t, old.Key)
	e.idp.Certs = append(e.idp.Certs, renewed)
	require.NoError(t, e.importAll())
	require.NoError(t, e.confirm(old))
	e.retire(old)
	require.ErrorIs(t, e.confirm(renewed), iam.ErrSamlRetiredKey)

	// In the other order it is a renewal: the key never stops being trusted.
	e = newSamlEnv(t)
	old = e.idp.Certs[0]
	renewed = NewSamlCert(t, old.Key)
	e.approve()
	require.NoError(t, e.confirm(old))
	e.idp.Certs = append(e.idp.Certs, renewed)
	require.NoError(t, e.importAll())
	require.NoError(t, e.confirm(renewed))
	e.retire(old)
	require.Equal(t, []string{renewed.Fingerprint()}, e.trusted())
	// And it can be renewed again, although an older certificate around it was retired.
	again := NewSamlCert(t, old.Key)
	e.idp.Certs = []SamlCert{renewed, again}
	require.NoError(t, e.importAll())
	require.NoError(t, e.confirm(again))
	// Once nothing trusted uses the key, it is gone for good.
	e.retire(renewed)
	e.retire(again)
	e.idp.Certs = []SamlCert{NewSamlCert(t, old.Key)}
	require.ErrorIs(t, e.importAll(), iam.ErrSamlRetiredKey)
}

// A confirmed certificate that ran out is still marked active. It must not hide that its key was
// withdrawn afterwards.
func TestAnExpiredSamlCertificateDoesNotBringItsRetiredKeyBack(t *testing.T) {
	e := newSamlEnv(t)
	old := e.idp.Certs[0]
	require.NoError(t, e.confirm(old))
	second := NewSamlCert(t, old.Key)
	e.idp.Certs = append(e.idp.Certs, second)
	require.NoError(t, e.importAll())
	require.NoError(t, e.confirm(second))
	third := NewSamlCert(t, old.Key)
	e.idp.Certs = append(e.idp.Certs, third)
	require.NoError(t, e.importAll())
	require.NoError(t, e.db().WithContext(core.WithSystemContext(e.ctx)).Model(&iam.SamlCertificate{}).
		Where("fingerprint = ?", old.Fingerprint()).Update("not_after", time.Now().Add(-time.Minute)).Error)
	e.retire(second)
	require.ErrorIs(t, e.confirm(third), iam.ErrSamlRetiredKey)
	e.idp.Certs = []SamlCert{NewSamlCert(t, old.Key)}
	require.ErrorIs(t, e.importAll(), iam.ErrSamlRetiredKey)
}

// What is audited is the change, not what the token names a moment later: here the connection is
// gone before the operation returns.
func TestASamlChangeIsAuditedAlthoughTheConnectionIsGoneAMomentLater(t *testing.T) {
	e := newSamlEnv(t)
	id := e.detail().Connection.ID
	fp := e.idp.Certs[0].Fingerprint()
	d, err := e.m.changeSaml(e.ctx, "acme-saml", "certificate retired: "+fp, func(uint) (*iam.SamlDetail, bool, error) {
		d, changed, err := e.m.iam.RetireSamlCertificate(e.ctx, id, fp, "op")
		require.NoError(t, err)
		require.NoError(t, e.m.iam.DeleteIdpConnection(e.ctx, e.m.secrets, &d.Connection))
		return d, changed, err
	})
	require.NoError(t, err)
	require.Equal(t, iam.SamlCertificateRetired, d.Certificates[0].State)
	rows := e.auditRows(t, rdb.AuditOpSamlTrustChanged)
	require.Equal(t, "acme-saml certificate retired: "+fp, rows[len(rows)-1].EntityLabel)
	require.Equal(t, "acme", rows[len(rows)-1].TenantId)
}

// What waits is what the latest document names, so nobody can confirm a leftover.
func TestSamlMetadataReplacesWhatWasWaiting(t *testing.T) {
	e := newSamlEnv(t)
	dropped := e.idp.Certs[0]
	e.idp.Certs = []SamlCert{NewSamlCert(t, nil)}
	require.NoError(t, e.importAll())
	require.NotContains(t, e.states(), dropped.Fingerprint())
	require.ErrorIs(t, e.confirm(dropped), iam.ErrSamlNotStaged)
}

// A decision is about the state the person saw. Anything that moved since refuses it.
func TestASamlDecisionOnAnEarlierRevisionIsRefused(t *testing.T) {
	e := newSamlEnv(t)
	first := e.idp.Certs[0]
	seen := e.revision()
	e.idp.AddCert(t)
	require.NoError(t, e.importAll())
	_, err := e.m.ConfirmSamlCertificate(e.ctx, "acme-saml", first.Fingerprint(), seen)
	require.ErrorIs(t, err, iam.ErrSamlStale)
	_, err = e.m.ApproveSamlEndpoint(e.ctx, "acme-saml", e.idp.SsoURL, seen)
	require.ErrorIs(t, err, iam.ErrSamlStale)
	require.NoError(t, e.confirm(first))

	for name, change := range map[string]func(){
		"approve": func() { e.approve() },
		"retire":  func() { e.retire(first) },
		"new address": func() {
			e.idp.SsoURL = "https://idp.example/elsewhere"
			require.NoError(t, e.importAll())
		},
	} {
		before := e.revision()
		change()
		require.Greater(t, e.revision(), before, name)
	}
}

// The sign-in address moves only when a person approves the one they saw, and until one is
// approved no certificate is trusted either.
func TestASamlSignInAddressIsUsedOnlyAfterApproval(t *testing.T) {
	e := newSamlEnv(t)
	require.NoError(t, e.confirm(e.idp.Certs[0]))
	require.Empty(t, e.trusted())
	require.Empty(t, e.detail().Settings.SsoURL)
	for _, wrong := range []string{"", "https://evil.example/sso", e.idp.SsoURL + "&x=1"} {
		_, err := e.m.ApproveSamlEndpoint(e.ctx, "acme-saml", wrong, e.revision())
		require.ErrorIs(t, err, iam.ErrSamlEndpoint, wrong)
	}
	e.approve()
	approved := e.idp.SsoURL
	require.Len(t, e.trusted(), 1)

	e.idp.SsoURL = "https://idp.example/moved"
	require.NoError(t, e.importAll())
	s := e.detail().Settings
	require.Equal(t, approved, s.SsoURL, "metadata moved the address without a person")
	require.Equal(t, e.idp.SsoURL, s.PendingSsoURL)
	// The provider takes it back: nothing waits any more.
	e.idp.SsoURL = approved
	require.NoError(t, e.importAll())
	require.Empty(t, e.detail().Settings.PendingSsoURL)
}

func TestASamlConnectionKeepsItsEntityID(t *testing.T) {
	e := newSamlEnv(t)
	before := e.detail()
	other := NewSamlIdp(t, "https://idp.example/entity/")
	_, err := e.m.ImportSamlMetadata(e.ctx, "acme-saml", other.Metadata())
	require.ErrorIs(t, err, iam.ErrSamlEntityID)
	after := e.detail()
	after.ReadAt = before.ReadAt
	require.Equal(t, before, after)
}

// A certificate counts only inside its validity: it cannot be confirmed outside it, and one
// that runs out stops being trusted without anybody acting.
func TestASamlCertificateOutsideItsValidityIsNotTrusted(t *testing.T) {
	e := newSamlEnv(t)
	now := time.Now()
	expired := newSamlCertBetween(t, nil, now.Add(-2*time.Hour), now.Add(-time.Hour))
	future := newSamlCertBetween(t, nil, now.Add(time.Hour), now.Add(2*time.Hour))
	current := e.idp.Certs[0]
	e.idp.Certs = []SamlCert{expired, future, current}
	require.NoError(t, e.importAll())
	require.ErrorIs(t, e.confirm(expired), iam.ErrSamlCertificateNotCurrent)
	require.ErrorIs(t, e.confirm(future), iam.ErrSamlCertificateNotCurrent)
	e.approve()
	require.NoError(t, e.confirm(current))
	d := e.detail()
	require.Len(t, d.Trusted(), 1)
	d.ReadAt = current.Cert.NotAfter.Add(time.Second)
	require.Empty(t, d.Trusted())
	d.ReadAt = current.Cert.NotBefore.Add(-time.Second)
	require.Empty(t, d.Trusted())
}

// The SAML operations do not reach an OpenID Connect connection, and what was changed, by whom
// and to which certificate is in the journal.
func TestSamlOperationsLeaveOidcConnectionsAloneAndAreAudited(t *testing.T) {
	e := newSamlEnv(t)
	fp := e.idp.Certs[0].Fingerprint()
	for name, call := range map[string]func() error{
		"read":    func() error { _, err := e.m.SamlConnection(e.ctx, "acme-idp"); return err },
		"unnamed": func() error { _, err := e.m.SamlConnection(e.ctx, ""); return err },
		"import":  func() error { _, err := e.m.ImportSamlMetadata(e.ctx, "acme-idp", e.idp.Metadata()); return err },
		"confirm": func() error { _, err := e.m.ConfirmSamlCertificate(e.ctx, "acme-idp", fp, 1); return err },
		"retire":  func() error { _, err := e.m.RetireSamlCertificate(e.ctx, "acme-idp", fp); return err },
	} {
		require.ErrorIs(t, call(), ErrIdpNotFound, name)
	}
	removed, err := e.m.DeleteSamlConnection(e.ctx, "acme-idp")
	require.NoError(t, err)
	require.False(t, removed)
	require.NotNil(t, e.reloadConn(t, "acme-idp"))

	require.NoError(t, e.confirm(e.idp.Certs[0]))
	e.approve()
	e.retire(e.idp.Certs[0])
	// Neither of these changes anything, so neither is in the journal.
	e.retire(e.idp.Certs[0])
	require.NoError(t, e.importAll())
	removed, err = e.m.DeleteSamlConnection(e.ctx, "acme-saml")
	require.NoError(t, err)
	require.True(t, removed)
	for _, left := range []any{&iam.SamlConnection{}, &iam.SamlCertificate{}} {
		var n int64
		require.NoError(t, e.db().WithContext(core.WithSystemContext(e.ctx)).Model(left).Count(&n).Error)
		require.Zero(t, n)
	}
	address := sha256.Sum256([]byte("https://idp.example/sso?app=1"))
	var labels []string
	for _, row := range e.auditRows(t, rdb.AuditOpSamlTrustChanged) {
		require.Equal(t, "acme", row.TenantId)
		labels = append(labels, row.EntityLabel)
	}
	require.Equal(t, []string{
		"acme-saml created", "acme-saml certificate confirmed: " + fp,
		"acme-saml sign-in address approved: https://idp.example/sso (SHA-256 of the full address " + hex.EncodeToString(address[:]) + ")",
		"acme-saml certificate retired: " + fp, "acme-saml deleted",
	}, labels)
}

// A sign-in is checked against at most ten certificates, so an eleventh is not trusted: it would
// lock everybody out of a connection that still looks usable. Each document alone is within the limit.
func TestASamlConnectionTrustsAtMostTenCertificates(t *testing.T) {
	e := newSamlEnv(t)
	first := e.idp.Certs[0]
	for len(e.idp.Certs) < iam.MaxSamlCertificates {
		e.idp.Certs = append(e.idp.Certs, NewSamlCert(t, first.Key))
	}
	require.NoError(t, e.importAll())
	for _, c := range e.idp.Certs {
		require.NoError(t, e.confirm(c))
	}
	e.approve()
	next := NewSamlCert(t, nil)
	e.idp.Certs = []SamlCert{next}
	require.NoError(t, e.importAll())
	require.ErrorIs(t, e.confirm(next), iam.ErrSamlCertificateLimit)
	// One outside its validity can be back inside it, or be read by a clock that differs.
	require.NoError(t, e.sysDB().Model(&iam.SamlCertificate{}).Where("fingerprint = ?", first.Fingerprint()).Update("not_after", time.Now().Add(-time.Minute)).Error)
	require.ErrorIs(t, e.confirm(next), iam.ErrSamlCertificateLimit)
	require.Len(t, e.trusted(), iam.MaxSamlCertificates-1)
	e.retire(first)
	require.NoError(t, e.confirm(next))
	require.Len(t, e.trusted(), iam.MaxSamlCertificates)
}
