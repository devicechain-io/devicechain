// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type verifyGrantFunc func(context.Context, string, auth.MembershipGrant) (bool, error)

func (f verifyGrantFunc) VerifyMembershipGrant(ctx context.Context, tenant string, grant auth.MembershipGrant) (bool, error) {
	return f(ctx, tenant, grant)
}

func TestMemberVerifyRequiresDashboardServiceAndExactAuthority(t *testing.T) {
	for _, tc := range []struct {
		name, typ, subject, authority string
		status                        int
	}{
		{"dashboard", auth.TokenTypeService, "dashboard-management", "member:verify", http.StatusOK},
		{"another-area", auth.TokenTypeService, "device-management", "member:verify", http.StatusForbidden},
		{"member-read", auth.TokenTypeService, "dashboard-management", "member:read", http.StatusForbidden},
		{"wildcard", auth.TokenTypeService, "dashboard-management", "*", http.StatusForbidden},
		{"human", auth.TokenTypeAccess, "dashboard-management", "member:verify", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			h := MemberVerifyHandler(func(raw string) (*auth.Claims, error) {
				require.Equal(t, "test-token", raw)
				claims := &auth.Claims{TokenType: tc.typ, Authorities: []string{tc.authority}}
				claims.Subject = tc.subject
				return claims, nil
			}, verifyGrantFunc(func(_ context.Context, tenant string, grant auth.MembershipGrant) (bool, error) {
				called = true
				require.Equal(t, "tenant-a", tenant)
				require.Equal(t, auth.MembershipGrant{ID: 7, Generation: 2}, grant)
				return false, nil
			}), map[string]bool{"tenant-a": true})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, auth.MemberVerifyPath, strings.NewReader(
				`{"query":"{ verifyMembership(tenant: \"tenant-a\", membership: \"7\", generation: \"2\") }"}`))
			req.Header.Set("Authorization", "Bearer test-token")
			h.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code)
			require.Equal(t, tc.status == http.StatusOK, called)
			if called {
				require.JSONEq(t, `{"data":{"verifyMembership":false}}`, rec.Body.String())
			}
		})
	}
}

func TestMemberVerifyAnswersOnlyTheExactOptedInGrant(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&iam.Identity{}, &iam.Tenant{}, &iam.Membership{}))
	person := iam.Identity{Email: "test@example.com", Enabled: true}
	require.NoError(t, db.Create(&person).Error)
	for _, tenant := range []string{"enabled", "disabled"} {
		require.NoError(t, db.Create(&iam.Tenant{Token: tenant, Enabled: true, PurgeState: iam.PurgeActive}).Error)
	}
	inactive := iam.Identity{Email: "inactive@example.com", Enabled: true}
	require.NoError(t, db.Create(&inactive).Error)
	activeGrant := iam.Membership{TenantId: "enabled", IdentityID: person.ID, Enabled: true}
	inactiveGrant := iam.Membership{TenantId: "enabled", IdentityID: inactive.ID, Enabled: true}
	disabledGrant := iam.Membership{TenantId: "disabled", IdentityID: person.ID, Enabled: true}
	for _, membership := range []*iam.Membership{&activeGrant, &inactiveGrant, &disabledGrant} {
		require.NoError(t, db.Create(membership).Error)
	}
	require.NoError(t, db.Model(&inactiveGrant).Update("enabled", false).Error)

	// Check the timing class by counting lookups and comparing query shapes.
	// A wall-clock comparison would mostly measure scheduler jitter.
	var queries []string
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("test:track_verification", func(db *gorm.DB) {
		queries = append(queries, db.Statement.SQL.String())
	}))
	h := MemberVerifyHandler(func(string) (*auth.Claims, error) {
		claims := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.MemberVerify)}}
		claims.Subject = "dashboard-management"
		return claims, nil
	}, iam.NewStore(&rdb.RdbManager{Database: db}), map[string]bool{"enabled": true})
	request := func(query string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, auth.MemberVerifyPath, strings.NewReader(query))
		req.Header.Set("Authorization", "Bearer test-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		return rec
	}
	verify := func(tenant string, id uint, generation int64) string {
		t.Helper()
		query := fmt.Sprintf(`{"query":"{ verifyMembership(tenant: \"%s\", membership: \"%d\", generation: \"%d\") }"}`,
			tenant, id, generation)
		return request(query).Body.String()
	}
	require.JSONEq(t, `{"data":{"verifyMembership":true}}`, verify("enabled", activeGrant.ID, 1))
	require.Len(t, queries, 1)
	queryShape := queries[0]
	queries = nil
	absent := verify("enabled", disabledGrant.ID+1, 1)
	require.JSONEq(t, `{"data":{"verifyMembership":false}}`, absent)
	require.Equal(t, []string{queryShape}, queries)
	for _, tc := range []struct {
		name, tenant string
		id           uint
		generation   int64
	}{
		{"inactive", "enabled", inactiveGrant.ID, 1},
		{"generation-mismatch", "enabled", activeGrant.ID, 2},
		{"disabled-tenant", "disabled", disabledGrant.ID, 1},
		{"other-tenant-membership", "enabled", disabledGrant.ID, 1},
		{"absent-tenant", "missing", activeGrant.ID, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queries = nil
			require.Equal(t, absent, verify(tc.tenant, tc.id, tc.generation))
			require.Equal(t, []string{queryShape}, queries)
		})
	}
	require.JSONEq(t, `{"data":{"__type":null}}`,
		request(`{"query":"{ __type(name: \"MembershipVerification\") { name } }"}`).Body.String())
}

func TestMemberVerifyRejectsAnInvalidSignature(t *testing.T) {
	h := MemberVerifyHandler(func(string) (*auth.Claims, error) {
		return nil, errors.New("bad signature")
	}, verifyGrantFunc(func(context.Context, string, auth.MembershipGrant) (bool, error) {
		t.Fatal("invalid JWT reached verification")
		return false, nil
	}), nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, auth.MemberVerifyPath, nil)
	req.Header.Set("Authorization", "Bearer invalid")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}
