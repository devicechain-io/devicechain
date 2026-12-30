// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// seekDeviceEvents makes a page of ONE DEVICE's base events read that device's rows only. It
// wraps the page query (LIMIT/OFFSET already queued on db) as
//
//	SELECT * FROM (
//	  SELECT * FROM events WHERE <all filters>
//	  ORDER BY occurred_time DESC FETCH FIRST <offset+limit> ROWS WITH TIES
//	) AS events ORDER BY occurred_time DESC, event_id DESC LIMIT <limit> OFFSET <offset>
//
// and returns any other read unchanged. The rows are the same: WITH TIES keeps every event
// sharing the last instant, so the event_id tiebreak outside chooses among all of them.
//
// 🔴 WHY: asked for (occurred_time, event_id) in one step, Postgres may prefer events_pkey,
// which gives that order without a sort, and check the device row by row. For a device quiet
// for a while that reads every newer event of the tenant. Whether it does is a guess from
// statistics that changes with the plan mode and the TimescaleDB version. The inner query asks
// for occurred_time alone, which idx_events_tenant_device_time gives as well and with the
// device as an index condition, so the key has no advantage left. A wider index (event_id
// appended) does not do this: the planner still walks the key when it believes the device has
// many rows.
//
// A read that also tests the event's anchors (an anchor filter, or a scoped caller's rule) keeps
// the plain form: its cost is that join's, and an inner limit changes how the join is planned.
//
// The outer statement stays on Event, so the tenant callback applies to it as it does to the
// inner one. SQLite, the unit tests' store, has no WITH TIES and keeps the plain form.
func seekDeviceEvents(db *gorm.DB, mdl rdb.Sortable, criteria EventSearchCriteria) *gorm.DB {
	if _, base := mdl.(*Event); !base || criteria.DeviceToken == nil || hasAnchor(criteria) || db.Dialector.Name() != "postgres" {
		return db
	}
	if _, scoped := auth.ScopeFromContext(db.Statement.Context); scoped {
		return db
	}
	// A scope, because the LIMIT is itself a queued scope (rdb.Paginate) that this must follow.
	return db.Scopes(func(db *gorm.DB) *gorm.DB {
		page, ok := db.Statement.Clauses["LIMIT"].Expression.(clause.Limit)
		if !ok || page.Limit == nil {
			return db
		}
		inner := db.Session(&gorm.Session{NewDB: true}).Model(&Event{}).Order("events.occurred_time DESC").
			Clauses(fetchWithTies(int64(page.Offset) + int64(*page.Limit)))
		if where, ok := db.Statement.Clauses["WHERE"]; ok {
			inner.Statement.Clauses["WHERE"] = where
			delete(db.Statement.Clauses, "WHERE")
		}
		return db.Table("(?) AS events", inner)
	})
}

// fetchWithTies is a LIMIT clause that also returns the rows tied with the last one.
type fetchWithTies int64

func (fetchWithTies) Name() string { return "LIMIT" }

func (n fetchWithTies) Build(b clause.Builder) {
	_, _ = b.WriteString("FETCH FIRST ")
	b.AddVar(b, int64(n))
	_, _ = b.WriteString(" ROWS WITH TIES")
}

func (n fetchWithTies) MergeClause(c *clause.Clause) {
	c.Name = "" // Build writes the keywords itself, as clause.Limit does
	c.Expression = n
}
