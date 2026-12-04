// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

type verifyGrantFunc func(context.Context, string, auth.MembershipGrant) (bool, int64, error)

func (f verifyGrantFunc) VerifyMembershipGrant(ctx context.Context, tenant string, grant auth.MembershipGrant) (bool, int64, error) {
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
			}, verifyGrantFunc(func(_ context.Context, tenant string, grant auth.MembershipGrant) (bool, int64, error) {
				called = true
				require.Equal(t, "tenant-a", tenant)
				require.Equal(t, auth.MembershipGrant{ID: 7, Generation: 2}, grant)
				return false, 3, nil
			}))
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, auth.MemberVerifyPath, strings.NewReader(
				`{"query":"{ verifyMembership(tenant: \"tenant-a\", membership: \"7\", generation: \"2\") { active generation } }"}`))
			req.Header.Set("Authorization", "Bearer test-token")
			h.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code)
			require.Equal(t, tc.status == http.StatusOK, called)
			if called {
				require.JSONEq(t, `{"data":{"verifyMembership":{"active":false,"generation":"3"}}}`, rec.Body.String())
			}
		})
	}
}

func TestMemberVerifyRejectsAnInvalidSignature(t *testing.T) {
	h := MemberVerifyHandler(func(string) (*auth.Claims, error) {
		return nil, errors.New("bad signature")
	}, verifyGrantFunc(func(context.Context, string, auth.MembershipGrant) (bool, int64, error) {
		t.Fatal("invalid JWT reached verification")
		return false, 0, nil
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, auth.MemberVerifyPath, nil)
	req.Header.Set("Authorization", "Bearer invalid")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}
