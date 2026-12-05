// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

// MemberVerifyPath is served only on user-management's internal listener.
const MemberVerifyPath = "/internal/member-verify"

// MembershipGrant identifies one generation of a tenant membership.
type MembershipGrant struct {
	ID         uint  `json:"id"`
	Generation int64 `json:"generation"`
}

// WithMembershipGrant stamps an authoritative membership grant on an access
// token. The issuer obtains both values from the same membership read.
func WithMembershipGrant(grant MembershipGrant) MintOption {
	return func(spec *tokenSpec) {
		if spec.tokenType == TokenTypeAccess && spec.email != "" && grant.ID != 0 && grant.Generation > 0 {
			spec.membershipGrant = &grant
		}
	}
}
