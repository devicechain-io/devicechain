// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"slices"
	"sort"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/devicechain-io/dc-user-management/iam"
	"gorm.io/gorm"
)

// ShareIssuerStanding answers whether principal may issue a public dashboard share link in
// tenant, and the grant a link issued now is bound to (see sharelink.IssuerStanding).
//
// The person qualifies only through an enabled, unscoped membership of an enabled, active
// tenant, on an enabled identity, whose roles hold every sharelink.IssuerAuthorities entry
// ("*" holds them all). Everything else, an unknown person included, answers
// {Qualifies: false} with no grant, so the answer says nothing about why.
//
// 🔴 THE GRANT IS A DIGEST OF RECORDS, NOT A COUNTER, AND NEEDS NO SCHEMA OF ITS OWN. A
// previous-release pod writing these rows during a rolling upgrade moves it exactly as this
// release's would: the tenant and identity row ids pin their incarnations (a re-created tenant
// or person is a new row), the tenant's updated_at moves when it is disabled (and on any other
// edit of the tenant, which costs its links nothing worse than being issued again), the session epoch moves when the identity is disabled or its
// password reset, a membership's updated_at moves on every enable, disable and scope change
// and a removed membership is deleted outright, and each assigned role contributes its id and
// updated_at, so assigning, unassigning or editing a role moves it too. A link issued under one
// grant stops at the first of those changes, and restoring the standing later issues a new
// grant: the old link stays dead.
func (m *Manager) ShareIssuerStanding(ctx context.Context, tenant, principal string) (sharelink.IssuerStanding, error) {
	t, err := m.iam.TenantByToken(ctx, tenant)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return sharelink.IssuerStanding{}, nil
	}
	if err != nil {
		return sharelink.IssuerStanding{}, err
	}
	if !t.Enabled || t.PurgeState != iam.PurgeActive {
		return sharelink.IssuerStanding{}, nil
	}
	id, err := m.iam.IdentityByEmail(ctx, principal)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return sharelink.IssuerStanding{}, nil
	}
	if err != nil {
		return sharelink.IssuerStanding{}, err
	}
	if !id.Enabled {
		return sharelink.IssuerStanding{}, nil
	}
	mem := findMembership(id.Memberships, tenant)
	if mem == nil || !mem.Enabled || mem.IsScoped() || !holdsIssuerAuthorities(mem.TenantAuthorities()) {
		return sharelink.IssuerStanding{}, nil
	}
	return sharelink.IssuerStanding{Qualifies: true, Grant: shareIssuerGrant(t, id, mem)}, nil
}

func holdsIssuerAuthorities(held []string) bool {
	if slices.Contains(held, string(auth.AuthorityAll)) {
		return true
	}
	for _, required := range sharelink.IssuerAuthorities {
		if !slices.Contains(held, required) {
			return false
		}
	}
	return true
}

// shareIssuerGrant digests the records a qualifying standing rests on. Times are taken at the
// store's microsecond precision, so a value read back from the database digests the same.
func shareIssuerGrant(t *iam.Tenant, id *iam.Identity, mem *iam.Membership) string {
	h := sha256.New()
	word := func(v uint64) {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], v)
		h.Write(b[:])
	}
	text := func(s string) {
		word(uint64(len(s)))
		h.Write([]byte(s))
	}
	text("devicechain/share-issuer-grant/v1")
	word(uint64(t.ID))
	word(uint64(t.CreatedAt.UnixMicro()))
	word(uint64(t.UpdatedAt.UnixMicro()))
	word(uint64(id.ID))
	text(id.SessionEpoch)
	word(uint64(mem.ID))
	word(uint64(mem.CreatedAt.UnixMicro()))
	word(uint64(mem.UpdatedAt.UnixMicro()))
	roles := slices.Clone(mem.TenantRoles)
	sort.Slice(roles, func(i, j int) bool { return roles[i].ID < roles[j].ID })
	word(uint64(len(roles)))
	for _, r := range roles {
		word(uint64(r.ID))
		word(uint64(r.UpdatedAt.UnixMicro()))
	}
	return hex.EncodeToString(h.Sum(nil))
}
