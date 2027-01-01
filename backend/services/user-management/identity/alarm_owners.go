// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
)

// AlarmOwnerQuery selects a bounded directory read alongside the caller's standing.
// A nil page and nil references request only the caller.
type AlarmOwnerQuery struct {
	Page       *rdb.Pagination
	References []string
	ForWrite   bool
}

type AlarmOwnerResult struct {
	Reference      string
	CanWrite       bool
	CanReadMembers bool
	LocationRead   bool
	Members        []AlarmOwnerMember
	HasMore        bool
}

type AlarmOwnerMember struct {
	Reference    string
	DisplayName  *string
	Available    bool
	LocationRead bool
}

func ownerReference(mem *iam.Membership) string {
	return mem.TenantId + ":" + strconv.FormatUint(uint64(mem.ID), 10)
}

// AlarmOwners checks the original access token and the live sign-in on every call.
// Resolve actor and directory together so a grant or membership change cannot split them.
func (m *Manager) AlarmOwners(ctx context.Context, q AlarmOwnerQuery) (AlarmOwnerResult, error) {
	var out AlarmOwnerResult
	if err := auth.Authorize(ctx, auth.AlarmRead); err != nil {
		return out, err
	}
	c, _ := auth.ClaimsFromContext(ctx)
	tenant, ok := core.TenantFromContext(ctx)
	if m.providerOnly || !ok || core.IsSystemContext(ctx) || c.Tenant != tenant || c.TokenType != auth.TokenTypeAccess ||
		c.ActingAsSuperuser || auth.IsAgentOrigin(c) || c.Username == "" || c.SessionID == "" ||
		strings.HasPrefix(c.Username, auth.ServiceAccountSubjectPrefix) || strings.HasPrefix(c.Subject, auth.ServiceAccountSubjectPrefix) {
		return out, auth.ErrForbidden
	}
	if len(q.References) > rdb.MaxLookupKeys {
		return out, limit.Exceeded("references", len(q.References), rdb.MaxLookupKeys)
	}
	err := m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		session := PrincipalSession{Principal: c.Username, Sid: string(c.SessionID)}
		live, err := m.PrincipalSessionStanding(ctx, tenant, []PrincipalSession{session}, []auth.Authority{auth.AlarmRead})
		if err != nil {
			return err
		}
		if !live[0].Qualifies {
			return auth.ErrForbidden
		}
		id, err := m.iam.IdentityByEmail(ctx, session.Principal)
		if err != nil {
			return err
		}
		mem := findMembership(id.Memberships, tenant)
		if mem == nil || identityIncarnation(id.SessionEpoch) != live[0].Incarnation {
			return auth.ErrForbidden
		}
		both := func(a auth.Authority) bool {
			return auth.Authorize(ctx, a) == nil && membershipQualifies(id, tenant, []auth.Authority{a})
		}
		out.Reference = ownerReference(mem)
		out.CanWrite = both(auth.AlarmWrite)
		out.CanReadMembers = both(auth.MemberRead)
		out.LocationRead = both(auth.LocationRead)
		if q.ForWrite && !out.CanWrite {
			return auth.ErrForbidden
		}
		if q.Page == nil && q.References == nil {
			return nil
		}
		if !out.CanReadMembers {
			return auth.ErrForbidden
		}
		if q.Page != nil {
			rows, page, err := m.iam.TenantMembers(ctx, tenant, iam.MemberSearchCriteria{Pagination: *q.Page})
			if err != nil {
				return err
			}
			out.HasMore = page.PageEnd < page.TotalRecords
			for _, row := range rows {
				if member := alarmOwnerMember(row, tenant); member.Available {
					out.Members = append(out.Members, member)
				}
			}
			return nil
		}
		out.Members, err = m.lookupAlarmOwners(ctx, tenant, q.References)
		return err
	})
	if err != nil {
		return AlarmOwnerResult{}, err
	}
	return out, nil
}

func alarmOwnerMember(row iam.TenantMember, tenant string) AlarmOwnerMember {
	id := &row.Identity
	id.Memberships = []iam.Membership{row.Membership}
	if !id.Enabled || !membershipQualifies(id, tenant, []auth.Authority{auth.AlarmRead, auth.AlarmWrite}) {
		return AlarmOwnerMember{}
	}
	name := strings.TrimSpace(id.FirstName.String + " " + id.LastName.String)
	if name == "" {
		name = id.Email
	}
	return AlarmOwnerMember{
		Reference: ownerReference(&row.Membership), Available: true, DisplayName: &name,
		LocationRead: membershipQualifies(id, tenant, []auth.Authority{auth.LocationRead}),
	}
}

func (m *Manager) lookupAlarmOwners(ctx context.Context, tenant string, refs []string) ([]AlarmOwnerMember, error) {
	ids := make([]uint, 0, len(refs))
	for _, ref := range refs {
		raw, local := strings.CutPrefix(ref, tenant+":")
		if id, err := deviceidentity.ParseID(raw); local && err == nil {
			ids = append(ids, uint(id))
		}
	}
	rows, err := m.iam.TenantMembersByID(ctx, tenant, ids)
	if err != nil {
		return nil, err
	}
	byRef := make(map[string]AlarmOwnerMember, len(rows))
	for _, row := range rows {
		member := alarmOwnerMember(row, tenant)
		byRef[member.Reference] = member
	}
	out := make([]AlarmOwnerMember, len(refs))
	for i, ref := range refs {
		out[i] = byRef[ref]
		out[i].Reference = ref
	}
	return out, nil
}
