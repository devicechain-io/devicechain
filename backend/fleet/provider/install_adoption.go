// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ActivateAdoption requires an exclusive offline rollout. The caller must
// prevent deployments during the operation. offline must check the live
// workload inventory, including draining pods, and fail closed on errors.
func (d InstallDatabases) ActivateAdoption(ctx context.Context, project, key string, offline func(context.Context) bool) DatabaseReport {
	return d.run(ctx, Prepared, &adoptionCheck{project, key, true, offline})
}

// VerifyAdoption never creates fixtures or enables policies. It compares
// actual visible plans with the owner's inventory, including on an empty site.
func (d InstallDatabases) VerifyAdoption(ctx context.Context, project, key string) DatabaseReport {
	return d.run(ctx, Prepared, &adoptionCheck{project: project, key: key})
}

// PostgreSQL 16/17 deparse of migration 20270405000000 with only pg_catalog
// on search_path. Pin both policies, including the insert-only table. A
// second permissive policy or an independent WITH CHECK can widen access
// without affecting any of the reads in the runtime proof.
const adoptionPredicate = `(project_id = ( SELECT k.project_id
 FROM fleet.provider_adoption_keys k
 WHERE (k.key_hash = sha256(convert_to(NULLIF(current_setting('devicechain.adoption_key'::text, true), ''::text), 'UTF8'::name)))))`

func (a adoptionCheck) run(ctx context.Context, owner, runtime *pgx.Conn, r *DatabaseReport) {
	r.State = "activation not verified"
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
	var disabled []string
	for _, table := range []string{"provider_adoption_plans", "provider_adoptions"} {
		var enabled, shape bool
		var predicate string
		err = tx.QueryRow(ctx, `SELECT c.relrowsecurity,
   count(p.oid)=1 AND coalesce(bool_and(p.polname='adoption_project' AND p.polcmd='*'
    AND p.polpermissive AND p.polroles='{0}'::oid[] AND p.polwithcheck IS NULL),false),
   coalesce(min(pg_get_expr(p.polqual,p.polrelid)),'')
   FROM pg_class c LEFT JOIN pg_policy p ON p.polrelid=c.oid
   WHERE c.relnamespace='fleet'::regnamespace AND c.relname=$1 AND c.relkind='r'
   GROUP BY c.oid`, table).Scan(&enabled, &shape, &predicate)
		r.check(err == nil && shape && strings.Join(strings.Fields(predicate), " ") == strings.Join(strings.Fields(adoptionPredicate), " "), table+" missing or unexpected policy")
		if !enabled {
			disabled = append(disabled, table)
		}
	}
	switch len(disabled) {
	case 0:
		r.State = "enabled, proof pending"
	case 1:
		r.State = "partially enabled"
	case 2:
		r.State = "disabled"
	}
	raw, e := hex.DecodeString(a.key)
	hash := sha256.Sum256([]byte(a.key))
	var bound bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM fleet.provider_adoption_keys WHERE project_id=$1 AND key_hash=$2)`, a.project, hash[:]).Scan(&bound)
	r.check(err == nil && bound && a.project != "" && e == nil && len(raw) == 32, "project adoption key mismatch")
	if !a.activate {
		r.check(len(disabled) == 0, "adoption RLS inactive")
	} else {
		var idle bool
		err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND usename=$1 AND pid<>$2)`, runtime.Config().User, int32(runtime.PgConn().PID())).Scan(&idle)
		r.check(err == nil && idle, "another fleet runtime session exists")
		r.check(a.offline != nil && a.offline(ctx), "provider writers not confirmed offline")
	}
	if len(r.Problems) > 0 {
		return
	}
	if a.activate {
		for _, table := range disabled {
			if _, err = tx.Exec(ctx, "ALTER TABLE fleet."+table+" ENABLE ROW LEVEL SECURITY"); err != nil {
				r.check(false, "adoption activation rolled back")
				return
			}
		}
		// Fresh sites have no inventory or second project. Plans have no FK.
		// Reserve two non-digest names and never overwrite a conflicting row.
		// These expired receipts cannot authorize adoption. They survive a crash
		// between DDL and proof so a retry can recognize and remove them.
		_, err = tx.Exec(ctx, `INSERT INTO fleet.provider_adoption_plans
   (digest, project_id, cluster_id, instance_id, actor_incarnation, expires_at)
   VALUES ('dcctl:probe:a',$1,'','','','-infinity'),('dcctl:probe:b','dcctl:foreign','','','','-infinity')
   ON CONFLICT (digest) DO NOTHING`, a.project)
		if err != nil {
			r.check(false, "adoption probe preparation failed")
			return
		}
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
	if a.activate {
		// The offline check precedes the commit. The rollout must also
		// remain fenced while the separate runtime connection proves it.
		if !a.offline(ctx) {
			r.check(false, "provider writers returned during adoption proof")
			return
		}
		// Only remove the exact inert pair. Never touch a real receipt.
		result, err := owner.Exec(ctx, "DELETE FROM fleet.provider_adoption_plans WHERE "+probePair, a.project)
		if err != nil || result.RowsAffected() != 2 {
			r.check(false, "adoption probe cleanup pending")
			return
		}
	}
	r.State = "adoption verified"
}

const probePair = `cluster_id='' AND instance_id='' AND actor_incarnation='' AND expires_at='-infinity' AND consumed_at IS NULL AND
 ((digest='dcctl:probe:a' AND project_id=$1) OR (digest='dcctl:probe:b' AND project_id='dcctl:foreign'))`

func (a adoptionCheck) prove(ctx context.Context, owner, runtime *pgx.Conn, r *DatabaseReport) {
	var own, probes int64
	err := owner.QueryRow(ctx, `SELECT count(*) FILTER (WHERE project_id=$1), count(*) FILTER (WHERE `+probePair+`) FROM fleet.provider_adoption_plans`, a.project).Scan(&own, &probes)
	r.check(err == nil && (a.activate && probes == 2 || !a.activate && probes == 0), "adoption probe pair incomplete or cleanup pending")
	tx, err := runtime.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		r.check(false, "runtime proof unavailable")
		return
	}
	defer tx.Rollback(context.Background())
	var active, empty bool
	err = tx.QueryRow(ctx, `SELECT row_security_active('fleet.provider_adoption_plans') AND row_security_active('fleet.provider_adoptions'),
 coalesce(current_setting('devicechain.adoption_key',true),'')='' AND NOT EXISTS(SELECT FROM fleet.provider_adoption_plans)`).Scan(&active, &empty)
	r.check(err == nil && active, "runtime row security inactive")
	r.check(err == nil && empty, "unscoped adoption read failed")
	if _, err = tx.Exec(ctx, "SELECT set_config('devicechain.adoption_key',$1,true)", a.key); err != nil {
		r.check(false, "cannot bind adoption scope")
		return
	}
	var visible, foreign int64
	var positive bool
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE project_id=$1), count(*) FILTER (WHERE project_id<>$1),
 count(*) FILTER (WHERE digest='dcctl:probe:a')=1 FROM fleet.provider_adoption_plans`, a.project).Scan(&visible, &foreign, &positive)
	r.check(err == nil && visible == own && (!a.activate || positive), "own adoption plans not visible")
	r.check(err == nil && foreign == 0, "foreign adoption plans visible")
}
