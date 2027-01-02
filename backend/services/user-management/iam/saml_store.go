// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var (
	// ErrSamlRetiredKey refuses a certificate around a signing key that was retired.
	ErrSamlRetiredKey = errors.New("the certificate uses a signing key that was retired on this connection")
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

// SamlDetail is one SAML connection with everything a person reviews. Settings is nil once the
// tenant it served is gone; such a connection can only be deleted.
type SamlDetail struct {
	Connection   IdpConnection
	Settings     *SamlConnection
	Certificates []SamlCertificate
	// ReadAt is the database's time of the read.
	ReadAt time.Time
}
