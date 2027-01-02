// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

type diagnosticStanding struct {
	PrincipalStandingChecker
	t       *testing.T
	calls   int
	logout  bool
	revoked string
	err     error
}

func (s *diagnosticStanding) PrincipalSessionStanding(ctx context.Context, pairs []PrincipalSession, required []string) (map[PrincipalSession]bool, error) {
	s.calls++
	tenant, ok := core.TenantFromContext(ctx)
	require.True(s.t, ok)
	require.Equal(s.t, "sample", tenant)
	who := PrincipalSession{Principal: "person@example.invalid", Sid: "sample-session"}
	require.Equal(s.t, []PrincipalSession{who}, pairs)
	live := !s.logout && !slices.Contains(required, s.revoked)
	return map[PrincipalSession]bool{who: live}, s.err
}

func diagnosticAccessFixture(t *testing.T) (context.Context, *Api, *diagnosticStanding) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
	require.NoError(t, db.Exec("ALTER TABLE audit_events ADD COLUMN read_authority text").Error)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterAuditJournal(db))
	api := NewApi(&rdb.RdbManager{Database: db})
	checker := &diagnosticStanding{t: t}
	api.PrincipalStanding = checker
	api.DiagnosticsPreview = config.DiagnosticsPreview{CrashFiles: true, RequestedLogs: true}
	c := &auth.Claims{
		Tenant: "sample", Username: "person@example.invalid", SessionID: "sample-session", TokenType: auth.TokenTypeAccess,
		Authorities: []string{"audit:read", "device:read", "diagnostic:read", "diagnostic:request", "command:write"},
	}
	ctx := core.WithTenant(auth.WithClaims(context.Background(), c), c.Tenant)
	return ctx, api, checker
}

func TestDiagnosticRechecksStanding(t *testing.T) {
	ctx, api, peer := diagnosticAccessFixture(t)
	target := DiagnosticTarget{DeviceID: 7, RequestID: "sample-request", SizeBytes: 42}
	read := func() error { return api.AuthorizeDiagnosticRead(ctx, target, CrashDownload) }
	ask := func() error { return api.AuthorizeDiagnosticRequest(ctx, target) }
	require.NoError(t, read())
	peer.logout = true
	require.ErrorIs(t, read(), auth.ErrForbidden, "logout between downloads")
	var rows []rdb.AuditEvent
	require.NoError(t, api.RDB.DB(ctx).Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	for i, row := range rows {
		require.Equal(t, "person@example.invalid", row.Actor)
		require.Equal(t, "sample", row.TenantId)
		require.Equal(t, "7", row.EntityPK)
		require.False(t, row.OccurredTime.IsZero())
		require.Equal(t, "crash.download", row.Operation)
		require.Equal(t, []string{"request=sample-request outcome=allowed bytes=42", "request=sample-request outcome=refused bytes=42"}[i], row.EntityLabel)
	}
	peer.logout = false
	for _, grant := range []string{"device:read", "diagnostic:read"} {
		peer.revoked = grant
		require.ErrorIs(t, read(), auth.ErrForbidden, grant)
	}
	peer.revoked = "diagnostic:read"
	require.NoError(t, ask())
	for _, grant := range []string{"device:read", "diagnostic:request", "command:write"} {
		peer.revoked = grant
		require.ErrorIs(t, ask(), auth.ErrForbidden, grant)
	}
	peer.revoked = ""
	peer.err = errors.New("peer unreachable")
	require.ErrorIs(t, read(), auth.ErrForbidden)
	require.ErrorIs(t, ask(), auth.ErrForbidden)
	require.Equal(t, 10, peer.calls)
	api.PrincipalStanding = nil
	require.ErrorIs(t, read(), auth.ErrForbidden)
}

func TestDiagnosticPersonalAccess(t *testing.T) {
	ctx, api, peer := diagnosticAccessFixture(t)
	base, _ := auth.ClaimsFromContext(ctx)
	target := DiagnosticTarget{DeviceID: 7}
	cases := map[string]func(*auth.Claims){
		"customer":  func(c *auth.Claims) { c.ScopeAnchors = []string{"customer:sample"} },
		"service":   func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		"superuser": func(c *auth.Claims) { c.ActingAsSuperuser = true },
		"agent":     func(c *auth.Claims) { c.ClientId = "sample-agent" },
		"wildcard":  func(c *auth.Claims) { c.Authorities = []string{"*"} },
		"no device": func(c *auth.Claims) { c.Authorities = c.Authorities[2:] },
		"tenant":    func(c *auth.Claims) { c.Tenant = "other" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			c := *base
			change(&c)
			caller := auth.WithClaims(ctx, &c)
			require.ErrorIs(t, api.AuthorizeDiagnosticRead(caller, target, CrashList), auth.ErrForbidden)
			require.ErrorIs(t, api.AuthorizeDiagnosticRequest(caller, target), auth.ErrForbidden)
		})
	}
	require.Zero(t, peer.calls)
	var rows []rdb.AuditEvent
	require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
	require.Len(t, rows, 2*len(cases))
	for _, row := range rows {
		require.Contains(t, row.EntityLabel, "outcome=refused")
	}
}

func TestDiagnosticSwitchesAndGrants(t *testing.T) {
	ctx, api, peer := diagnosticAccessFixture(t)
	target := DiagnosticTarget{DeviceID: 7}
	api.DiagnosticsPreview = config.DiagnosticsPreview{}
	require.ErrorIs(t, api.AuthorizeDiagnosticRead(ctx, target, CrashList), auth.ErrForbidden)
	require.ErrorIs(t, api.AuthorizeDiagnosticRequest(ctx, target), auth.ErrForbidden)
	api.DiagnosticsPreview.CrashFiles = true
	require.ErrorIs(t, api.AuthorizeDiagnosticRead(ctx, target, LogDownload), auth.ErrForbidden)
	require.ErrorIs(t, api.AuthorizeDiagnosticRequest(ctx, target), auth.ErrForbidden)
	require.NoError(t, api.AuthorizeDiagnosticRead(ctx, target, CrashList))
	api.DiagnosticsPreview = config.DiagnosticsPreview{RequestedLogs: true}
	require.ErrorIs(t, api.AuthorizeDiagnosticRead(ctx, target, CrashList), auth.ErrForbidden)
	require.NoError(t, api.AuthorizeDiagnosticRead(ctx, target, LogPreview))
	c, _ := auth.ClaimsFromContext(ctx)
	c.Authorities = []string{"device:read", "diagnostic:request"}
	require.ErrorIs(t, api.AuthorizeDiagnosticRequest(ctx, target), auth.ErrForbidden)
	c.Authorities = append(c.Authorities, "command:write")
	require.NoError(t, api.AuthorizeDiagnosticRequest(ctx, target))
	require.ErrorIs(t, api.AuthorizeDiagnosticRead(ctx, target, LogPreview), auth.ErrForbidden)
	c.Authorities = []string{"device:read", "diagnostic:read", "command:write"}
	require.ErrorIs(t, api.AuthorizeDiagnosticRequest(ctx, target), auth.ErrForbidden)
	require.Equal(t, 3, peer.calls)
	require.NoError(t, api.RDB.DB(ctx).Migrator().DropTable(&rdb.AuditEvent{}))
	require.Error(t, api.AuthorizeDiagnosticRead(ctx, target, LogList))
}
