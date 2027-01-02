// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package auditstream captures the instance-wide user-management journal, encodes it and sends it
// to one destination the operator approved. Nothing starts it yet.
package auditstream

import (
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
)

// Keep the wire allowlist independent of additions to the journal.
type event struct {
	ID           string    `json:"id"`
	OccurredTime time.Time `json:"occurredTime"`
	Tenant       *string   `json:"tenant"`
	Category     string    `json:"category"`
	Operation    string    `json:"operation"`
	Table        string    `json:"table"`
	RowsAffected int64     `json:"rowsAffected"`
	Actor        string    `json:"actor,omitempty"`
}

func exportEvent(row *rdb.AuditEvent, includeActors bool) event {
	e := event{
		ID:           strconv.FormatUint(uint64(row.ID), 10),
		OccurredTime: row.OccurredTime.UTC(),
		Category:     row.Category,
		Operation:    row.Operation,
		Table:        row.TableName,
		RowsAffected: row.RowsAffected,
	}

	// Releasing the token lets another tenant claim it. Even with consent,
	// suppress any surviving actor on a partially redacted retained row.
	if strings.Contains(row.TenantId, tenantpurge.RetainedSeparator) {
		return e
	}
	// A failed tenant selection records what the caller typed.
	if row.Operation != rdb.AuditOpLoginFailed && core.ValidateToken(row.TenantId) == nil {
		e.Tenant = &row.TenantId
	}

	// A failed login's actor can be raw caller input. New auth operations
	// carry metadata only until their attribution has been reviewed.
	verifiedLogin := row.Operation == rdb.AuditOpLogin || row.Operation == rdb.AuditOpSsoLogin
	if includeActors && (row.Category == rdb.AuditCategoryMutation ||
		(row.Category == rdb.AuditCategoryAuth && verifiedLogin)) {
		e.Actor = row.Actor
	}
	return e
}
