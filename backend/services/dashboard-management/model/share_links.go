// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	shareLinkKeyVersion = 1
	shareLinkDefaultTTL = 24 * time.Hour
	shareLinkMaxTTL     = 7 * 24 * time.Hour
)

// ErrShareLinkUnavailable is shared by every failed credential validation.
var ErrShareLinkUnavailable = errors.New("dashboard share link is unavailable")

type DashboardShareLink struct {
	rdb.TenantScoped
	ID               string         `gorm:"primaryKey;size:36"`
	Digest           []byte         `gorm:"not null;uniqueIndex"`
	KeyVersion       int            `gorm:"not null"`
	DashboardID      uint           `gorm:"not null;index"`
	VersionID        uint           `gorm:"not null"`
	Version          int32          `gorm:"not null"`
	CustomerID       string         `gorm:"not null;size:32"`
	CustomerToken    string         `gorm:"not null;size:128"`
	IssuerID         uint           `gorm:"not null"`
	IssuerGeneration int64          `gorm:"not null"`
	Payload          datatypes.JSON `gorm:"not null"`
	Manifest         datatypes.JSON `gorm:"not null"`
	CreatedAt        time.Time      `gorm:"not null"`
	ExpiresAt        time.Time      `gorm:"not null"`
	RevokedAt        *time.Time
}

type DashboardShareLinkAudit struct {
	rdb.TenantScoped
	ID          uint      `gorm:"primaryKey"`
	LinkID      string    `gorm:"not null;size:36;index"`
	DashboardID uint      `gorm:"not null"`
	CustomerID  string    `gorm:"not null;size:32"`
	VersionID   uint      `gorm:"not null"`
	Actor       string    `gorm:"not null;size:256"`
	Action      string    `gorm:"not null;size:16"`
	Reason      string    `gorm:"not null;size:128"`
	CreatedAt   time.Time `gorm:"not null"`
}

// IssuerVerifier checks the issuer's recorded membership grant with user-management.
type IssuerVerifier interface {
	VerifyMembershipGrant(context.Context, string, auth.MembershipGrant) (bool, error)
}

// ShareLinkTargets resolves the exact entity incarnations and validates declared numeric
// measurements against the owning service.
type ShareLinkTargets interface {
	CustomerID(ctx context.Context, tenant, customer string) (string, error)
	EligibleDevice(ctx context.Context, tenant, customer, customerID, device string, measurements []string) (string, error)
}

type ShareLinkPolicy struct {
	AllowedTenants map[string]bool
	Key            []byte
	Issuers        IssuerVerifier
	Targets        ShareLinkTargets
}

func (p *ShareLinkPolicy) enabled(tenant string) bool {
	return p != nil && p.AllowedTenants[tenant] && len(p.Key) == 32 && p.Issuers != nil && p.Targets != nil
}

func (p *ShareLinkPolicy) digest(secret []byte) []byte {
	mac := hmac.New(sha256.New, p.Key)
	mac.Write(secret)
	return mac.Sum(nil)
}

func (p *ShareLinkPolicy) issuerActive(ctx context.Context, tenant string, grant auth.MembershipGrant) bool {
	active, err := p.Issuers.VerifyMembershipGrant(ctx, tenant, grant)
	return err == nil && active && grant.Generation > 0
}

func (api *Api) shareLinkAdmin(ctx context.Context) (string, *auth.Claims, error) {
	if err := auth.Authorize(ctx, auth.DashboardShareLink); err != nil {
		return "", nil, err
	}
	for _, authority := range []auth.Authority{auth.MemberWrite, auth.DashboardWrite} {
		if err := auth.Authorize(ctx, authority); err != nil {
			return "", nil, err
		}
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	if !slices.Contains(claims.Authorities, string(auth.DashboardShareLink)) {
		return "", nil, auth.ErrForbidden
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || claims.Tenant != tenant || claims.TokenType != auth.TokenTypeAccess ||
		claims.Email == "" || claims.MembershipGrant == nil || claims.MembershipGrant.ID == 0 ||
		!api.ShareLinkPolicy.enabled(tenant) || !api.ShareLinkPolicy.issuerActive(ctx, tenant, *claims.MembershipGrant) {
		return "", nil, auth.ErrForbidden
	}
	return tenant, claims, nil
}

func (api *Api) CreateDashboardShareLink(ctx context.Context, dashboard, customer string, version int32, ttlSeconds *int32) (*DashboardShareLink, string, error) {
	tenant, claims, err := api.shareLinkAdmin(ctx)
	if err != nil {
		return nil, "", err
	}
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, "", err
	}
	ttl := shareLinkDefaultTTL
	if ttlSeconds != nil {
		ttl = time.Duration(*ttlSeconds) * time.Second
	}
	if ttl <= 0 || ttl > shareLinkMaxTTL || version < 1 || core.ValidateToken(customer) != nil {
		return nil, "", integrity.NewRefusal(integrity.ClassInvalid, "a share link requires a customer, a published version, and an expiry of at most seven days")
	}
	// One budget covers the identity and device checks performed while holding the
	// dashboard lock. A timed-out peer aborts creation and the transaction.
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	policy := api.ShareLinkPolicy
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, "", err
	}
	link := &DashboardShareLink{
		ID: uuid.NewString(), Digest: policy.digest(secret), KeyVersion: shareLinkKeyVersion,
		CustomerToken: customer, Version: version, IssuerID: claims.MembershipGrant.ID,
		IssuerGeneration: claims.MembershipGrant.Generation,
	}
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		dash, err := lockDashboard(tx, dashboard)
		if err != nil {
			return err
		}
		if dash.PublishedVersion == nil || *dash.PublishedVersion != version {
			return integrity.NewRefusal(integrity.ClassInvalid, "the active published version changed")
		}
		if err := lockCustomerShare(tx, dash.ID, customer); err != nil {
			return err
		}
		var snapshot DashboardVersion
		if err := tx.Where("dashboard_id = ? AND version = ?", dash.ID, version).Take(&snapshot).Error; err != nil {
			return err
		}
		customerID, err := policy.Targets.CustomerID(ctx, tenant, customer)
		if err != nil {
			return err
		}
		if customerID == "" {
			return gorm.ErrRecordNotFound
		}
		link.Payload, link.Manifest, err = compileSharePayload(ctx, policy.Targets, tenant, customer, customerID, snapshot.Definition)
		if err != nil {
			return err
		}
		// Recheck after compilation so a grant withdrawn while we waited for device
		// lookups cannot be used to create the link.
		if !policy.issuerActive(ctx, tenant, *claims.MembershipGrant) {
			return auth.ErrForbidden
		}
		link.DashboardID, link.VersionID, link.CustomerID = dash.ID, snapshot.ID, customerID
		link.CreatedAt = time.Now().UTC()
		link.ExpiresAt = link.CreatedAt.Add(ttl)
		if err := tx.Create(link).Error; err != nil {
			return err
		}
		return auditShareLink(tx, link, claims.Email, "created", "admin")
	})
	if err != nil {
		return nil, "", err
	}
	return link, "/dash#share=" + base64.RawURLEncoding.EncodeToString(secret), nil
}

func lockCustomerShare(tx *gorm.DB, dashboardID uint, customer string) error {
	var row DashboardShare
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("dashboard_id = ? AND anchor_kind = ? AND anchor_token = ?", dashboardID, auth.AnchorKindCustomer, customer).
		Take(&row).Error
}

func (api *Api) DashboardShareLinks(ctx context.Context, dashboard string, offset int32) ([]DashboardShareLink, error) {
	if _, _, err := api.shareLinkAdmin(ctx); err != nil {
		return nil, err
	}
	var dash Dashboard
	db := api.RDB.DB(ctx)
	if err := db.Where("token = ?", dashboard).Take(&dash).Error; err != nil {
		return nil, err
	}
	links := make([]DashboardShareLink, 0)
	err := db.Omit("digest", "payload", "manifest").Where("dashboard_id = ?", dash.ID).
		Order("created_at DESC, id ASC").Limit(100).Offset(max(0, int(offset))).Find(&links).Error
	return links, err
}

func (api *Api) RevokeDashboardShareLink(ctx context.Context, id string) (*DashboardShareLink, error) {
	_, claims, err := api.shareLinkAdmin(ctx)
	if err != nil {
		return nil, err
	}
	var link DashboardShareLink
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&link).Error; err != nil {
			return err
		}
		if link.RevokedAt != nil {
			return nil
		}
		now := time.Now().UTC()
		link.RevokedAt = &now
		if err := tx.Model(&link).Update("revoked_at", now).Error; err != nil {
			return err
		}
		return auditShareLink(tx, &link, claims.Email, "revoked", "admin")
	})
	if err != nil {
		return nil, err
	}
	return &link, nil
}

func auditShareLink(tx *gorm.DB, link *DashboardShareLink, actor, action, reason string) error {
	return tx.Create(&DashboardShareLinkAudit{
		LinkID: link.ID, DashboardID: link.DashboardID, VersionID: link.VersionID, CustomerID: link.CustomerID,
		Actor: actor, Action: action, Reason: reason,
	}).Error
}

// ValidateDashboardShareLink is the grant gate for the public read slice. The digest
// lookup is the only cross-tenant statement. The credential supplies all subsequent
// resource identities, and authorization is re-read on every call.
func (api *Api) ValidateDashboardShareLink(ctx context.Context, credential string) (*DashboardShareLink, error) {
	policy := api.ShareLinkPolicy
	if policy == nil || len(policy.Key) != 32 || len(credential) != 43 {
		return nil, ErrShareLinkUnavailable
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(credential)
	if err != nil || len(secret) != 32 {
		return nil, ErrShareLinkUnavailable
	}
	const activeDigest = "digest = ? AND key_version = ? AND revoked_at IS NULL AND expires_at > ?"
	digest, now := policy.digest(secret), time.Now().UTC()
	var locator DashboardShareLink
	// Anonymous credentials have no tenant claim. This unique digest lookup
	// reads only the tenant ID and all grant data is read under that tenant.
	if err := api.RDB.DB(core.WithSystemContext(ctx)).Select("tenant_id").
		Where(activeDigest, digest, shareLinkKeyVersion, now).Take(&locator).Error; err != nil {
		return nil, ErrShareLinkUnavailable
	}
	tenant := locator.TenantId
	if !policy.enabled(tenant) {
		return nil, ErrShareLinkUnavailable
	}
	ctx = core.WithTenant(ctx, tenant)
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, ErrShareLinkUnavailable
	}
	db := api.RDB.DB(ctx)
	var link DashboardShareLink
	if err := db.Where(activeDigest, digest, shareLinkKeyVersion, now).Take(&link).Error; err != nil {
		return nil, ErrShareLinkUnavailable
	}
	if !policy.issuerActive(ctx, tenant, auth.MembershipGrant{ID: link.IssuerID, Generation: link.IssuerGeneration}) {
		return nil, ErrShareLinkUnavailable
	}
	customerID, err := policy.Targets.CustomerID(ctx, tenant, link.CustomerToken)
	if err != nil || customerID == "" || customerID != link.CustomerID {
		return nil, ErrShareLinkUnavailable
	}
	var share DashboardShare
	if err := db.Where("dashboard_id = ? AND anchor_kind = ? AND anchor_token = ?",
		link.DashboardID, auth.AnchorKindCustomer, link.CustomerToken).Take(&share).Error; err != nil {
		return nil, ErrShareLinkUnavailable
	}
	var version DashboardVersion
	if err := db.Select("id").Where("id = ? AND dashboard_id = ? AND version = ?",
		link.VersionID, link.DashboardID, link.Version).Take(&version).Error; err != nil {
		return nil, ErrShareLinkUnavailable
	}
	return &link, nil
}
