// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package purge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-user-management/iam"
)

// Relational erases a tenant from a Postgres database, across every functional area's
// schema in it.
//
// It serves BOTH clusters — the relational store, where every area except
// event-management shares a database, and the telemetry store, where event-management is
// alone in another — because they differ only in the connection and the ledger name: the
// classification, the delete order and the residual scan are identical, both being one
// database with one owning role and one catalog that answers for all of it. That is why the name is a parameter rather than a
// constant, and why the handle is an interface rather than the owned-database manager.
//
// The telemetry store's two apparent special cases are both handled a layer down, in
// core/tenantpurge, and deliberately not here. Its hypertables are ordinary tables to the
// catalog, so a DELETE on the parent reaches every chunk including the compressed ones.
// Its continuous aggregate keeps a physical copy of its rows that no schema scan can see;
// that materialization is admitted to the plan by name from the aggregate catalog, so it
// is classified and swept like any other table rather than being a step this file knows
// to run. See Telemetry for what genuinely IS different about that store.
type Relational struct {
	name                 string
	db                   Database
	pre                  func(tenant string) tenantpurge.Precondition
	witnessDownloadFence bool
	// drainSends is set where claims enforcement is compiled in: only then can
	// command-delivery hold open sends.
	drainSends bool
}

// NewRelational builds the store for a database. name keys the ledger and is persisted.
//
// pre builds the check run inside the sweep's own transaction, for the tenant being
// erased; it may be nil. Supplying one is what
// makes the lifecycle interlock un-raceable rather than merely checked-recently, so the
// relational cluster — the one whose sweep can erase every area at once — always gets it.
// The telemetry cluster cannot: iam_tenants is in the other database, so nothing there can
// read the lifecycle under the deleting transaction's snapshot. That store's interlock is
// the coordinator's re-read alone, and saying so is better than implying otherwise.
func NewRelational(name string, db Database,
	pre func(tenant string) tenantpurge.Precondition) *Relational {
	return &Relational{name: name, db: db, pre: pre, drainSends: control.Enforced}
}

func (r *Relational) Name() string { return r.name }

// Erase classifies the database, deletes the tenant's rows, and reads back whether any
// remain.
//
// # The plan is rebuilt on every tenant's pass
//
// Classification is a snapshot of the catalog, and migrations append normally now, so a
// plan held across a deploy that added a table would simply never sweep it — and nothing
// would say so, because the fail-closed check inspects the plan rather than the database.
// Two catalog reads against a table count in the tens is not a cost worth optimising into
// a silent retention bug.
//
// It is per TENANT, not per pass, because that is where the call sits — with N tenants
// purging at once a pass classifies N times identically. Hoisting it to the pass would
// need either a stage in the Store interface or a plan handed across it, and both are
// worse than the two queries they save while N is the 0 or 1 it is in practice.
//
// # A residual row is a failure, not a deferral
//
// The two are recorded differently on purpose. A deferral is data this mechanism does not
// erase and will not erase until someone builds something. A residual row is data it DID
// erase which came back — which means a writer is still live for a tenant whose access
// was cut, i.e. one of the resurrection vectors ADR-077 catalogues. That is transient by
// nature: the next pass sweeps it again, and the settle window will not let the purge
// complete until a pass finds nothing. So it is returned as an error, which is what the
// ledger records as retryable.
func (r *Relational) Erase(ctx context.Context, tenant string, epoch time.Time) (Outcome, error) {
	db := r.handle(ctx)

	plan, err := tenantpurge.Classify(ctx, db)
	if err != nil {
		return Outcome{}, fmt.Errorf("classifying %s: %w", r.name, err)
	}

	attrprotocol.RegisterPurge(plan)
	plan.WitnessDownloadFence = r.witnessDownloadFence

	var pre tenantpurge.Precondition
	if r.pre != nil {
		pre = r.pre(tenant)
	}

	// Open command sends end before the fence, which would refuse their end.
	if r.drainSends && hasDispatchReservations(plan) {
		if err := controljournal.CloseDeliveryForDeletion(db, tenant, deletedTenant(tenant, pre)); err != nil {
			return Outcome{}, fmt.Errorf("closing command delivery in %s: %w", r.name, err)
		}
	}

	// 🔴 PLANT THE FENCE BEFORE SWEEPING, IN ITS OWN COMMITTED TRANSACTION. Every pass
	// plants; the insert is idempotent. Doing it here rather than inside the sweep is
	// what makes the sweep converge instead of racing: a fence that became visible only
	// when the delete committed would stop no writer the delete had not already caught,
	// and each pass would find fresh rows from the last. Doing it before CLASSIFYING
	// would be wrong in the other direction — the plan is what says which schemas are
	// functional areas and therefore where a fence has to land.
	if _, err := tenantpurge.PlantFence(ctx, db, plan, tenant, epoch, time.Now().UTC(), pre); err != nil {
		return Outcome{}, fmt.Errorf("fencing %s: %w", r.name, err)
	}

	swept, err := tenantpurge.Sweep(ctx, db, plan, tenant, epoch, pre)
	var hold *tenantpurge.SweepHold
	if errors.As(err, &hold) {
		return Outcome{Deferred: append(deferrals(swept), hold.Error())}, nil
	}
	if err != nil {
		return Outcome{}, fmt.Errorf("sweeping %s: %w", r.name, err)
	}

	out := Outcome{Rows: swept.Rows, Deferred: deferrals(swept)}

	residue, err := tenantpurge.Residue(ctx, db, plan, tenant, epoch)
	if err != nil {
		return out, fmt.Errorf("residual scan of %s: %w", r.name, err)
	}
	if residue.Rows > 0 {
		return out, fmt.Errorf("%d row(s) still identify as %q in %s after the sweep (%s) — "+
			"something is still writing for a tenant whose access was cut",
			residue.Rows, tenant, r.name, describe(residue))
	}

	// 🔴 A DIFFERENT FAILURE, WITH A DIFFERENT CAUSE, SO IT GETS ITS OWN SENTENCE. Rows
	// coming back means a writer is still live and the next pass will collect them. Rows
	// still carrying an identifier in a RETAINED table means the redaction did not do
	// what the deletion record is about to certify — the tenant's people are still named
	// in a journal kept past their erasure. Reporting that as "something is still
	// writing" would send an operator looking for a service to stop.
	if err := retainedError(r.name, tenant, residue); err != nil {
		return out, err
	}
	return out, nil
}

func hasDispatchReservations(plan *tenantpurge.Plan) bool {
	return slices.ContainsFunc(plan.Entries, func(e tenantpurge.Entry) bool {
		return e.Table.Schema == "command-delivery" && e.Table.Name == "command_dispatch_reservations"
	})
}

// deletedTenant runs the sweep's precondition and reads the incarnation of the
// tenant being deleted, both in the caller's transaction.
func deletedTenant(tenant string, pre tenantpurge.Precondition) func(*gorm.DB) (uint, error) {
	return func(tx *gorm.DB) (uint, error) {
		if pre == nil {
			return 0, fmt.Errorf("closing command delivery for %q needs the tenant's lifecycle check", tenant)
		}
		if err := pre(tx); err != nil {
			return 0, err
		}
		var row iam.Tenant
		if err := tx.Select("id").Where("token = ?", tenant).Take(&row).Error; err != nil {
			return 0, fmt.Errorf("reading the incarnation of %q: %w", tenant, err)
		}
		return row.ID, nil
	}
}

// retainedError turns a residual scan's retained count into the store's refusal, or nil.
//
// It is a named function so the decision can be exercised without a database, and the
// path through Erase is driven separately in the purge drill — where a trigger holds the
// redaction off so the scan really does find a row still naming someone. An earlier
// version of this comment claimed that condition could not be produced on demand; it can,
// and a branch whose only test would have been a race is exactly the kind of thing that
// claim protects.
//
// The sentence is deliberately not the residual one. Rows coming BACK means a writer is
// still live and the next pass collects them. A retained row that still NAMES someone
// means the redaction did not do what the deletion record is about to certify, and
// telling an operator "something is still writing" sends them looking for a service to
// stop.
func retainedError(store, tenant string, res tenantpurge.Result) error {
	kept := res.Retained()
	if kept == 0 {
		return nil
	}
	return fmt.Errorf("%d retained row(s) in %s still name someone or are still filed under %q "+
		"after it was erased (%s) — the journal is kept as the evidence of the deletion, and it may "+
		"not keep the identifiers the deletion was of, nor stay readable by a later tenant created "+
		"with the same token", kept, store, tenant, describeRetained(res))
}

// handle returns a gorm handle in the system context.
//
// The system context is what the fail-closed tenant callback requires for a query that
// carries no tenant, and every statement here is exactly that: the sweep names the tenant
// in its own predicate rather than inheriting one, because it has to reach tables the
// callback does not recognise (event-processing's projections key the tenant as a plain
// column) and tables belonging to no tenant at all.
func (r *Relational) handle(ctx context.Context) *gorm.DB {
	return r.db.DB(core.WithSystemContext(ctx))
}

// deferrals turns a plan's deferred tables into the sentences the ledger carries. The
// registry's reason is the sentence — it was written to be read by someone deciding
// whether an erasure claim can be made, which is this exact reader.
func deferrals(res tenantpurge.Result) []string {
	out := make([]string, 0, len(res.Deferred))
	for _, e := range res.Deferred {
		out = append(out, fmt.Sprintf("%s: %s", e.Describe(), e.Reason))
	}
	return out
}

// describeRetained renders the tables whose retained rows still carry an identifier. It
// is separate from describe for the same reason the counts are: the two lists answer
// different questions and a reader given one under the other's heading is misdirected.
func describeRetained(res tenantpurge.Result) string {
	parts := make([]string, 0, len(res.Redacted))
	for _, t := range res.Redacted {
		parts = append(parts, fmt.Sprintf("%s=%d", t.Describe(), t.Rows))
	}
	if len(parts) == 0 {
		return "no table named them, which should be impossible"
	}
	return strings.Join(parts, ", ")
}

// describe renders a residual scan's tables for an error message. A count alone tells an
// operator a purge is stuck without telling them where to look.
func describe(res tenantpurge.Result) string {
	parts := make([]string, 0, len(res.Tables))
	for _, t := range res.Tables {
		parts = append(parts, fmt.Sprintf("%s=%d", t.Describe(), t.Rows))
	}
	if len(parts) == 0 {
		return "no table named them, which should be impossible"
	}
	return strings.Join(parts, ", ")
}
