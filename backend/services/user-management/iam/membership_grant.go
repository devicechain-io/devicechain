// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/auth"
	"gorm.io/gorm"
)

// VerifyMembershipGrant reads membership, identity, and tenant status in one
// statement. IDs from another tenant answer exactly as absent IDs.
func (s *Store) VerifyMembershipGrant(ctx context.Context, tenant string, grant auth.MembershipGrant) (bool, int64, error) {
	var result struct {
		Generation int64
		Active     bool
	}
	err := s.sys(ctx).Model(&Membership{}).
		Select(`iam_memberships.grant_generation AS generation,
			(i.enabled AND t.enabled AND t.purge_state = ? AND iam_memberships.enabled
			 AND COALESCE(CAST(iam_memberships.scope AS TEXT), 'null') IN ('null', '[]')) AS active`, PurgeActive).
		Joins("JOIN iam_identities i ON i.id = iam_memberships.identity_id AND i.deleted_at IS NULL").
		Joins("JOIN iam_tenants t ON t.token = iam_memberships.tenant_id AND t.deleted_at IS NULL").
		Where("iam_memberships.tenant_id = ? AND iam_memberships.id = ?", tenant, grant.ID).
		Take(&result).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	return result.Active && grant.Generation > 0 && result.Generation == grant.Generation, result.Generation, nil
}
