// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// ReportPermission is one member's standing agreement that a scheduled board report is read with
// their rights. It is not a credential and grants nothing by itself: every token request checks
// the member as they stand then (identity.Manager.IssueReportToken).
//
// It records the facts of the sign-in it was made from, because the tenant's sign-in rules
// (single sign-on, second factor) are judged against a sign-in and none is present when a report
// is sent.
type ReportPermission struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time

	// Token is the random id notification-management keeps.
	Token        string `gorm:"not null;size:36;uniqueIndex:idx_iam_report_permissions_token"`
	TenantId     string `gorm:"not null;size:128;index:idx_iam_report_permissions_tenant"`
	MembershipID uint   `gorm:"not null;index:idx_iam_report_permissions_membership"`
	// Membership is here for the foreign key only: a member's permissions go with it.
	Membership *Membership `gorm:"constraint:OnDelete:CASCADE" json:"-"`

	// Scope is the membership's scope when the permission was made. A different one now refuses.
	Scope []string `gorm:"type:jsonb;serializer:json"`
	// IdentityIncarnation is auth.IdentityIncarnation of the owner's session epoch then.
	IdentityIncarnation string `gorm:"not null;size:128"`
	SignInMethod        string `gorm:"not null;size:16"`
	SecondFactor        bool   `gorm:"not null;default:false"`
	// ConnectionID and LinkID name the single sign-on connection and link; zero for a password.
	ConnectionID uint `gorm:"not null;default:0"`
	LinkID       uint `gorm:"not null;default:0"`

	ExpiresAt time.Time `gorm:"not null"`
	RevokedAt *time.Time
}

func (ReportPermission) TableName() string { return "iam_report_permissions" }

// AuditLabel is the id the subject of every token issued for the permission also carries.
func (p ReportPermission) AuditLabel() string { return p.Token }

// CreateReportPermission records a permission.
func (s *Store) CreateReportPermission(ctx context.Context, p *ReportPermission) error {
	return s.sys(ctx).Create(p).Error
}

// ReportPermission reads tenant's permission by its token.
func (s *Store) ReportPermission(ctx context.Context, tenant, token string) (*ReportPermission, error) {
	var p ReportPermission
	if err := s.sys(ctx).Where("tenant_id = ? AND token = ?", tenant, token).First(&p).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

// WholeTenantMembers returns which of emails are the stored address of an enabled person whose
// membership in tenant is enabled and not limited to a customer or group. An address is matched
// exactly, so the caller passes its canonical form (emailaddr.Canonical). The list is short: the
// caller bounds it.
func (s *Store) WholeTenantMembers(ctx context.Context, tenant string, emails []string) ([]string, error) {
	if len(emails) == 0 {
		return nil, nil
	}
	var identities []Identity
	err := s.sys(ctx).Preload("Memberships", "tenant_id = ? AND enabled = ?", tenant, true).
		Where("email IN ? AND enabled = ?", emails, true).Order("email").Find(&identities).Error
	if err != nil {
		return nil, err
	}
	var members []string
	for _, id := range identities {
		if len(id.Memberships) == 1 && !id.Memberships[0].IsScoped() {
			members = append(members, id.Email)
		}
	}
	return members, nil
}

// RevokeReportPermission ends tenant's permission and reports whether it was active.
func (s *Store) RevokeReportPermission(ctx context.Context, tenant, token string, at time.Time) (bool, error) {
	// Read first so the journal row names the permission; the condition decides.
	p, err := s.ReportPermission(ctx, tenant, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	res := s.sys(ctx).Model(p).Where("revoked_at IS NULL").Update("revoked_at", at)
	return res.RowsAffected > 0, res.Error
}
