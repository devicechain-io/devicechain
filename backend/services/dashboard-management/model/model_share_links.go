// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
)

// DashboardShareLink is a public share link (Preview): an anonymous, read-only grant to ONE
// published version of one dashboard, showing the readings of ONE customer's devices, until it
// expires or is revoked.
//
// Every identity a public read uses is pinned here when the link is created and re-checked on
// every read: the dashboard and version rows by id, the customer share by the instant it was
// made (ShareSince), the customer and each device by their device-management row ids (in
// Manifest), and the issuer by the grant user-management answered (IssuerGrant). The credential
// itself is never stored, only its keyed digest.
type DashboardShareLink struct {
	rdb.TenantScoped
	ID string `gorm:"primaryKey;size:36"`
	// Digest is the keyed digest of the credential (credential.ShareLinkKey), unique across the
	// instance because an anonymous viewer presents nothing else. KeyId names the key.
	Digest []byte `gorm:"not null;uniqueIndex:uq_dashboard_share_links_digest" json:"-"`
	KeyId  string `gorm:"not null;size:16" json:"-"`

	DashboardID    uint   `gorm:"not null"`
	DashboardToken string `gorm:"not null;size:128"`
	VersionID      uint   `gorm:"not null"`
	Version        int32  `gorm:"not null"`
	// ShareSince is the created_at of the dashboard's share with the customer when the link was
	// issued. A share removed and made again is a new row with a new instant, so it cannot
	// revive the link.
	ShareSince    time.Time `gorm:"not null"`
	CustomerID    int64     `gorm:"not null"`
	CustomerToken string    `gorm:"not null;size:128"`

	// Issuer is the sign-in name of the person who issued the link, and IssuerGrant the grant
	// user-management answered for them then (sharelink.IssuerStanding).
	Issuer      string `gorm:"not null;size:256"`
	IssuerGrant string `gorm:"not null;size:64" json:"-"`

	// Payload is what the anonymous viewer is shown: the pinned version compiled to its safe
	// render form. Manifest is the server-owned list of series it may read.
	Payload  datatypes.JSON `gorm:"not null" json:"-"`
	Manifest datatypes.JSON `gorm:"not null" json:"-"`

	CreatedAt     time.Time `gorm:"not null"`
	ExpiresAt     time.Time `gorm:"not null"`
	RevokedAt     *time.Time
	RevokedReason *string `gorm:"size:32"`
}

// DashboardShareLinkAudit records each change to a link: who, what, when and why. It never
// holds the credential or its digest.
type DashboardShareLinkAudit struct {
	rdb.TenantScoped
	ID            uint      `gorm:"primaryKey"`
	LinkID        string    `gorm:"not null;size:36"`
	DashboardID   uint      `gorm:"not null"`
	CustomerToken string    `gorm:"not null;size:128"`
	Version       int32     `gorm:"not null"`
	Actor         string    `gorm:"not null;size:256"`
	Action        string    `gorm:"not null;size:16"`
	Reason        string    `gorm:"not null;size:32"`
	CreatedAt     time.Time `gorm:"not null"`
}

// DashboardShareBudget is one fixed-window request counter of the public endpoint, shared by
// every replica. It holds no tenant column and no tenant data: a bucket is "link:<id>" or
// "tenant:<token>", and the share sweep removes a bucket idle for seven days.
type DashboardShareBudget struct {
	Bucket       string `gorm:"primaryKey;size:160"`
	WindowMinute int64  `gorm:"not null"`
	Spent        int    `gorm:"not null"`
	Admitted     int64  `gorm:"not null;default:0"`
	Throttled    int64  `gorm:"not null;default:0"`
}
