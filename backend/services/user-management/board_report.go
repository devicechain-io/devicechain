// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"net/http"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/rs/zerolog/log"
)

// reportPermissions is the part of identity.Manager the board-report operations use.
type reportPermissions interface {
	CreateReportPermission(ctx context.Context, tenant string, owner *auth.Claims) (boardreport.Permission, error)
	IssueReportToken(ctx context.Context, tenant, permission string, recipients []string) (boardreport.Token, error)
	RevokeReportPermission(ctx context.Context, tenant, permission string) (boardreport.Revoked, error)
}

// registerBoardReportHandlers serves the three board-report operations (Preview): record a report
// owner's permission, issue a read-only token against it, revoke it. They are on the INTERNAL mux
// only and answer only the board-report caller's service token.
//
// configured is boardreport.TenantsEnv. When it names no tenant nothing is registered: the paths
// answer 404 like any other.
func registerBoardReportHandlers(configured string, reports reportPermissions) error {
	tenants, err := core.ParseTenantList(boardreport.TenantsEnv, configured)
	if err != nil {
		return err
	}
	if len(tenants) == 0 {
		return nil
	}
	serveBoardReport(tenants, boardreport.CreatePath, boardreport.CreateDocument, "permission", boardreport.CreateInput.Valid,
		&boardreport.Permission{Refusal: boardreport.RefusalNotEnabled},
		func(ctx context.Context, tenant string, in boardreport.CreateInput) (boardreport.Permission, error) {
			validator := Microservice.Readiness.Validator()
			if validator == nil {
				return boardreport.Permission{}, auth.ErrUnauthenticated
			}
			// Validate accepts only an unexpired tenant access token.
			owner, err := validator.Validate(in.OwnerToken)
			if err != nil {
				return boardreport.Permission{Refusal: boardreport.RefusalCaller}, nil
			}
			return reports.CreateReportPermission(ctx, tenant, owner)
		})
	serveBoardReport(tenants, boardreport.TokenPath, boardreport.TokenDocument, "token", boardreport.TokenInput.Valid,
		&boardreport.Token{Refusal: boardreport.RefusalNotEnabled},
		func(ctx context.Context, tenant string, in boardreport.TokenInput) (boardreport.Token, error) {
			return reports.IssueReportToken(ctx, tenant, in.ID, in.Recipients)
		})
	// Taking a right away never depends on the feature being on for the tenant.
	serveBoardReport(tenants, boardreport.RevokePath, boardreport.RevokeDocument, "revoked", boardreport.PermissionInput.Valid,
		nil,
		func(ctx context.Context, tenant string, in boardreport.PermissionInput) (boardreport.Revoked, error) {
			return reports.RevokeReportPermission(ctx, tenant, in.ID)
		})
	log.Info().Int("tenants", len(tenants)).Msg("Board reports are enabled (Preview).")
	return nil
}

// serveBoardReport registers one operation. A tenant that is not in tenants gets notEnabled, before
// the presented owner token or any record is looked at. A nil notEnabled serves every tenant.
func serveBoardReport[T any, R any](tenants map[string]bool, path, document, result string, valid func(T) bool, notEnabled *R,
	execute func(context.Context, string, T) (R, error)) {
	var handler http.Handler = sharelink.PeerFor(sharelink.ServiceValidator(Microservice.Readiness), boardreport.Admits, document, result, valid,
		func(ctx context.Context, in T) (R, error) {
			tenant, ok := core.TenantFromContext(ctx)
			if !ok {
				var none R
				return none, core.ErrNoTenant
			}
			if notEnabled != nil && !tenants[tenant] {
				return *notEnabled, nil
			}
			return execute(ctx, tenant, in)
		})
	internalAuthMux().Handle(path, handler)
}
