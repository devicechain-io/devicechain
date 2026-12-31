// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MaxSamlCertificates is how many certificates one metadata document may name, and how many a
// connection may trust. A sign-in that would have to be checked against more is refused.
const MaxSamlCertificates = 10

var (
	// ErrSamlEntityID refuses metadata of another provider.
	ErrSamlEntityID = errors.New("the metadata names another entity ID than this connection; another provider needs a new connection")
	// ErrSamlRetiredKey refuses a certificate around a signing key that was retired.
	ErrSamlRetiredKey = errors.New("the certificate uses a signing key that was retired on this connection")
	// ErrSamlNotStaged refuses confirming a certificate that is not waiting for it.
	ErrSamlNotStaged = errors.New("no certificate with this fingerprint is waiting to be confirmed")
	// ErrSamlCertificateNotCurrent refuses confirming a certificate outside its validity.
	ErrSamlCertificateNotCurrent = errors.New("the certificate is expired or not valid yet")
	// ErrSamlCertificateLimit refuses trusting more certificates than a sign-in is checked against.
	ErrSamlCertificateLimit = fmt.Errorf("the connection has %d confirmed certificates already; retire one that is no longer used first", MaxSamlCertificates)
	// ErrSamlNoSuchCertificate refuses retiring a certificate the connection does not have.
	ErrSamlNoSuchCertificate = rdb.NewNotFound("the connection has no certificate with this fingerprint")
	// ErrSamlEndpoint refuses approving an address other than the proposed one.
	ErrSamlEndpoint = errors.New("this is not the sign-in address waiting to be approved")
	// ErrSamlReplayed refuses an assertion that was used before, or whose time has passed.
	ErrSamlReplayed = errors.New("the assertion was used before")
	// ErrSamlStale refuses a decision made about a state that has changed since.
	ErrSamlStale = rdb.NewStaleWriteError("SAML connection")
)

// samlTrust is one connection's SAML state, read under the connection's lock.
type samlTrust struct {
	settings SamlConnection
	certs    []SamlCertificate
	now      time.Time
}

func (t *samlTrust) byFingerprint(fingerprint string) *SamlCertificate {
	for i := range t.certs {
		if t.certs[i].Fingerprint == fingerprint {
			return &t.certs[i]
		}
	}
	return nil
}

// currentAt is whether t is inside the certificate's validity.
func (c *SamlCertificate) currentAt(t time.Time) bool {
	return !t.Before(c.NotBefore) && !t.After(c.NotAfter)
}

func (t *samlTrust) keyRetired(digest string) bool { return samlKeyRetired(t.certs, digest, t.now) }

// KeyStands is whether a sign-in that a signing key vouched for may go on at ReadAt: the
// connection knows the key, and it was not withdrawn. No operation deletes the row of a
// certificate that was ever confirmed, so a key without one is a state nobody made on purpose, and
// it ends the sign-in too.
func (d *SamlDetail) KeyStands(digest string) bool {
	known := slices.ContainsFunc(d.Certificates, func(c SamlCertificate) bool { return c.KeyDigest == digest })
	return known && !samlKeyRetired(d.Certificates, digest, d.ReadAt)
}

// samlKeyRetired is whether a key was withdrawn and nothing trusted still uses it. A provider that
// renews its certificate around the same key keeps it: its new certificate is confirmed before
// the old one is retired. A confirmed certificate that ran out is not trusted, so it does not
// keep its key either.
func samlKeyRetired(certs []SamlCertificate, digest string, at time.Time) bool {
	retired := false
	for _, c := range certs {
		if c.KeyDigest != digest {
			continue
		}
		if c.State == SamlCertificateActive && c.currentAt(at) {
			return false
		}
		retired = retired || c.State == SamlCertificateRetired
	}
	return retired
}

// changeSamlTrust runs one decision about a connection's trust. The connection row is locked
// first, so two decisions, a decision and an import, or a decision and a deletion are judged
// one after the other. adds is whether the change proposes or trusts something: a tenant whose
// deletion has begun gets neither, while withdrawing goes on working. fn answers whether it
// changed anything; if so the revision moves, and with it the ground under every decision made
// on the earlier one.
//
// The locks are taken in the order connection, tenant, certificates, settings. The last two are
// what a tenant's erasure deletes, in its order, and it takes neither of the first two.
//
// It returns the connection as this transaction leaves it and whether anything changed, so that
// what is reported and audited is this change and not what somebody did to the token after it.
func (s *Store) changeSamlTrust(ctx context.Context, connectionID uint, adds bool, fn func(tx *gorm.DB, conn *IdpConnection, t *samlTrust) (bool, error)) (d *SamlDetail, changed bool, err error) {
	err = s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		conn, err := lockConnection(tx, connectionID, "NO KEY UPDATE")
		if err != nil {
			return err
		}
		if conn.Protocol != IdpProtocolSaml {
			return gorm.ErrRecordNotFound
		}
		var t samlTrust
		if adds {
			// Which tenant it is never changes, so this read needs no lock.
			if err := tx.First(&t.settings, "connection_id = ?", connectionID).Error; err != nil {
				return err
			}
			id, err := holdLiveTenant(tx, t.settings.TenantId)
			if err != nil {
				return err
			}
			if id != t.settings.TenantIncarnation {
				return fmt.Errorf("%w: %q", ErrUnknownTenant, t.settings.TenantId)
			}
		}
		forUpdate := clause.Locking{Strength: "UPDATE"}
		if err := tx.Clauses(forUpdate).Where("connection_id = ?", connectionID).Order("id").Find(&t.certs).Error; err != nil {
			return err
		}
		t.settings = SamlConnection{}
		if err := tx.Clauses(forUpdate).First(&t.settings, "connection_id = ?", connectionID).Error; err != nil {
			return err
		}
		if t.now, err = rdb.WallNow(tx, time.Now); err != nil {
			return err
		}
		if changed, err = fn(tx, conn, &t); err != nil {
			return err
		}
		if changed {
			if err := oneRow(tx.Model(&t.settings).Update("trust_revision", gorm.Expr("trust_revision + 1"))); err != nil {
				return err
			}
		}
		d, err = readSamlDetail(tx, connectionID, t.now)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return d, changed, nil
}

// oneRow refuses a write that met another number of rows than the one it was judged on.
func oneRow(res *gorm.DB) error {
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func readSamlDetail(tx *gorm.DB, connectionID uint, now time.Time) (*SamlDetail, error) {
	d := &SamlDetail{ReadAt: now}
	if err := tx.First(&d.Connection, connectionID).Error; err != nil {
		return nil, err
	}
	return d, d.readTrust(tx)
}

// readTrust fills in what hangs off d.Connection.
func (d *SamlDetail) readTrust(tx *gorm.DB) error {
	var settings []SamlConnection
	if err := tx.Where("connection_id = ?", d.Connection.ID).Find(&settings).Error; err != nil {
		return err
	}
	if len(settings) > 0 {
		d.Settings = &settings[0]
	}
	return tx.Where("connection_id = ?", d.Connection.ID).Order("id").Find(&d.Certificates).Error
}

// ProposeSamlTrust records what metadata says, as a proposal. What waits for a decision becomes
// exactly what the document names; what is trusted does not change, in either direction: a
// certificate the document no longer names stays trusted until it is retired.
func (s *Store) ProposeSamlTrust(ctx context.Context, connectionID uint, p SamlProposal, by string) (*SamlDetail, bool, error) {
	return s.changeSamlTrust(ctx, connectionID, true, func(tx *gorm.DB, conn *IdpConnection, t *samlTrust) (bool, error) {
		if conn.Issuer != p.EntityID {
			return false, ErrSamlEntityID
		}
		return proposeSamlTrust(tx, t, p, by)
	})
}

func proposeSamlTrust(tx *gorm.DB, t *samlTrust, p SamlProposal, by string) (bool, error) {
	changed := false
	named := map[string]bool{}
	for _, c := range p.Certificates {
		named[c.Fingerprint] = true
		if t.byFingerprint(c.Fingerprint) != nil {
			continue
		}
		if t.keyRetired(c.KeyDigest) {
			return false, fmt.Errorf("%w (fingerprint %s)", ErrSamlRetiredKey, c.Fingerprint)
		}
		row := SamlCertificate{
			ConnectionID: t.settings.ConnectionID, TenantId: t.settings.TenantId,
			Fingerprint: c.Fingerprint, KeyDigest: c.KeyDigest, Certificate: c.Certificate,
			NotBefore: c.NotBefore, NotAfter: c.NotAfter,
			State: SamlCertificateStaged, StagedAt: t.now, StagedBy: by,
		}
		if err := tx.Create(&row).Error; err != nil {
			return false, err
		}
		changed = true
	}
	for _, c := range t.certs {
		if c.State == SamlCertificateStaged && !named[c.Fingerprint] {
			if err := oneRow(tx.Delete(&c)); err != nil {
				return false, err
			}
			changed = true
		}
	}
	pending := p.SsoURL
	if pending == t.settings.SsoURL {
		pending = ""
	}
	if pending != t.settings.PendingSsoURL {
		changed = true
		if err := oneRow(tx.Model(&t.settings).Update("pending_sso_url", pending)); err != nil {
			return false, err
		}
	}
	return changed, nil
}

// ConfirmSamlCertificate makes a staged certificate trusted, on the word of the person who
// compared its fingerprint. revision is the one they were looking at.
func (s *Store) ConfirmSamlCertificate(ctx context.Context, connectionID uint, fingerprint string, revision int64, by string) (*SamlDetail, bool, error) {
	return s.changeSamlTrust(ctx, connectionID, true, func(tx *gorm.DB, _ *IdpConnection, t *samlTrust) (bool, error) {
		if t.settings.TrustRevision != revision {
			return false, ErrSamlStale
		}
		c := t.byFingerprint(fingerprint)
		if c == nil || c.State != SamlCertificateStaged {
			return false, ErrSamlNotStaged
		}
		// Asked again here: the key may have been retired since the certificate was staged.
		if t.keyRetired(c.KeyDigest) {
			return false, ErrSamlRetiredKey
		}
		if !c.currentAt(t.now) {
			return false, ErrSamlCertificateNotCurrent
		}
		// One that is not valid now counts as well, or validity alone could take the connection past
		// what a sign-in accepts, with nobody deciding anything.
		active := 0
		for _, have := range t.certs {
			if have.State == SamlCertificateActive {
				active++
			}
		}
		if active >= MaxSamlCertificates {
			return false, ErrSamlCertificateLimit
		}
		return true, oneRow(tx.Model(c).Updates(map[string]any{
			"state": SamlCertificateActive, "confirmed_at": t.now, "confirmed_by": by,
		}))
	})
}

// ApproveSamlEndpoint makes the proposed sign-in address the one that is used.
func (s *Store) ApproveSamlEndpoint(ctx context.Context, connectionID uint, ssoURL string, revision int64, by string) (*SamlDetail, bool, error) {
	return s.changeSamlTrust(ctx, connectionID, true, func(tx *gorm.DB, _ *IdpConnection, t *samlTrust) (bool, error) {
		if t.settings.TrustRevision != revision {
			return false, ErrSamlStale
		}
		if ssoURL == "" || ssoURL != t.settings.PendingSsoURL {
			return false, ErrSamlEndpoint
		}
		return true, oneRow(tx.Model(&t.settings).Updates(map[string]any{
			"sso_url": ssoURL, "sso_url_approved_at": t.now, "sso_url_approved_by": by, "pending_sso_url": "",
		}))
	})
}

// RetireSamlCertificate withdraws a certificate, trusted or only staged, for good. It takes no
// revision: withdrawing trust must not fail because something else changed first.
func (s *Store) RetireSamlCertificate(ctx context.Context, connectionID uint, fingerprint, by string) (*SamlDetail, bool, error) {
	return s.changeSamlTrust(ctx, connectionID, false, func(tx *gorm.DB, _ *IdpConnection, t *samlTrust) (bool, error) {
		c := t.byFingerprint(fingerprint)
		if c == nil {
			return false, ErrSamlNoSuchCertificate
		}
		if c.State == SamlCertificateRetired {
			return false, nil
		}
		return true, oneRow(tx.Model(c).Updates(map[string]any{
			"state": SamlCertificateRetired, "retired_at": t.now, "retired_by": by,
		}))
	})
}

// SamlDetail is one SAML connection with everything a person reviews. Settings is nil once the
// tenant it served is gone; such a connection can only be deleted.
type SamlDetail struct {
	Connection   IdpConnection
	Settings     *SamlConnection
	Certificates []SamlCertificate
	// ReadAt is the database's time of the read.
	ReadAt time.Time
}

// Trusted returns the certificates a provider's signature may be checked against at ReadAt:
// confirmed, not retired and inside their validity. It is empty until the sign-in address is
// approved too, because a connection is trusted as a whole or not at all.
func (d *SamlDetail) Trusted() []SamlCertificate {
	if d.Settings == nil || d.Settings.SsoURL == "" || d.Settings.SsoURLApprovedAt == nil {
		return nil
	}
	var out []SamlCertificate
	for _, c := range d.Certificates {
		if c.State == SamlCertificateActive && c.currentAt(d.ReadAt) {
			out = append(out, c)
		}
	}
	return out
}

// on is whether people may sign in through the connection at ReadAt: switched on, and trusted.
func (d *SamlDetail) on() bool {
	return d.Settings != nil && d.Settings.Enabled && len(d.Trusted()) > 0
}

// SamlConnections reads the SAML connections, or the one named, from one state of the database,
// so a revision and the certificates shown beside it belong together.
func (s *Store) SamlConnections(ctx context.Context, token string) ([]SamlDetail, error) {
	var out []SamlDetail
	err := s.ReadSnapshot(ctx, func(ctx context.Context) error {
		q := s.sys(ctx).Where("protocol = ?", IdpProtocolSaml).Order("token")
		if token != "" {
			q = q.Where("token = ?", token)
		}
		var conns []IdpConnection
		if err := q.Find(&conns).Error; err != nil {
			return err
		}
		now, err := rdb.WallNow(s.sys(ctx), time.Now)
		if err != nil {
			return err
		}
		out = make([]SamlDetail, 0, len(conns))
		for _, c := range conns {
			d := SamlDetail{Connection: c, ReadAt: now}
			if err := d.readTrust(s.sys(ctx)); err != nil {
				return err
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

// SamlForSignIn reads a SAML connection people may sign in through now: switched on, trusted, and
// serving the tenant it was made for, which is live and enabled. Any other is
// gorm.ErrRecordNotFound.
func (s *Store) SamlForSignIn(ctx context.Context, connectionID uint) (*SamlDetail, error) {
	var d *SamlDetail
	err := s.ReadSnapshot(ctx, func(ctx context.Context) error {
		now, err := rdb.WallNow(s.sys(ctx), time.Now)
		if err != nil {
			return err
		}
		if d, err = readSamlDetail(s.sys(ctx), connectionID, now); err != nil {
			return err
		}
		if d.Connection.Protocol != IdpProtocolSaml || !d.on() {
			return gorm.ErrRecordNotFound
		}
		return s.sys(ctx).Select("id").Where("id = ? AND token = ? AND purge_state = ? AND enabled",
			d.Settings.TenantIncarnation, d.Settings.TenantId, PurgeActive).First(&Tenant{}).Error
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// samlPruneBatch is how many ended assertions one sign-in clears away at most.
const samlPruneBatch = 500

// UseSamlAssertion records that an assertion is being signed in with, or refuses with
// ErrSamlReplayed. It must succeed before anything is written on the assertion's word. until is
// when the assertion's own dates have it refused.
//
// The clock is read AFTER the insert. Ended rows are deleted by this same clock, so a sign-in that
// was held up since its assertion was checked, long enough for the row it repeats to be gone,
// finds here that the time has passed.
func (s *Store) UseSamlAssertion(ctx context.Context, c *SamlConnection, assertionID string, until time.Time) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		row := SamlAssertion{ConnectionID: c.ConnectionID, TenantId: c.TenantId, AssertionID: assertionID, ExpiresAt: until}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrSamlReplayed
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if !now.Before(until) {
			return ErrSamlReplayed
		}
		// Rows another sign-in is clearing are left to it, so two of them never wait for each other.
		ended := tx.Model(&SamlAssertion{}).Select("assertion_id").
			Where("connection_id = ? AND expires_at <= ?", c.ConnectionID, now).Order("assertion_id").Limit(samlPruneBatch).
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		return tx.Where("connection_id = ? AND assertion_id IN (?)", c.ConnectionID, ended).Delete(&SamlAssertion{}).Error
	})
}
