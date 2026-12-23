// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPostgresTenantMembersPageSnapshot(t *testing.T) {
	s := newPlacementPostgres(t)
	ctx := t.Context()
	db := s.sys(ctx)
	role := Role{Scope: ScopeTenant, Token: "snapshot-reader", Authorities: []string{"alarm:read"}}
	require.NoError(t, s.CreateRole(ctx, &role))
	first := Identity{Email: "member-a@example.com", Enabled: true}
	late := Identity{Email: "member-b@example.com", Enabled: true}
	require.NoError(t, s.CreateIdentity(ctx, &first))
	require.NoError(t, s.CreateIdentity(ctx, &late))
	_, err := s.AddMembership(ctx, first.ID, "acme", []Role{role})
	require.NoError(t, err)

	fresh := checkPageSnapshot(t, db, (Membership{}).TableName(), func(pag rdb.Pagination) ([]TenantMember, rdb.SearchResultsPagination, error) {
		return s.TenantMembers(ctx, "acme", MemberSearchCriteria{Pagination: pag, EmailPrefix: "member-"})
	}, func(tx *gorm.DB) error {
		if err := tx.Model(&first).Update("first_name", "New name").Error; err != nil {
			return err
		}
		if err := tx.Model(&role).Update("authorities", `["command:read"]`).Error; err != nil {
			return err
		}
		return tx.Create(&Membership{IdentityID: late.ID, TenantId: "acme", Enabled: true}).Error
	})
	require.Equal(t, "New name", fresh[0].Identity.FirstName.String)
	require.Len(t, fresh[0].Membership.TenantRoles, 1)
	require.Equal(t, []string{"command:read"}, fresh[0].Membership.TenantRoles[0].Authorities)
	require.Equal(t, late.Email, fresh[1].Identity.Email)
}

func TestPostgresTenantInvitationsPageSnapshot(t *testing.T) {
	s := newPlacementPostgres(t)
	ctx := t.Context()
	id := Identity{Email: "invitee@example.com", Enabled: true}
	require.NoError(t, s.CreateIdentity(ctx, &id))
	member, err := s.AddMembership(ctx, id.ID, "acme", nil)
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	first := Invitation{TenantId: "acme", MembershipID: member.ID, TokenDigest: []byte("first"),
		CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	require.NoError(t, s.CreateInvitation(ctx, &first))
	late := Invitation{TenantId: "acme", MembershipID: member.ID, TokenDigest: []byte("late"),
		CreatedAt: now, ExpiresAt: now.Add(time.Hour)}

	fresh := checkPageSnapshot(t, s.sys(ctx), (Invitation{}).TableName(), func(pag rdb.Pagination) ([]Invitation, rdb.SearchResultsPagination, error) {
		return s.TenantInvitations(ctx, "acme", pag)
	}, func(tx *gorm.DB) error {
		if err := tx.Model(&first).Update("revoked_at", now).Error; err != nil {
			return err
		}
		return tx.Create(&late).Error
	})
	require.Equal(t, late.ID, fresh[0].ID, "equal creation times sort by descending ID")
	require.Equal(t, first.ID, fresh[1].ID)
	require.NotNil(t, fresh[1].RevokedAt)
}

func TestPostgresTenantServiceAccountsPageSnapshot(t *testing.T) {
	s := newPlacementPostgres(t)
	ctx := t.Context()
	db := s.sys(ctx)
	role := Role{Scope: ScopeTenant, Token: "snapshot-reader", Authorities: []string{"alarm:read"}}
	require.NoError(t, s.CreateRole(ctx, &role))
	first := ServiceAccount{TenantId: "acme", Token: "a", ClientId: "first-client", Enabled: true, Roles: []Role{role},
		Secrets: []ServiceAccountSecret{{Digest: "first", Hint: "old", ExpiresAt: time.Now().Add(time.Hour)}}}
	require.NoError(t, s.CreateServiceAccount(ctx, &first))
	late := ServiceAccount{TenantId: "acme", Token: "b", ClientId: "late-client", Enabled: true}
	rotated := ServiceAccountSecret{ServiceAccountID: first.ID, Digest: "rotated", Hint: "new",
		ExpiresAt: time.Now().Add(time.Hour)}

	fresh := checkPageSnapshot(t, db, (ServiceAccount{}).TableName(), func(pag rdb.Pagination) ([]ServiceAccount, rdb.SearchResultsPagination, error) {
		return s.TenantServiceAccounts(ctx, "acme", pag)
	}, func(tx *gorm.DB) error {
		if err := tx.Model(&role).Update("authorities", `["command:read"]`).Error; err != nil {
			return err
		}
		if err := tx.Create(&rotated).Error; err != nil {
			return err
		}
		return tx.Create(&late).Error
	})
	require.Equal(t, first.ID, fresh[0].ID)
	require.Len(t, fresh[0].Roles, 1)
	require.Equal(t, []string{"command:read"}, fresh[0].Roles[0].Authorities)
	require.Len(t, fresh[0].Secrets, 2)
	require.Equal(t, rotated.ID, fresh[0].Secrets[0].ID)
	require.Equal(t, late.ID, fresh[1].ID)
}

func checkPageSnapshot[T any](t *testing.T, db *gorm.DB, table string,
	read func(rdb.Pagination) ([]T, rdb.SearchResultsPagination, error), change func(*gorm.DB) error,
) []T {
	t.Helper()
	pag := rdb.Pagination{PageSize: 2}
	before, beforePage, err := read(pag)
	require.NoError(t, err)
	require.Len(t, before, 1)
	require.Equal(t, rdb.SearchResultsPagination{PageStart: 1, PageEnd: 1, TotalRecords: 1}, beforePage)

	// Commit on the pool between COUNT and SELECT, also before any preload or identity lookup.
	// The callback is synchronous and scoped to the one count so the interleaving needs no sleeps.
	fired := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:after_count", func(q *gorm.DB) {
		if _, counting := q.Statement.Dest.(*int64); counting && q.Statement.Table == table && q.Error == nil && !fired {
			fired = true
			if err := db.Transaction(change); err != nil {
				q.AddError(err)
			}
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove("test:after_count")) })
	rows, page, err := read(pag)
	require.NoError(t, err)
	require.True(t, fired, "the count must trigger the committed change")
	require.Len(t, rows, 1, "the page must exclude the row inserted after its count")
	require.Equal(t, before, rows, "the page and its related data must come from the counted state")
	require.Equal(t, beforePage, page)

	fresh, freshPage, err := read(pag)
	require.NoError(t, err)
	require.Len(t, fresh, 2)
	require.Equal(t, rdb.SearchResultsPagination{PageStart: 1, PageEnd: 2, TotalRecords: 2}, freshPage)

	empty, emptyPage, err := read(rdb.Pagination{PageNumber: 3, PageSize: 2})
	require.NoError(t, err)
	require.Empty(t, empty)
	require.Equal(t, rdb.SearchResultsPagination{PageStart: 5, PageEnd: 4, TotalRecords: 2}, emptyPage)
	return fresh
}
