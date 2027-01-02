// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// DiagnosticTarget takes only server metadata. Use the opaque request ID and
// verified size when known, leaving them zero for a device listing.
type DiagnosticTarget struct {
	DeviceID  uint
	RequestID string
	SizeBytes int64
}

type DiagnosticReadAction string

const (
	CrashList     DiagnosticReadAction = "crash.list"
	CrashPreview  DiagnosticReadAction = "crash.preview"
	CrashDownload DiagnosticReadAction = "crash.download"
	LogList       DiagnosticReadAction = "log.list"
	LogPreview    DiagnosticReadAction = "log.preview"
	LogDownload   DiagnosticReadAction = "log.download"
)

// AuthorizeDiagnosticRead must run for each device list, preview and download,
// immediately before access. Callers resolve the target under tenant scope.
func (api *Api) AuthorizeDiagnosticRead(ctx context.Context, target DiagnosticTarget, action DiagnosticReadAction) error {
	var enabled bool
	switch action {
	case CrashList, CrashPreview, CrashDownload:
		enabled = api.DiagnosticsPreview.CrashFiles
	case LogList, LogPreview, LogDownload:
		enabled = api.DiagnosticsPreview.RequestedLogs
	default:
		action = "unknown"
	}
	allowed := enabled && api.diagnosticStanding(ctx, auth.DiagnosticRead)
	return api.auditDiagnosticDecision(ctx, target, string(action), allowed)
}

// AuthorizeDiagnosticRequest checks one device before asking it for logs.
func (api *Api) AuthorizeDiagnosticRequest(ctx context.Context, target DiagnosticTarget) error {
	allowed := api.DiagnosticsPreview.RequestedLogs && api.diagnosticStanding(ctx, auth.DiagnosticRequest, auth.CommandWrite)
	return api.auditDiagnosticDecision(ctx, target, "log.request", allowed)
}

// CanReadDiagnosticAudit controls inclusion in an audit query. Asking this
// question must not itself generate another journal row.
func (api *Api) CanReadDiagnosticAudit(ctx context.Context) bool {
	return (api.DiagnosticsPreview.CrashFiles || api.DiagnosticsPreview.RequestedLogs) &&
		api.diagnosticStanding(ctx, auth.DiagnosticRead, auth.AuditRead)
}

func (api *Api) diagnosticStanding(ctx context.Context, grant auth.Authority, extra ...auth.Authority) bool {
	tenant, ok := core.TenantFromContext(ctx)
	c, signed := auth.ClaimsFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || !signed || c.Tenant != tenant ||
		auth.Authorize(ctx, grant) != nil || auth.Authorize(ctx, auth.DeviceRead) != nil {
		return false
	}
	required := []string{string(grant), string(auth.DeviceRead)}
	for _, a := range extra {
		if auth.Authorize(ctx, a) != nil {
			return false
		}
		required = append(required, string(a))
	}
	who := PrincipalSession{Principal: c.Username, Sid: string(c.SessionID)}
	allowed, answered := api.OutcomeStarterStanding(ctx, who, required)
	return answered && allowed
}

// The journal records the authorization decision, before any bytes or commands
// leave the service. A failed append must never release an authorization.
func (api *Api) auditDiagnosticDecision(ctx context.Context, target DiagnosticTarget, action string, allowed bool) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
		return auth.ErrForbidden
	}
	outcome := "refused"
	if allowed {
		outcome = "allowed"
	}
	row := rdb.RestrictedAuditEvent{
		ReadAuthority: auth.DiagnosticRead,
		AuditEvent: rdb.AuditEvent{
			TenantId:     tenant,
			OccurredTime: time.Now().UTC(),
			Category:     "diagnostic",
			Operation:    action,
			TableName:    "devices",
			EntityPK:     strconv.FormatUint(uint64(target.DeviceID), 10),
			EntityLabel:  fmt.Sprintf("request=%s outcome=%s bytes=%d", target.RequestID, outcome, target.SizeBytes),
		},
	}
	if c, ok := auth.ClaimsFromContext(ctx); ok {
		row.Actor = c.Username
	}
	// A customer-scoped refusal still needs a journal insert. Strip claims
	// only for this append, retaining the tenant stamp and verified actor.
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), FleetStandingTimeout)
	defer cancel()
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		write = auth.WithClaims(write, nil)
	}
	if err := api.RDB.DB(write).Create(&row).Error; err != nil {
		return fmt.Errorf("record diagnostic decision: %w", err)
	}
	if !allowed {
		return auth.ErrForbidden
	}
	return ctx.Err()
}
