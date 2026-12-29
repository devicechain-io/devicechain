// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ProblemAdoptionKey indicates that the supplied key does not match the project.
const ProblemAdoptionKey = "project adoption key mismatch"

// ActivateAdoption requires an exclusive offline rollout. The caller must
// prevent deployments during the operation. offline must check the live
// workload inventory, including draining pods, and fail closed on errors.
func (d InstallDatabases) ActivateAdoption(ctx context.Context, project, key string, offline func(context.Context) bool) DatabaseReport {
	return d.run(ctx, Prepared, &adoptionCheck{project: project, key: key, activate: true, offline: offline})
}

// VerifyAdoption never creates fixtures or enables policies. It compares
// actual visible plans with the owner's inventory, including on an empty site.
func (d InstallDatabases) VerifyAdoption(ctx context.Context, project, key string) DatabaseReport {
	return d.run(ctx, Prepared, &adoptionCheck{project: project, key: key})
}

// VerifyAdoptionOffline is the installer's final proof. Ordinary VerifyAdoption
// also runs beside serving providers, where runtime sessions are expected.
func (d InstallDatabases) VerifyAdoptionOffline(ctx context.Context, project, key string, offline func(context.Context) bool) DatabaseReport {
	if offline == nil {
		return DatabaseReport{Problems: []string{"provider writers not confirmed offline"}}
	}
	return d.run(ctx, Prepared, &adoptionCheck{project: project, key: key, offline: offline})
}

// PostgreSQL 16/17 deparse of migration 20270405000000 with only pg_catalog
// on search_path. Pin both policies, including the insert-only table. A
// second permissive policy or an independent WITH CHECK can widen access
// without affecting any of the reads in the runtime proof.
const adoptionPredicate = `(project_id = ( SELECT k.project_id
 FROM fleet.provider_adoption_keys k
 WHERE (k.key_hash = sha256(convert_to(NULLIF(current_setting('devicechain.adoption_key'::text, true), ''::text), 'UTF8'::name)))))`

// checkPolicies returns the tables without row security.
func (r *DatabaseReport) checkPolicies(ctx context.Context, q rowQuerier) []string {
	var disabled []string
	for _, table := range []string{"provider_adoption_plans", "provider_adoptions"} {
		if !r.checkPolicy(ctx, q, table, adoptionPredicate) {
			disabled = append(disabled, table)
		}
	}
	return disabled
}

// Pin the restrictive UPDATE policy as well as the project predicate. Both
// confirmation and retirement are legal transitions from an unretired row.
const placementUpdate = `(retired_at IS NULL) WITH CHECK
 (((retired_at IS NOT NULL) AND (retired_by IS NOT NULL)) OR
 ((NOT pending) AND (retired_at IS NULL) AND (confirmed_at IS NOT NULL) AND (confirmed_by IS NOT NULL)
 AND (https = pinned_https) AND (mqtt = pinned_mqtt)))`

// checkPolicy requires exactly the expected public policies, in name order.
// An unexpected command, role or policy shape contributes an empty entry.
func (r *DatabaseReport) checkPolicy(ctx context.Context, q rowQuerier, table, want string) bool {
	var enabled, owned bool
	var predicates []string
	err := q.QueryRow(ctx, `SELECT c.relrowsecurity,
   array_agg(coalesce(CASE
    WHEN p.polroles <> '{0}'::oid[] THEN ''
    WHEN p.polname='adoption_project' AND p.polcmd='*' AND p.polpermissive AND p.polwithcheck IS NULL
     THEN pg_get_expr(p.polqual,p.polrelid)
    WHEN p.polname='retire_once' AND p.polcmd='w' AND NOT p.polpermissive
     THEN pg_get_expr(p.polqual,p.polrelid) || ' WITH CHECK ' || pg_get_expr(p.polwithcheck,p.polrelid)
   END,'') ORDER BY p.polname), pg_get_userbyid(c.relowner)=session_user
   FROM pg_class c LEFT JOIN pg_policy p ON p.polrelid=c.oid
   WHERE c.relnamespace='fleet'::regnamespace AND c.relname=$1 AND c.relkind='r'
   GROUP BY c.oid`, table).Scan(&enabled, &predicates, &owned)
	r.check(err == nil && owned, table+" wrong owner")
	expected := []string{want}
	if table == "provider_placements" {
		expected = append(expected, placementUpdate)
	}
	match := slices.EqualFunc(predicates, expected, func(got, want string) bool {
		return slices.Equal(strings.Fields(got), strings.Fields(want))
	})
	r.isolation(err, match, table+" missing or unexpected policy")
	r.IsolationBroken = r.IsolationBroken || err == nil && !enabled
	return enabled
}

// checkScopes pins the project policies on tables that follow an adoption.
func (r *DatabaseReport) checkScopes(ctx context.Context, q rowQuerier) {
	const operation = "operation_id"
	key := strings.TrimSuffix(strings.TrimPrefix(adoptionPredicate, "(project_id = "), ")")
	in := func(column, id, table string) string {
		return "(" + column + " IN ( SELECT " + id + " FROM fleet." + table + " WHERE (" + id[:2] + "project_id = " + key + ")))"
	}
	for _, t := range []struct{ table, predicate string }{
		{"provider_placements", adoptionPredicate},
		{"provider_management_approvals", adoptionPredicate},
		{"provider_management_authorizations", in("plan_digest", "a.plan_digest", "provider_adoptions a")},
		{"provider_instance_operations", adoptionPredicate},
		{"provider_instance_operation_events", in(operation, "o.id", "provider_instance_operations o")},
		{"provider_instance_operation_approvals", in(operation, "o.id", "provider_instance_operations o")},
		{"provider_instance_operation_dispatches", in(operation, "o.id", "provider_instance_operations o")},
		{"provider_instance_operation_deliveries", in(operation, "o.id", "provider_instance_operations o")},
	} {
		enabled := r.checkPolicy(ctx, q, t.table, t.predicate)
		r.check(enabled, t.table+" row security inactive")
	}
}

func (a adoptionCheck) run(ctx context.Context, owner, runtime *pgx.Conn, r *DatabaseReport) {
	r.State = "activation not verified"
	// Row security binds a login to its own rows only while nothing else hands it
	// the same rows: a view or function running as the owner, TRUNCATE, or a write
	// to the key table the policy trusts.
	r.check(exactRuntimeGrants(ctx, runtime, a.grants), "fleet runtime privileges differ from this release")
	r.check(noOutsideReads(ctx, runtime), "fleet runtime can read relations outside its schema")
	if a.activate || a.offline != nil {
		waitForSessions(ctx, owner, runtime)
	}
	tx, err := owner.Begin(ctx)
	if err != nil {
		r.check(false, "fleet transaction unavailable")
		return
	}
	defer tx.Rollback(context.Background())
	if a.activate {
		_, err = tx.Exec(ctx, `LOCK TABLE fleet.provider_adoption_plans, fleet.provider_adoptions IN ACCESS EXCLUSIVE MODE NOWAIT`)
		if err != nil {
			r.check(false, "cannot lock adoption tables")
			return
		}
	}
	disabled := r.checkPolicies(ctx, tx)
	// The v2.0 upgrade source predates these scopes. Verify them also when
	// the upgrade ledger already identifies the target manifest.
	if a.grants == nil || slices.ContainsFunc(a.grants, func(g rdb.Grant) bool { return g.Table == "provider_placements" }) {
		r.checkScopes(ctx, tx)
	}
	switch len(disabled) {
	case 0:
		r.State = "enabled, proof pending"
	case 1:
		r.State = "partially enabled"
	case 2:
		r.State = "disabled"
	}
	if !r.privateAdoptionParameters(ctx, tx) {
		return
	}
	raw, e := hex.DecodeString(a.key)
	hash := sha256.Sum256([]byte(a.key))
	var bound bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM fleet.provider_adoption_keys WHERE project_id=$1 AND key_hash=$2)`, a.project, hash[:]).Scan(&bound)
	if err != nil {
		r.check(false, "project adoption key lookup failed")
	} else {
		r.check(bound && a.project != "" && e == nil && len(raw) == 32, ProblemAdoptionKey)
	}
	if !a.activate {
		r.check(len(disabled) == 0, "adoption RLS inactive")
	} else {
		r.check(onlyRuntimeSession(ctx, tx, runtime), "another fleet runtime session exists")
		r.check(a.offline != nil && a.offline(ctx), "provider writers not confirmed offline")
	}
	if len(r.Problems) > 0 {
		return
	}
	if a.activate {
		// Keep the rollout fence live through each DDL, the probe insert and
		// commit. A lost lease before commit rolls back both policies.
		held := func() bool {
			ok := a.offline(ctx)
			r.check(ok, "provider writers not confirmed offline")
			return ok
		}
		for _, table := range disabled {
			if !held() {
				return
			}
			if _, err = tx.Exec(ctx, "ALTER TABLE fleet."+table+" ENABLE ROW LEVEL SECURITY"); err != nil {
				r.check(false, "adoption activation rolled back")
				return
			}
		}
		// Fresh sites have no inventory or second project. Plans have no FK.
		// Reserve two non-digest names and never overwrite a conflicting row.
		// These expired receipts cannot authorize adoption. They survive a crash
		// between DDL and proof so a retry can recognize and remove them. The retry
		// can be another project's, so replace any project's inert pair. This holds
		// the activation lock: no other activation is using it.
		if !held() {
			return
		}
		if _, err = tx.Exec(ctx, "DELETE FROM fleet.provider_adoption_plans WHERE digest IN ('dcctl:probe:a','dcctl:probe:b') AND "+inertProbe); err != nil {
			r.check(false, "adoption probe preparation failed")
			return
		}
		_, err = tx.Exec(ctx, `INSERT INTO fleet.provider_adoption_plans
   (digest, project_id, cluster_id, instance_id, actor_incarnation, expires_at)
   VALUES ('dcctl:probe:a',$1,'','','','-infinity'),('dcctl:probe:b','dcctl:foreign','','','','-infinity')
   ON CONFLICT (digest) DO NOTHING`, a.project)
		if err != nil {
			r.check(false, "adoption probe preparation failed")
			return
		}
		if !held() {
			return
		}
	}
	if !a.activate && a.offline != nil && !a.offline(ctx) {
		r.check(false, "provider writers not confirmed offline")
		return
	}
	if err = tx.Commit(ctx); err != nil {
		r.State = "commit unknown, retry"
		r.check(false, "adoption transaction failed")
		return
	}
	r.State = "enabled, proof pending"
	a.prove(ctx, owner, runtime, r)
	if len(r.Problems) != 0 {
		return
	}
	// Outside the policy and proof transactions so pg_stat_activity is fresh.
	a.checkAfterProof(ctx, r, func() bool { return onlyRuntimeSession(ctx, owner, runtime) })
	if len(r.Problems) != 0 {
		return
	}
	if a.activate {
		// Only remove the exact inert pair. Never touch a real receipt.
		err := pgx.BeginFunc(ctx, owner, func(cleanup pgx.Tx) error {
			result, err := cleanup.Exec(ctx, "DELETE FROM fleet.provider_adoption_plans WHERE "+probePair, a.project)
			if err != nil || result.RowsAffected() != 2 || !a.offline(ctx) {
				return errors.New("probe cleanup refused")
			}
			return nil
		})
		if err != nil {
			r.check(false, "adoption probe cleanup pending")
			return
		}
	}
	r.State = "adoption verified"
}

func (a adoptionCheck) checkAfterProof(ctx context.Context, r *DatabaseReport, idle func() bool) {
	if a.offline != nil {
		r.check(idle(), "another fleet runtime session exists")
		r.check(a.offline(ctx), "provider writers returned during adoption proof")
	}
}

// exactRuntimeGrants runs the check a serving pod starts with. Its error names the
// login and its privileges, so only the verdict leaves here.
func exactRuntimeGrants(ctx context.Context, runtime *pgx.Conn, grants []rdb.Grant) bool {
	if grants == nil {
		grants = RuntimeGrants()
	}
	cfg := runtime.Config()
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	pool := stdlib.OpenDB(*cfg)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return false
	}
	report, err := rdb.VerifyRuntimePrivileges(ctx, db, "fleet", grants)
	return err == nil && report.StampMatched && len(report.Extras) == 0
}

// noOutsideReads covers what the runtime grants check leaves alone: SELECT outside
// the area's schema. A view there reads the adoption tables as its owner. Views an
// extension installs are its own.
func noOutsideReads(ctx context.Context, runtime *pgx.Conn) bool {
	var none bool
	err := runtime.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname NOT IN ('fleet','information_schema') AND n.nspname !~ '^pg_' AND c.relkind IN ('r','p','v','m','f')
 AND (has_table_privilege(c.oid,'SELECT') OR has_any_column_privilege(c.oid,'SELECT'))
 AND NOT EXISTS(SELECT FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.objid=c.oid AND d.deptype='e'))`).Scan(&none)
	return err == nil && none
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func onlyRuntimeSession(ctx context.Context, q rowQuerier, runtime *pgx.Conn) bool {
	var idle bool
	err := q.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND usename=$1 AND pid<>$2)`,
		runtime.Config().User, int32(runtime.PgConn().PID())).Scan(&idle)
	return err == nil && idle
}

// waitForSessions lets sessions that were already closed disappear. A client does not
// wait for its server process to exit, so the bootstrap's, the last verifier's and
// the grants check's can outlive them briefly. The caller decides, under its lock.
func waitForSessions(ctx context.Context, owner, runtime *pgx.Conn) {
	// Bound the wait and not a query: cancelling one closes the owner's connection,
	// and the activation lock with it.
	limit := time.NewTimer(3 * time.Second)
	defer limit.Stop()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for !onlyRuntimeSession(ctx, owner, runtime) {
		select {
		case <-ctx.Done():
			return
		case <-limit.C:
			return
		case <-poll.C:
		}
	}
}

const inertProbe = `cluster_id='' AND instance_id='' AND actor_incarnation='' AND expires_at='-infinity' AND consumed_at IS NULL`

const probePair = inertProbe + ` AND
 ((digest='dcctl:probe:a' AND project_id=$1) OR (digest='dcctl:probe:b' AND project_id='dcctl:foreign'))`

func (a adoptionCheck) prove(ctx context.Context, owner, runtime *pgx.Conn, r *DatabaseReport) {
	// Both connections count in one snapshot. A serving provider issues plans and
	// removes expired ones between any two statements.
	whole, err := owner.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		r.check(false, "fleet transaction unavailable")
		return
	}
	defer whole.Rollback(context.Background())
	var snapshot string
	var own, probes int64
	err = whole.QueryRow(ctx, `SELECT pg_export_snapshot(), count(*) FILTER (WHERE project_id=$1), count(*) FILTER (WHERE `+probePair+`) FROM fleet.provider_adoption_plans`, a.project).Scan(&snapshot, &own, &probes)
	r.check(err == nil && (a.activate && probes == 2 || !a.activate && probes == 0), "adoption probe pair incomplete or cleanup pending")
	// The first check ended with its transaction. Reads prove only one of the tables.
	r.check(len(r.checkPolicies(ctx, whole)) == 0, "adoption policies changed during the proof")
	tx, err := runtime.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		r.check(false, "runtime proof unavailable")
		return
	}
	defer tx.Rollback(context.Background())
	// The statement takes no bind parameter. The server generated this name.
	if _, err = tx.Exec(ctx, "SET TRANSACTION SNAPSHOT '"+strings.ReplaceAll(snapshot, "'", "''")+"'"); err != nil {
		r.check(false, "runtime proof unavailable")
		return
	}
	if !r.privateAdoptionParameters(ctx, tx) {
		return
	}
	var active, empty bool
	err = tx.QueryRow(ctx, `SELECT row_security_active('fleet.provider_adoption_plans') AND row_security_active('fleet.provider_adoptions'),
 coalesce(current_setting('devicechain.adoption_key',true),'')='' AND NOT EXISTS(SELECT FROM fleet.provider_adoption_plans)`).Scan(&active, &empty)
	r.isolation(err, active, "runtime row security inactive")
	r.isolation(err, empty, "unscoped adoption read failed")
	if _, err = tx.Exec(ctx, "SELECT set_config('devicechain.adoption_key',$1,true)", a.key); err != nil {
		r.check(false, "cannot bind adoption scope")
		return
	}
	var visible, foreign int64
	var positive bool
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE project_id=$1), count(*) FILTER (WHERE project_id<>$1),
 count(*) FILTER (WHERE digest='dcctl:probe:a')=1 FROM fleet.provider_adoption_plans`, a.project).Scan(&visible, &foreign, &positive)
	r.check(err == nil && visible == own && (!a.activate || positive), "own adoption plans not visible")
	r.isolation(err, foreign == 0, "foreign adoption plans visible")
}

// Check the transaction that will bind the owner verifier or the runtime key.
func (r *DatabaseReport) privateAdoptionParameters(ctx context.Context, tx pgx.Tx) bool {
	if err := suppressAdoptionDebugLogging(func(q string) error {
		_, err := tx.Exec(ctx, q)
		return err
	}); err != nil {
		r.check(false, ProblemParameterLogging)
		return false
	}
	var setting string
	if tx.QueryRow(ctx, `SELECT `+unsafeParameterLoggingSetting).Scan(&setting) != nil || setting != "" {
		r.UnsafeLoggingSetting = setting
		r.check(false, ProblemParameterLogging)
		return false
	}
	return true
}
