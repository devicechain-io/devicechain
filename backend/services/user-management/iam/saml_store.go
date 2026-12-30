// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// SamlCertificateState is where one signing certificate stands. It moves only forward:
// staged, then active, then retired. A retired row is kept, because it is what stops the same
// certificate, or a new one around the same key, from coming back.
type SamlCertificateState string

const (
	SamlCertificateStaged  SamlCertificateState = "staged"
	SamlCertificateActive  SamlCertificateState = "active"
	SamlCertificateRetired SamlCertificateState = "retired"
)

// SamlCertificate is one signing certificate of a SAML connection's provider.
type SamlCertificate struct {
	ID           uint `gorm:"primarykey"`
	ConnectionID uint
	TenantId     string
	// Fingerprint is the hex SHA-256 of the certificate, KeyDigest that of its public key.
	Fingerprint string
	KeyDigest   string
	// Certificate is the PEM block.
	Certificate string
	NotBefore   time.Time
	NotAfter    time.Time
	State       SamlCertificateState
	StagedAt    time.Time
	StagedBy    string
	ConfirmedAt *time.Time
	ConfirmedBy string
	RetiredAt   *time.Time
	RetiredBy   string
}

func (SamlCertificate) TableName() string { return "iam_saml_certificates" }

var (
	// ErrSamlEntityID refuses metadata of another provider.
	ErrSamlEntityID = errors.New("the metadata names another entity ID than this connection; another provider needs a new connection")
	// ErrSamlRetiredKey refuses a certificate around a signing key that was retired.
	ErrSamlRetiredKey = errors.New("the certificate uses a signing key that was retired on this connection")
	// ErrSamlNotStaged refuses confirming a certificate that is not waiting for it.
	ErrSamlNotStaged = errors.New("no certificate with this fingerprint is waiting to be confirmed")
	// ErrSamlCertificateNotCurrent refuses confirming a certificate outside its validity.
	ErrSamlCertificateNotCurrent = errors.New("the certificate is expired or not valid yet")
	// ErrSamlNoSuchCertificate refuses retiring a certificate the connection does not have.
	ErrSamlNoSuchCertificate = rdb.NewNotFound("the connection has no certificate with this fingerprint")
	// ErrSamlEndpoint refuses approving an address other than the proposed one.
	ErrSamlEndpoint = errors.New("this is not the sign-in address waiting to be approved")
	// ErrSamlStale refuses a decision made about a state that has changed since.
	ErrSamlStale = rdb.NewStaleWriteError("SAML connection")
)

// SamlProposal is what a provider's metadata says. Nothing in it is trusted by being stored.
type SamlProposal struct {
	EntityID     string
	SsoURL       string
	Certificates []SamlCertificate
}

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

// keyRetired is whether a key was withdrawn and nothing trusted still uses it. A provider that
// renews its certificate around the same key keeps it: its new certificate is confirmed before
// the old one is retired.
func (t *samlTrust) keyRetired(digest string) bool {
	retired := false
	for _, c := range t.certs {
		if c.KeyDigest != digest {
			continue
		}
		if c.State == SamlCertificateActive {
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
func (s *Store) changeSamlTrust(ctx context.Context, connectionID uint, adds bool, fn func(tx *gorm.DB, conn *IdpConnection, t *samlTrust) (bool, error)) error {
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		conn, err := lockConnection(tx, connectionID, "NO KEY UPDATE")
		if err != nil {
			return err
		}
		if conn.Protocol != IdpProtocolSaml {
			return gorm.ErrRecordNotFound
		}
		var t samlTrust
		if err := tx.First(&t.settings, "connection_id = ?", connectionID).Error; err != nil {
			return err
		}
		if err := tx.Where("connection_id = ?", connectionID).Order("id").Find(&t.certs).Error; err != nil {
			return err
		}
		if adds {
			// After the connection, the order every other writer of both takes.
			id, err := holdLiveTenant(tx, t.settings.TenantId)
			if err != nil {
				return err
			}
			if id != t.settings.TenantIncarnation {
				return fmt.Errorf("%w: %q", ErrUnknownTenant, t.settings.TenantId)
			}
		}
		if t.now, err = rdb.WallNow(tx, time.Now); err != nil {
			return err
		}
		changed, err := fn(tx, conn, &t)
		if err != nil || !changed {
			return err
		}
		return tx.Model(&t.settings).Update("trust_revision", gorm.Expr("trust_revision + 1")).Error
	})
}

// ProposeSamlTrust records what metadata says, as a proposal. What waits for a decision becomes
// exactly what the document names; what is trusted does not change, in either direction: a
// certificate the document no longer names stays trusted until it is retired.
func (s *Store) ProposeSamlTrust(ctx context.Context, connectionID uint, p SamlProposal, by string) error {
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
			if err := tx.Delete(&c).Error; err != nil {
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
		if err := tx.Model(&t.settings).Update("pending_sso_url", pending).Error; err != nil {
			return false, err
		}
	}
	return changed, nil
}

// ConfirmSamlCertificate makes a staged certificate trusted, on the word of the person who
// compared its fingerprint. revision is the one they were looking at.
func (s *Store) ConfirmSamlCertificate(ctx context.Context, connectionID uint, fingerprint string, revision int64, by string) error {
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
		if t.now.Before(c.NotBefore) || t.now.After(c.NotAfter) {
			return false, ErrSamlCertificateNotCurrent
		}
		return true, tx.Model(c).Updates(map[string]any{
			"state": SamlCertificateActive, "confirmed_at": t.now, "confirmed_by": by,
		}).Error
	})
}

// ApproveSamlEndpoint makes the proposed sign-in address the one that is used.
func (s *Store) ApproveSamlEndpoint(ctx context.Context, connectionID uint, ssoURL string, revision int64, by string) error {
	return s.changeSamlTrust(ctx, connectionID, true, func(tx *gorm.DB, _ *IdpConnection, t *samlTrust) (bool, error) {
		if t.settings.TrustRevision != revision {
			return false, ErrSamlStale
		}
		if ssoURL == "" || ssoURL != t.settings.PendingSsoURL {
			return false, ErrSamlEndpoint
		}
		return true, tx.Model(&t.settings).Updates(map[string]any{
			"sso_url": ssoURL, "sso_url_approved_at": t.now, "sso_url_approved_by": by, "pending_sso_url": "",
		}).Error
	})
}

// RetireSamlCertificate withdraws a certificate, trusted or only staged, for good. It takes no
// revision: withdrawing trust must not fail because something else changed first.
func (s *Store) RetireSamlCertificate(ctx context.Context, connectionID uint, fingerprint, by string) error {
	return s.changeSamlTrust(ctx, connectionID, false, func(tx *gorm.DB, _ *IdpConnection, t *samlTrust) (bool, error) {
		c := t.byFingerprint(fingerprint)
		if c == nil {
			return false, ErrSamlNoSuchCertificate
		}
		if c.State == SamlCertificateRetired {
			return false, nil
		}
		return true, tx.Model(c).Updates(map[string]any{
			"state": SamlCertificateRetired, "retired_at": t.now, "retired_by": by,
		}).Error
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
		if c.State == SamlCertificateActive && !d.ReadAt.Before(c.NotBefore) && !d.ReadAt.After(c.NotAfter) {
			out = append(out, c)
		}
	}
	return out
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
			var settings []SamlConnection
			if err := s.sys(ctx).Where("connection_id = ?", c.ID).Find(&settings).Error; err != nil {
				return err
			}
			if len(settings) > 0 {
				d.Settings = &settings[0]
			}
			if err := s.sys(ctx).Where("connection_id = ?", c.ID).Order("id").Find(&d.Certificates).Error; err != nil {
				return err
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}
