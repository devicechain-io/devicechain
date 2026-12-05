// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
)

// VerifyMembershipGrant evaluates the exact grant in a single indexed lookup
// that always returns one boolean, including on a miss.
func (s *Store) VerifyMembershipGrant(ctx context.Context, tenant string, grant auth.MembershipGrant) (bool, error) {
	var active bool
	err := s.sys(ctx).Raw(`SELECT EXISTS (
		SELECT 1 FROM iam_memberships m
		JOIN iam_identities i ON i.id = m.identity_id AND i.deleted_at IS NULL
		JOIN iam_tenants t ON t.token = m.tenant_id AND t.deleted_at IS NULL
		WHERE m.tenant_id = ? AND m.id = ? AND m.grant_generation = ? AND m.grant_generation > 0
		  AND m.deleted_at IS NULL AND m.enabled AND i.enabled AND t.enabled AND t.purge_state = ?
		  AND COALESCE(CAST(m.scope AS TEXT), 'null') IN ('null', '[]')
	)`, tenant, grant.ID, grant.Generation, PurgeActive).Row().Scan(&active)
	return active, err
}
