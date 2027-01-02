// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// THE THIRD INSTRUMENT, AND THE ONLY ONE THAT LOOKS AT THE DATABASE.
//
// `seed` and `verify` are a round trip: they prove every row this tool wrote reads back
// unchanged. `readsweep` is a breadth pass over the served schema: it proves every door
// the platform serves still answers. Both are clients. Neither can answer the question
// this file exists for, and the question is not subtle:
//
//	IS "ONE OF EVERY ENTITY" TRUE?
//
// entities.go is the coverage CLAIM, written as data so a missing entity is an absent
// row somebody can count. But nobody has ever counted it against the thing it claims to
// cover. A table no entity writes to is invisible from the API side by construction —
// there is no query that returns "the rows you did not create" — so the claim has been
// asserted for as long as the tool has existed and checked exactly never.
//
// 🔴 IT IS DERIVED, NOT LISTED, AND THAT IS THE WHOLE POINT. A hand-written list of
// tables to check answers "what did somebody remember", which is the same failure the
// claim already has, one level down. So the set comes from core/tenantpurge, which
// enumerates tenant-scoped tables FROM THE POSTGRES CATALOG — the identical derivation
// the tenant purge trusts to erase a customer's data, chosen for exactly this reason
// there too. A functional area that lands after this file is written is swept without
// anyone remembering it.
//
// 🔴 AND IT DOES NOT RE-EXPRESS THAT DERIVATION. `tenantpurge.Residue` already counts
// this tenant's rows per table, using the SAME predicate the sweep deletes with —
// including the transitive joins, which are the part a re-implementation would get
// subtly wrong and never be told about. Residue omits tables contributing zero rows,
// so the set this file wants is `Actionable()` minus what Residue reported. Writing
// the counting query here instead would create a second source of truth for "which
// rows belong to this tenant", inside the tool whose arc exists to eliminate exactly
// that pattern.
//
// WHAT IT DOES NOT PROVE. That a table holds a row says nothing about whether the row
// is right — `verify` owns that, for the entities it knows. And a table holding rows
// for the seeded tenant does not mean the SEED wrote them: a service writing its own
// bookkeeping under the tenant counts here too. This measures reach, not authorship.

// tableSweepFloor is the smallest number of tenant-scoped tables a real instance can
// have. Measured: 52 on a bootstrapped instance in August 2026.
//
// 🔴 This exists because EVERY OTHER CHECK IN THIS FILE PASSES VACUOUSLY ON AN EMPTY
// PLAN. Zero actionable tables means zero uncovered tables and zero stale exemptions,
// which reads as a perfect result and is in fact a connection to the wrong database, a
// schema that never migrated, or a classifier that returned nothing. tenantpurge's own
// checkSweepable refuses an empty plan for the same reason; this is the same refusal
// one size up, because a plan with four tables in it is not empty and is just as wrong.
const tableSweepFloor = 30

// tableCoverage is one table's verdict.
type tableCoverage struct {
	Table  string
	Class  string
	Rows   int64
	Reason string
}

// tableSweepReport is the full reconciliation. The four buckets are exhaustive and
// disjoint, so `len` of the four always sums to the actionable count — which is what
// lets the report state a total a reader can check rather than a total it asserts.
type tableSweepReport struct {
	Total int
	// Covered: the seed reached it. The everyday case.
	Covered []tableCoverage
	// Uncovered: no row for this tenant, and no exemption. THE FINDING.
	Uncovered []tableCoverage
	// Exempt: no row, and a written reason why that is expected.
	Exempt []tableCoverage
	// Stale: an exemption on a table that now HAS rows. Also a finding, and the
	// counterweight that makes exemptions safe to grant at all — an exemption nobody
	// is watching is a coverage gap with paperwork.
	Stale []tableCoverage
	// Lifted: conditional exemptions dropped for this scan because rows were expected.
	Lifted []liftedExemption
}

func (r tableSweepReport) ok() bool { return len(r.Uncovered) == 0 && len(r.Stale) == 0 }

// reconcileTableCoverage sorts every actionable table into exactly one bucket.
//
// Split out from the database entirely so it can be tested: Classify and Residue need
// a live PostgreSQL catalog, this needs neither, and the bucket boundaries are where
// the interesting mistakes live.
func reconcileTableCoverage(
	actionable []tenantpurge.Entry,
	rows map[string]int64,
	exempt map[string]string,
) tableSweepReport {
	rep := tableSweepReport{Total: len(actionable)}
	for _, e := range actionable {
		name := e.Table.String()
		tc := tableCoverage{
			Table:  name,
			Class:  e.Class.String(),
			Rows:   rows[name],
			Reason: exempt[name],
		}
		_, isExempt := exempt[name]
		switch {
		case tc.Rows > 0 && isExempt:
			rep.Stale = append(rep.Stale, tc)
		case tc.Rows > 0:
			rep.Covered = append(rep.Covered, tc)
		case isExempt:
			rep.Exempt = append(rep.Exempt, tc)
		default:
			rep.Uncovered = append(rep.Uncovered, tc)
		}
	}
	return rep
}

// tableSweepExemptions names tenant-scoped tables the seed is NOT expected to reach,
// keyed by `schema.table`, with the reason it is acceptable.
//
// 🔴 EVERY ENTRY WAS MEASURED, NOT REASONED. The list was shipped EMPTY on purpose and
// the first live drill produced it — because an exemption asserts that a table SHOULD be
// empty, and CI would agree with a wrong one just as readily as a right one. Each reason
// below names the code that writes the table, found by following the writer rather than
// by reading the seed and guessing what it misses.
//
// It is safe to grant these because the Stale bucket makes a wrong exemption fail just as
// loudly as a missing one, in the opposite direction. There is no way to be quietly wrong.
//
// 🔑 A reason amounting to "the seed does not write it" is the finding restated, not an
// exemption, and TestEveryExemptionExplainsItself rejects it. The question each answers
// is: why is it CORRECT for this table to be empty after a tenant has been fully seeded?
type tableSweepArea struct {
	exemptions map[string]string
	conditions map[string]tableSweepCondition
}

var tableSweepExemptionsByArea = map[string]tableSweepArea{
	"ai-inference":            tableSweepExemptionsAiInference,
	"automation":              tableSweepExemptionsAutomation,
	"command-delivery":        tableSweepExemptionsCommandDelivery,
	"dashboard-management":    tableSweepExemptionsDashboardManagement,
	"device-management":       tableSweepExemptionsDeviceManagement,
	"device-state":            tableSweepExemptionsDeviceState,
	"event-processing":        tableSweepExemptionsEventProcessing,
	"notification-management": tableSweepExemptionsNotificationManagement,
	"outbound-connectors":     tableSweepExemptionsOutboundConnectors,
	"update-management":       tableSweepExemptionsUpdateManagement,
	"user-management":         tableSweepExemptionsUserManagement,
}

// Conditions lift the corresponding exemption when the tenant should have rows.
type tableSweepCondition = func(context.Context, *gorm.DB, string) (bool, string, error)

var tableSweepExemptions, tableSweepExemptUnless = joinTableSweepExemptions()

func joinTableSweepExemptions() (map[string]string, map[string]tableSweepCondition) {
	exemptions := make(map[string]string)
	conditions := make(map[string]tableSweepCondition)
	for area, fragment := range tableSweepExemptionsByArea {
		if !streams.IsPlatformArea(area) || len(fragment.exemptions) == 0 {
			panic(fmt.Sprintf("unknown or empty table-sweep exemption area %q", area))
		}
		for table, reason := range fragment.exemptions {
			if !strings.HasPrefix(table, area+".") {
				panic(fmt.Sprintf("table-sweep exemption %q belongs outside area %q", table, area))
			}
			if _, exists := exemptions[table]; exists {
				panic(fmt.Sprintf("duplicate table-sweep exemption %q", table))
			}
			exemptions[table] = reason
		}
		for table, check := range fragment.conditions {
			if _, exists := fragment.exemptions[table]; !exists || check == nil {
				panic(fmt.Sprintf("conditional table-sweep exemption %q has no reason or check", table))
			}
			conditions[table] = check
		}
	}
	return exemptions, conditions
}

// buildingRowsExpected: the seed creates a building, then uploads, publishes and places in
// that order and stops at the first refusal, so a tenant with a building needs the rest too.
func buildingRowsExpected(ctx context.Context, db *gorm.DB, tenant string) (bool, string, error) {
	var found bool
	err := db.WithContext(ctx).Raw(`SELECT EXISTS (SELECT 1 FROM "device-management".buildings WHERE tenant_id = ?)`, tenant).Scan(&found).Error
	return found, "the tenant has a building", err
}

// usageInventoryRowsExpected: sealUsageInventory inserts a seal for day D and, in the same
// transaction, a row for every tenant with a live device that is not mid-purge at cutoff
// D+1 00:00 UTC. So the tenant must hold a row iff some sealed day's cutoff falls after
// the earliest created_at among its live devices.
func usageInventoryRowsExpected(ctx context.Context, db *gorm.DB, tenant string) (bool, string, error) {
	var day *string
	err := db.WithContext(ctx).Raw(`SELECT to_char(min(s.day), 'YYYY-MM-DD')
		FROM "device-management".usage_inventory_seals s
		WHERE (s.day + 1)::timestamp AT TIME ZONE 'UTC' > (
			SELECT min(d.created_at) FROM "device-management".devices d
			WHERE d.tenant_id = ? AND d.deleted_at IS NULL
		)
		AND NOT EXISTS (
			SELECT 1 FROM "device-management".purged_tenants p
			WHERE p.token = ? AND p.completed_at IS NULL
		)`, tenant, tenant).Scan(&day).Error
	if err != nil {
		return false, "", err
	}
	if day == nil {
		return false, "", nil
	}
	return true, "sealed day " + *day + " covers the tenant's live devices", nil
}

// The admission clock can cross midnight after created_at. A stripe on
// the following day can therefore explain a missing boundary-day total.
// The partial installation day and batches committed during a drain can
// have totals before the first published day. Neither proves coverage.
// The trigger counts from the migration itself, which runs the day before
// first_day, so admissions from that installation day on are in scope: a
// broken trigger must not hide behind first_day being tomorrow.
type commandUsageWindow struct {
	SealedThrough, DrainedThrough *time.Time
	FirstAdmission, LastAdmission *time.Time
	FirstTotal, LastStripe        *time.Time
}

func (w commandUsageWindow) expected() (totals, stripes bool) {
	sealed := w.SealedThrough
	closed := sealed
	if w.DrainedThrough != nil && (closed == nil || closed.Before(*w.DrainedThrough)) {
		closed = w.DrainedThrough
	}
	totals = w.FirstTotal != nil && closed != nil && !w.FirstTotal.After(*closed)
	stripes = w.LastStripe != nil && (sealed == nil || w.LastStripe.After(*sealed))
	if sealed != nil && w.FirstAdmission != nil {
		// created_at is read before the INSERT executes and the trigger reads its own
		// clock, so an admission stamped on the boundary day may have been counted on
		// the next one. A later admission therefore proves nothing about the boundary
		// day; it is expected only when no stripe is outstanding to explain its absence.
		totals = totals || w.FirstAdmission.Before(*sealed) || (w.FirstAdmission.Equal(*sealed) && !stripes)
	}
	// Even during a drain a covered admission cannot disappear from both tables.
	if w.LastAdmission != nil && (!totals || closed == nil || w.LastAdmission.After(*closed)) {
		stripes = true
	}
	return totals, stripes
}

// Read the optional drain via the row's JSON representation so the probe
// also works against a baseline whose coverage row predates that column.
func commandUsage(ctx context.Context, db *gorm.DB, tenant string) (commandUsageWindow, error) {
	var w commandUsageWindow
	err := db.WithContext(ctx).Raw(`SELECT c.sealed_through, (to_jsonb(c)->>'drained_through')::date AS drained_through,
		a.first_admission, a.last_admission,
		(SELECT min(day) FROM "command-delivery".tenant_usage_commands WHERE tenant_id = ?) AS first_total,
		(SELECT max(day) FROM "command-delivery".tenant_usage_command_stripes WHERE tenant_id = ?) AS last_stripe
		FROM "command-delivery".usage_command_coverage c
		CROSS JOIN LATERAL (
			SELECT (min(created_at) AT TIME ZONE 'UTC')::date AS first_admission,
				(max(created_at) AT TIME ZONE 'UTC')::date AS last_admission
			FROM "command-delivery".commands
			WHERE tenant_id = ? AND created_at >= ((c.first_day - 1)::timestamp AT TIME ZONE 'UTC')
		) a`, tenant, tenant, tenant).Take(&w).Error
	return w, err
}

func usageCommandsRowsExpected(ctx context.Context, db *gorm.DB, tenant string) (bool, string, error) {
	w, err := commandUsage(ctx, db, tenant)
	totals, _ := w.expected()
	return totals, "a closed UTC day covers accepted commands", err
}

func usageStripesRowsExpected(ctx context.Context, db *gorm.DB, tenant string) (bool, string, error) {
	w, err := commandUsage(ctx, db, tenant)
	_, stripes := w.expected()
	return stripes, "the tenant has admissions awaiting a daily fold", err
}

// liftedExemption records a conditional exemption that was dropped for this scan.
type liftedExemption struct {
	Table string
	Why   string
}

// effectiveExemptions returns the exemptions in force for this scan: the static map minus
// every entry whose condition (for a table actually present in the plan) reports rows
// expected. The static map is never mutated.
func effectiveExemptions(
	ctx context.Context,
	db *gorm.DB,
	tenant string,
	present map[string]bool,
	static map[string]string,
	conds map[string]func(context.Context, *gorm.DB, string) (bool, string, error),
) (map[string]string, []liftedExemption, error) {
	eff := make(map[string]string, len(static))
	for k, v := range static {
		eff[k] = v
	}
	var lifted []liftedExemption
	for table, cond := range conds {
		if !present[table] {
			continue
		}
		if _, ok := eff[table]; !ok {
			continue
		}
		expected, why, err := cond(ctx, db, tenant)
		if err != nil {
			return nil, nil, failWith(exitSetup, "could not evaluate the exemption condition for %s: %w", table, err)
		}
		if expected {
			delete(eff, table)
			lifted = append(lifted, liftedExemption{Table: table, Why: why})
		}
	}
	sort.Slice(lifted, func(i, j int) bool { return lifted[i].Table < lifted[j].Table })
	return eff, lifted, nil
}

func runTableSweep(ctx context.Context, argv []string) error {
	fs := flagSetFor("tablesweep")
	var dsn, tenant string
	fs.StringVar(&dsn, "dsn", "",
		"PostgreSQL connection `string` for the instance database, WITHOUT a password (use PGPASSWORD)")
	fs.StringVar(&tenant, "tenant", "apiprobe", "tenant `token` the seed wrote under")
	deployedFn := bindDeployedAreas(fs)
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	deployed, err := deployedFn()
	if err != nil {
		return err
	}
	if dsn == "" {
		return failWith(exitSetup, "--dsn is required")
	}
	if err := checkDSNCarriesNoPassword(dsn); err != nil {
		return err
	}
	if tenant == "" {
		return failWith(exitSetup, "--tenant may not be empty")
	}

	// Silent logger: gorm's default prints every statement it runs, and the statements
	// here are catalog queries nobody wants and row counts the report states better.
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return failWith(exitSetup, "could not open the instance database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return failWith(exitSetup, "could not reach the instance database: %w", err)
	}
	defer func() { _ = sqlDB.Close() }()
	if err := sqlDB.PingContext(ctx); err != nil {
		return failWith(exitSetup, "could not reach the instance database: %w", err)
	}

	rep, err := awaitTableCoverage(ctx, func(opts *sql.TxOptions) (tableSweepReport, error) {
		var report tableSweepReport
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var err error
			report, err = scanTableCoverage(ctx, tx, tenant, deployed)
			return err
		}, opts)
		return report, err
	})
	if err != nil {
		return err
	}
	for _, a := range deployed.undeployed() {
		fmt.Printf("    not measured: %s - %s; no table of its exists in this database\n", a, notDeployedReason(a))
	}
	printTableSweep(rep, tenant)
	if !rep.ok() {
		return failWith(exitCoverage, "%s", tableSweepFailure(rep))
	}
	return nil
}

// Keep the rig's three-minute budget for the control observer's 30s flush
// and event-processing's partition handover (~50s). Only a complete scan
// can pass. Never pool rows across attempts or retry a failed query.
func awaitTableCoverage(ctx context.Context, scan func(*sql.TxOptions) (tableSweepReport, error)) (tableSweepReport, error) {
	deadline := time.Now().Add(3 * time.Minute)
	for {
		// Residue issues one SELECT per table. Take one snapshot per attempt,
		// closing it before waiting so the next attempt sees new commits.
		rep, err := scan(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil || rep.ok() || !time.Now().Before(deadline) {
			return rep, err
		}
		select {
		case <-ctx.Done():
			return tableSweepReport{}, ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
}

func scanTableCoverage(ctx context.Context, db *gorm.DB, tenant string, deployed deployedAreas) (tableSweepReport, error) {
	plan, err := tenantpurge.Classify(ctx, db)
	if err != nil {
		return tableSweepReport{}, failWith(exitSetup, "could not classify the instance database: %w", err)
	}
	actionable := plan.Actionable()
	if len(actionable) < tableSweepFloor {
		return tableSweepReport{}, failWith(exitSetup,
			"the classifier found only %d tenant-scoped table(s), and a real instance has at least %d.\n"+
				"    Every check below would pass vacuously on a set this small, so this refuses to\n"+
				"    report a result. The usual causes are a connection to the wrong database on the\n"+
				"    right server, or an instance whose migrations have not run.",
			len(actionable), tableSweepFloor)
	}

	// Residue counts THIS tenant's rows per table with the sweep's own predicate, and
	// omits the tables contributing none — so its result is the covered set, and the
	// gap is everything in Actionable() it did not mention.
	//
	// The tenant is live and no purge is running, so the epoch is a stand-in: it locates the
	// rows a purge at this moment would have retained, which is none, and only the retained
	// half of the result reads it. Tables, the only half read here, does not.
	res, err := tenantpurge.Residue(ctx, db, plan, tenant, time.Now().UTC())
	if err != nil {
		return tableSweepReport{}, failWith(exitSetup, "could not count rows for tenant %q: %w", tenant, err)
	}
	rows := make(map[string]int64, len(res.Tables))
	for _, t := range res.Tables {
		rows[t.Table.String()] = t.Rows
	}

	// An area declared undeployed must have no tables: a schema is proof it ran. This is
	// what keeps --deployed-areas from being a way to measure less and call it the same.
	names := make([]string, 0, len(actionable))
	for _, e := range actionable {
		names = append(names, e.Table.String())
	}
	if err := checkUndeployedAreasHaveNoTables(names, deployed); err != nil {
		return tableSweepReport{}, err
	}
	present := make(map[string]bool, len(names))
	for _, n := range names {
		present[n] = true
	}
	eff, lifted, err := effectiveExemptions(ctx, db, tenant, present, tableSweepExemptions, tableSweepExemptUnless)
	if err != nil {
		return tableSweepReport{}, err
	}
	rep := reconcileTableCoverage(actionable, rows, eff)
	rep.Lifted = lifted
	return rep, nil
}

func printTableSweep(rep tableSweepReport, tenant string) {
	fmt.Printf("TABLE SWEEP — tenant %q, %d tenant-scoped table(s)\n", tenant, rep.Total)
	fmt.Printf("    %d covered, %d exempt, %d UNCOVERED, %d STALE exemption(s)\n",
		len(rep.Covered), len(rep.Exempt), len(rep.Uncovered), len(rep.Stale))
	for _, l := range rep.Lifted {
		fmt.Printf("    exemption lifted: %s - %s, so it must hold a row\n", l.Table, l.Why)
	}
}

func tableSweepFailure(rep tableSweepReport) string {
	var b strings.Builder
	if n := len(rep.Uncovered); n > 0 {
		fmt.Fprintf(&b, "%d of %d tenant-scoped table(s) hold no row for the seeded tenant:\n",
			n, rep.Total)
		for _, tc := range sorted(rep.Uncovered) {
			fmt.Fprintf(&b, "    %-56s %s\n", tc.Table, tc.Class)
		}
		b.WriteString(
			"\n  \"One of every entity\" is not true of this instance. Two ways to make it true,\n" +
				"  and they are not interchangeable:\n\n" +
				"    1. EXTEND THE SEED in entities.go so the table gets a row. This is the answer\n" +
				"       whenever the table belongs to something a tenant can create through the API,\n" +
				"       and it is the answer that widens what the upgrade drill can see.\n" +
				"    2. ADD AN EXEMPTION to tableSweepExemptions in tablesweep_area_*.go. Explain why the table is\n" +
				"       legitimately empty. A reason amounting to \"the seed does not write it\" is the\n" +
				"       finding restated, not an exemption.\n")
	}
	if n := len(rep.Stale); n > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%d exemption(s) name a table that now HOLDS rows:\n", n)
		for _, tc := range sorted(rep.Stale) {
			fmt.Fprintf(&b, "    %-56s %d row(s)\n        exempted because: %s\n",
				tc.Table, tc.Rows, tc.Reason)
		}
		b.WriteString(
			"\n  Delete those entries. An exemption is a standing statement that a table SHOULD be\n" +
				"  empty; once it is not, the statement is false and nobody is watching it. This is\n" +
				"  the counterweight that makes granting exemptions safe, so it is a failure rather\n" +
				"  than a note.\n")
	}
	return b.String()
}

func sorted(in []tableCoverage) []tableCoverage {
	out := append([]tableCoverage(nil), in...)
	sort.Slice(out, func(i, j int) bool { return out[i].Table < out[j].Table })
	return out
}

// checkDSNCarriesNoPassword refuses a connection string with the password in it.
//
// 🔴 REFUSED RATHER THAN REDACTED, and the difference is the whole point. A password on
// argv is readable by any process on the machine through /proc/<pid>/cmdline for as long
// as this runs, and it is one `set -x` away from a CI step log that anyone with
// repository read can fetch for ninety days. Redacting it from THIS tool's error
// messages would address neither, while looking like it had.
//
// There is no cost to refusing, which is why it can be a hard rule: the driver reads
// PGPASSWORD. Measured against a real PostgreSQL 17, three ways, because "the library
// probably supports the libpq variables" is exactly the assumption that would leave the
// tool silently connecting as a passwordless user if it were wrong — no password at all
// FAILS, the correct PGPASSWORD with a bare DSN CONNECTS, and a wrong PGPASSWORD FAILS.
// The middle case alone would have passed with the variable being ignored and trust
// authentication doing the work.
func checkDSNCarriesNoPassword(dsn string) error {
	const guidance = "Pass it in PGPASSWORD instead: a password on the command line is readable " +
		"by\n    any local process through /proc, and survives in whatever log captured the command."

	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return failWith(exitSetup, "--dsn is not a valid connection URL: %w", err)
		}
		if _, set := u.User.Password(); set {
			return failWith(exitSetup, "--dsn carries a password.\n    %s", guidance)
		}
		return nil
	}
	// The key=value form. `password=` is the only spelling libpq accepts for it.
	for _, field := range strings.Fields(dsn) {
		if strings.HasPrefix(field, "password=") {
			return failWith(exitSetup, "--dsn carries a password.\n    %s", guidance)
		}
	}
	return nil
}
