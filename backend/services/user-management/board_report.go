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
)

// registerBoardReportHandlers serves notification-management's three board-report operations
// (Preview): record a report owner's permission, issue a read-only token against it, revoke it.
// They are on the INTERNAL mux only and answer only a service token minted for
// notification-management that names report:token.
func registerBoardReportHandlers() {
	serveBoardReport(boardreport.CreatePath, boardreport.CreateDocument, "permission", boardreport.CreateInput.Valid,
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
			return IdentityManager.CreateReportPermission(ctx, tenant, owner)
		})
	serveBoardReport(boardreport.TokenPath, boardreport.TokenDocument, "token", boardreport.PermissionInput.Valid,
		func(ctx context.Context, tenant string, in boardreport.PermissionInput) (boardreport.Token, error) {
			return IdentityManager.IssueReportToken(ctx, tenant, in.ID)
		})
	serveBoardReport(boardreport.RevokePath, boardreport.RevokeDocument, "revoked", boardreport.PermissionInput.Valid,
		func(ctx context.Context, tenant string, in boardreport.PermissionInput) (boardreport.Revoked, error) {
			return IdentityManager.RevokeReportPermission(ctx, tenant, in.ID)
		})
}

func serveBoardReport[T any, R any](path, document, result string, valid func(T) bool, execute func(context.Context, string, T) (R, error)) {
	var handler http.Handler = sharelink.PeerFor(sharelink.ServiceValidator(Microservice.Readiness), boardreport.Admits, document, result, valid,
		func(ctx context.Context, in T) (R, error) {
			tenant, ok := core.TenantFromContext(ctx)
			if !ok {
				var none R
				return none, core.ErrNoTenant
			}
			return execute(ctx, tenant, in)
		})
	internalAuthMux().Handle(path, handler)
}
