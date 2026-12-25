// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"strings"
	"time"
)

// Bounds of how often a source is fetched, in seconds.
const (
	MinCrlRefreshSeconds     = 5 * 60
	DefaultCrlRefreshSeconds = 60 * 60
	MaxCrlRefreshSeconds     = 24 * 60 * 60
)

// DeviceRevocationListSource is an address a trust anchor's revocation lists are fetched from. The
// list itself is stored where an uploaded one is (DeviceRevocationList), under the same rules.
type DeviceRevocationListSource struct {
	TrustAnchorId  uint   `gorm:"primaryKey;autoIncrement:false"`
	Url            string `gorm:"primaryKey;size:2048"`
	TenantId       string `gorm:"index;not null;size:128"`
	IssuerChainPem string `gorm:"not null;type:text"`
	RefreshSeconds int32  `gorm:"not null"`
	// NextFetchAt is when the source is due. Moving it forward is also how one replica claims it.
	NextFetchAt   time.Time `gorm:"not null"`
	LastAttemptAt *time.Time
	LastSuccessAt *time.Time
	// LastError is why the last attempt stored nothing, NULL when it succeeded.
	LastError *string `gorm:"size:512"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// AuditLabel is the address without its query.
func (s DeviceRevocationListSource) AuditLabel() string {
	label, _, _ := strings.Cut(s.Url, "?")
	return label
}

// CrlSourceProgress is the same row for the background fetch, whose bookkeeping (a write per
// fetch) is not an operator's change and stays out of the audit journal.
type CrlSourceProgress DeviceRevocationListSource

func (CrlSourceProgress) TableName() string { return "device_revocation_list_sources" }
func (CrlSourceProgress) AuditExempt() bool { return true }

// DeviceRevocationListSourceSetRequest creates a source or replaces its settings.
type DeviceRevocationListSourceSetRequest struct {
	AnchorToken string
	Url         string
	// IssuerChainPem is as for an upload: the signer first, empty when the anchor signs its lists.
	IssuerChainPem *string
	// RefreshSeconds is DefaultCrlRefreshSeconds when omitted.
	RefreshSeconds *int32
	// RevocationMode is what the anchor does without a current list. Omitted, the anchor's first
	// source makes it REQUIRE_CURRENT and a later one leaves it alone.
	RevocationMode *string
}

// Validate checks the request and answers the refresh interval in force.
func (r *DeviceRevocationListSourceSetRequest) Validate() (int32, error) {
	if err := validateFetchUrl("url", r.Url); err != nil {
		return 0, err
	}
	if r.RefreshSeconds == nil {
		return DefaultCrlRefreshSeconds, nil
	}
	if n := *r.RefreshSeconds; n < MinCrlRefreshSeconds || n > MaxCrlRefreshSeconds {
		return 0, InvalidAnchor("refreshSeconds must be from %d to %d", MinCrlRefreshSeconds, MaxCrlRefreshSeconds)
	}
	return *r.RefreshSeconds, nil
}
