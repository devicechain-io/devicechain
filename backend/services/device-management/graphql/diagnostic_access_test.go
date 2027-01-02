// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

type auditSession struct {
	model.PrincipalStandingChecker
	revoked string
	err     error
}

func (s *auditSession) PrincipalSessionStanding(_ context.Context, pairs []model.PrincipalSession, required []string) (map[model.PrincipalSession]bool, error) {
	return map[model.PrincipalSession]bool{pairs[0]: !slices.Contains(required, s.revoked)}, s.err
}

func TestDiagnosticAuditVisibilityBeforePaging(t *testing.T) {
	c := person(auth.AuditRead, auth.DeviceRead, auth.DiagnosticRead)
	c.Tenant, c.SessionID = "acme", "sample-session"
	ctx, api := fleetWireCtx(t, c)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
	require.NoError(t, db.Exec("ALTER TABLE audit_events ADD COLUMN read_authority text").Error)
	require.NoError(t, rdb.RegisterAuditJournal(db))
	peer := &auditSession{}
	api.PrincipalStanding = peer
	api.DiagnosticsPreview = config.DiagnosticsPreview{CrashFiles: true, RequestedLogs: true}
	require.NoError(t, api.RDB.RecordAuthEvent(ctx, rdb.AuditOpLogin, c.Username, c.Tenant))
	target := model.DiagnosticTarget{DeviceID: 7, RequestID: "sample-request", SizeBytes: 42}
	require.NoError(t, api.AuthorizeDiagnosticRead(ctx, target, model.CrashDownload))
	require.ErrorIs(t, api.AuthorizeDiagnosticRequest(ctx, target), auth.ErrForbidden)
	const page = `{auditEvents(criteria:{pageNumber:1,pageSize:1,category:"diagnostic"}){
		results{operation} pagination{totalRecords}}}`
	check := func(query, want string) {
		t.Helper()
		data, errs := execFleet(t, ctx, query, nil)
		require.Empty(t, errs)
		require.JSONEq(t, want, string(data))
	}
	const hidden = `{"auditEvents":{"results":[],"pagination":{"totalRecords":0}}}`
	check(page, `{"auditEvents":{"results":[{"operation":"log.request"}],"pagination":{"totalRecords":2}}}`)
	for _, a := range []string{"audit:read", "device:read", "diagnostic:read"} {
		peer.revoked = a
		check(page, hidden)
	}
	peer.revoked = ""
	peer.err = errors.New("peer unreachable")
	check(page, hidden)
	peer.err = nil
	c.Authorities = []string{"*", "diagnostic:request"}
	check(page, hidden)
	check(strings.Replace(page, `,category:"diagnostic"`, "", 1),
		`{"auditEvents":{"results":[{"operation":"login"}],"pagination":{"totalRecords":1}}}`)
}
