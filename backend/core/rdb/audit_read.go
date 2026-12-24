// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/limit"

	"gorm.io/gorm"
)

// AuditEventSearchCriteria selects rows from the audit journal (ADR-019). The
// journal is tenant-scoped by construction, so a read is automatically restricted
// to the caller's tenant; these filters narrow within it.
//
// Rows are only ever appended by the platform and never edited through any API,
// with one deliberate exception worth knowing about when reading results: the
// ADR-077 tenant purge empties `actor` and `entity_label` for a deleted tenant, and
// moves its rows from the token to tenantpurge.RetainedTenant(token, epoch), so they
// read back with both fields blank, and only through a system-context read filtered on
// that key — never through a tenant-scoped read by a later tenant at the same token.
// That is the retention working, not data missing. Every filter is optional except
// pagination — a bounded time range is recommended for a busy tenant.
type AuditEventSearchCriteria struct {
	Pagination
	StartTime *time.Time
	EndTime   *time.Time
	Category  *string // "mutation" | "auth"
	Operation *string // create/update/delete | login/login_failed/refresh
	Actor     *string
	TableName *string
	EntityPK  *string
	// Tenant filters to a single tenant's rows. Meaningful only for an
	// instance-wide (system-context) read such as the admin console — a
	// tenant-scoped read is already restricted to one tenant by the callback.
	Tenant *string
	// VisibleTo opts into read_authority filtering for a journal with that column.
	// A non-nil empty slice includes only unrestricted rows. Set it from verified claims.
	VisibleTo []auth.Authority
}

// AuditEventSearchResults is a page of audit-journal rows, newest first.
type AuditEventSearchResults struct {
	Results    []AuditEvent
	Pagination SearchResultsPagination
}

// AuditEvents returns a page of audit-journal rows matching the criteria,
// ordered newest-first. The read runs through the tenant-scoped RDB, so the
// fail-closed tenant predicate (ADR-015) restricts results to the caller's
// tenant, and the (tenant_id, occurred_time DESC) journal index backs the order.
//
// The journal is core-owned: this package registers the write callback and
// migrates the audit_events table into every service's schema (see audit.go /
// postgres.go), so this one read helper serves any service that wants to expose
// its journal — the service need only add a GraphQL surface over it.
func (rdb *RdbManager) AuditEvents(ctx context.Context, criteria AuditEventSearchCriteria) (*AuditEventSearchResults, error) {
	// Bound the scan input before any SQL or LIKE-pattern construction.
	if criteria.Actor != nil && len(*criteria.Actor) > 256 {
		return nil, limit.Exceeded("actor bytes", len(*criteria.Actor), 256)
	}

	results := make([]AuditEvent, 0)
	pag, err := rdb.FindPage(ctx, &AuditEvent{}, func(result *gorm.DB) *gorm.DB {
		if criteria.VisibleTo != nil {
			result = result.Where("(read_authority IS NULL OR read_authority IN ?)", criteria.VisibleTo)
		}
		if criteria.StartTime != nil {
			result = result.Where("occurred_time >= ?", *criteria.StartTime)
		}
		if criteria.EndTime != nil {
			result = result.Where("occurred_time <= ?", *criteria.EndTime)
		}
		if criteria.Category != nil {
			result = result.Where("category = ?", *criteria.Category)
		}
		if criteria.Operation != nil {
			result = result.Where("operation = ?", *criteria.Operation)
		}
		if criteria.Actor != nil {
			// Partial, case-insensitive match: an actor filter is a free-text
			// search box, so "super" should surface "superuser@…".
			result = result.Where(`actor ILIKE ? ESCAPE '\'`, ContainsPattern(*criteria.Actor))
		}
		if criteria.TableName != nil {
			result = result.Where("table_name = ?", *criteria.TableName)
		}
		if criteria.EntityPK != nil {
			result = result.Where("entity_pk = ?", *criteria.EntityPK)
		}
		if criteria.Tenant != nil {
			result = result.Where("tenant_id = ?", *criteria.Tenant)
		}
		return result
	}, criteria.Pagination, &results)
	if err != nil {
		return nil, err
	}
	return &AuditEventSearchResults{Results: results, Pagination: pag}, nil
}
