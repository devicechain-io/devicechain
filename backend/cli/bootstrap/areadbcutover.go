// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
	"github.com/lib/pq"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ownerRoleKey is the staged role that owns the schema a serving login (key) acts as the owner of.
func ownerRoleKey(key string) string { return strings.TrimSuffix(key, "-serve") + "-migrate" }

// servingLoginArea is the area whose pods sign in as the login key, or "".
func servingLoginArea(key string) string {
	for _, area := range config.SchemaOwnerLoginAreas() {
		if config.SchemaOwnerLoginKey(area) == key {
			return area
		}
	}
	return ""
}

// foldStagedServing moves the need of every serving login that is not cut over yet onto the
// instance's login, which the area's pods still sign in as, and calls none for each. The store's
// total does not change: the cutover moves the connections the other way in one transaction. Only
// this run, under the cluster lock, can cut one over.
func foldStagedServing(ctx context.Context, q instanceDBQuerier, instance string, admit connectionAdmission,
	want []areaLimit, none func(i int)) (connectionAdmission, error) {
	have, err := readAreaLogins(ctx, q, instance, want)
	if err != nil {
		return admit, err
	}
	for i, a := range slices.Clone(want) {
		if servingLoginArea(a.Area) != "" && !have[i].canLogin {
			admit.Limit += a.Limit
			none(i)
		}
	}
	return admit, nil
}

// settleSchemaOwners gives each serving login its schema: a NOLOGIN role becomes the owner, the
// login acts as that role in every session, and the instance's login loses all access. It runs
//   - in the v2 upgrade pause, after the proof that every service has stopped;
//   - on a new install and after a restore, from bootstrap, before the release exists;
//   - on an upgrade of an instance whose store was restored from before the cutover.
//
// 🔴 NEVER WHILE A SERVICE OF THE AREA IS RUNNING ON THE OLD LOGIN. idle proves that, and is asked
// under the login lock only when there is something to change. All of it is one transaction, so a
// killed run leaves the old state or the new one, and running it again is safe. A variable for the
// tests that have no store.
var settleSchemaOwners = func(ctx context.Context, st *State, store ClusterRdb, idle func(context.Context) error) error {
	need, err := relationalProvisioningNeed(st)
	if err != nil {
		return err
	}
	var serving []areaLimit
	for _, a := range need.Areas {
		if servingLoginArea(a.Area) != "" {
			serving = append(serving, a)
		}
	}
	confirm := lockFence(st, "moving schemas to their own database logins")
	return fenceProvisionerSession(ctx, st, store, "postgres", func(q instanceDBQuerier) (err error) {
		unlock, err := lockLoginChanges(ctx, q, confirm)
		if err != nil {
			return err
		}
		defer unlock()
		have, err := readAreaLogins(ctx, q, st.Instance, serving)
		if err != nil {
			return err
		}
		var pending []areaLimit
		for i, a := range serving {
			if !have[i].canLogin { // Only the transaction below enables a serving login.
				pending = append(pending, a)
			}
		}
		if len(pending) == 0 {
			return nil
		}
		if err := idle(ctx); err != nil {
			return err
		}
		return inInstanceDatabase(ctx, st, store, q, confirm, func(tx pgx.Tx) error {
			for _, a := range pending {
				if err := cutoverSchemaOwner(ctx, tx, st.Instance, a); err != nil {
					return fmt.Errorf("moving schema %s to its own database login: %w", servingLoginArea(a.Area), err)
				}
			}
			_, err := tx.Exec(ctx, fmt.Sprintf("ALTER ROLE %s CONNECTION LIMIT %d", rdb.QuoteIdentifier(st.Instance), need.Instance))
			return err
		})
	})
}

func cutoverSchemaOwner(ctx context.Context, tx pgx.Tx, instance string, a areaLimit) error {
	area := servingLoginArea(a.Area)
	serveRole, ownerRole := areaRoleName(instance, a.Area), areaRoleName(instance, ownerRoleKey(a.Area))
	q := rdb.QuoteIdentifier
	inst, schema, serve, owner := q(instance), q(area), q(serveRole), q(ownerRole)
	run := func(statements ...string) error {
		for _, s := range statements {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	}
	var have string
	err := tx.QueryRow(ctx, `SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = $1`, area).Scan(&have)
	absent := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !absent {
		return err
	}
	if !absent && have != instance && have != ownerRole {
		return fmt.Errorf("%w: schema %s belongs to %q", errInstanceDatabaseNotOurs, area, have)
	}
	if err := run(
		"GRANT "+owner+" TO CURRENT_USER WITH SET TRUE, INHERIT FALSE",
		"GRANT "+owner+" TO "+inst+" WITH SET TRUE, INHERIT FALSE",
		"SET LOCAL ROLE "+inst,
		"GRANT CREATE, TEMPORARY ON DATABASE "+inst+" TO "+owner,
		"GRANT CONNECT ON DATABASE "+inst+" TO "+serve); err != nil {
		return err
	}
	if absent {
		if err := run("CREATE SCHEMA " + schema + " AUTHORIZATION " + owner); err != nil {
			return err
		}
	} else if have == instance {
		if err := run("GRANT CREATE ON SCHEMA " + schema + " TO " + owner); err != nil {
			return err
		}
		objects, err := writerOwnershipChanges(ctx, tx, instance, area)
		if err != nil {
			return err
		}
		for _, o := range objects {
			if err := run("ALTER " + o.Kind + " " + o.Name + " OWNER TO " + owner); err != nil {
				return err
			}
		}
	}
	if err := run(
		"SET LOCAL ROLE "+owner,
		"REVOKE ALL ON SCHEMA "+schema+" FROM "+inst+", PUBLIC",
		"REVOKE ALL ON ALL TABLES IN SCHEMA "+schema+" FROM "+inst+", PUBLIC",
		"REVOKE ALL ON ALL SEQUENCES IN SCHEMA "+schema+" FROM "+inst+", PUBLIC",
		"REVOKE ALL ON ALL ROUTINES IN SCHEMA "+schema+" FROM "+inst,
		"SET LOCAL ROLE "+inst,
		// The service creates nothing outside its schema. It stages imports in temporary tables.
		"REVOKE CREATE ON DATABASE "+inst+" FROM "+owner,
		"RESET ROLE",
		"REVOKE "+owner+" FROM "+inst,
		"REVOKE SET OPTION FOR "+owner+" FROM CURRENT_USER",
		"GRANT "+owner+" TO "+serve+" WITH SET TRUE, INHERIT FALSE, ADMIN FALSE",
		"ALTER ROLE "+serve+" SET role = "+pq.QuoteLiteral(ownerRole),
		fmt.Sprintf("ALTER ROLE %s LOGIN CONNECTION LIMIT %d", serve, a.Limit)); err != nil {
		return err
	}
	var reaches, acts bool
	if err := tx.QueryRow(ctx, `SELECT has_schema_privilege($1, $2, 'USAGE') OR has_schema_privilege($1, $2, 'CREATE'),
		pg_has_role($3::name, $4::name, 'SET')`, instance, area, serveRole, ownerRole).Scan(&reaches, &acts); err != nil {
		return err
	}
	if reaches || !acts {
		return fmt.Errorf("the instance's login still reaches the schema (%t), or the new login cannot act as its owner (%t)", reaches, !acts)
	}
	return nil
}

// settleRestoredSchemas is settleSchemaOwners for an ordinary upgrade.
var settleRestoredSchemas = func(ctx context.Context, st *State) error {
	_, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return err
	}
	return settleSchemaOwners(ctx, st, st.Install.Outputs.Rdb, func(ctx context.Context) error {
		return ownLoginPodsOnly(ctx, typed, st.KubeContext, st.Instance)
	})
}

// ownLoginPodsOnly proves that no pod of a serving-login area can be using the instance's login:
// each one takes its login from the environment, and that login cannot sign in before the cutover.
// A pod of an earlier release has no such variable. With no pods, as on a new install, it holds.
//
// The v2 upgrade never gets here with one: its pause has stopped them and moved the schemas. Only a
// store put back to before the cutover under running pods of an earlier release does.
func ownLoginPodsOnly(ctx context.Context, typed kubernetes.Interface, kubeContext, instance string) error {
	ns := InstanceNamespace(instance)
	pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: areaLabel})
	if err != nil {
		return err
	}
	deployments, err := typed.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{LabelSelector: areaLabel})
	if err != nil {
		return err
	}
	old := map[string]bool{}
	check := func(area string, spec corev1.PodSpec) {
		own := slices.ContainsFunc(areaContainer(spec.Containers, area).Env, func(e corev1.EnvVar) bool { return e.Name == config.EnvRdbUser })
		if config.SchemaOwnerLoginKey(area) != "" && !own {
			old[area] = true
		}
	}
	for _, d := range deployments.Items {
		if d.Spec.Replicas == nil || *d.Spec.Replicas != 0 {
			check(d.Labels[areaLabel], d.Spec.Template.Spec)
		}
	}
	for i := range pods.Items {
		if p := &pods.Items[i]; !fenceTerminalPod(p) {
			check(p.Labels[areaLabel], p.Spec)
		}
	}
	if len(old) == 0 {
		return nil
	}
	areas := slices.Sorted(maps.Keys(old))
	return fmt.Errorf("%s still signs in to the relational store as the instance, so its schema cannot move to a login "+
		"of its own. Stop it with `kubectl --context %s -n %s scale --replicas=0 deployment/%s`, wait until its pods are gone, "+
		"then run the same command again, which also starts it again. Until then devices cannot connect or be changed "+
		"(device-management) and commands are not sent (command-delivery)",
		strings.Join(areas, " and "), kubeContext, ns, strings.Join(areas, " deployment/"))
}

type writerOwnedObject struct{ Kind, Name string }

func writerOwnershipChanges(ctx context.Context, tx pgx.Tx, instance, area string) ([]writerOwnedObject, error) {
	rows, err := tx.Query(ctx, writerCutoverObjects, area, instance)
	if err != nil {
		return nil, err
	}
	objects, err := pgx.CollectRows(rows, pgx.RowToStructByPos[writerOwnedObject])
	if err != nil {
		return nil, err
	}
	for _, obj := range objects {
		if obj.Kind == "" {
			return nil, fmt.Errorf("unsupported object or owner in %s: %s", area, obj.Name)
		}
	}
	return objects, nil
}

// The stock schemas contain tables (which take their indexes, row types and
// owned sequences with them), standalone sequences and functions. Change the
// schema last so its old owner can still operate on its objects.
const writerCutoverObjects = `
WITH target AS (SELECT oid, nspname, nspowner FROM pg_namespace WHERE nspname = $1),
legacy AS (SELECT oid FROM pg_roles WHERE rolname = $2),
objects AS (
  SELECT c.relowner AS owner, CASE c.relkind WHEN 'r' THEN 'TABLE' WHEN 'S' THEN 'SEQUENCE' ELSE '' END AS kind,
         format('%I.%I', n.nspname, c.relname) AS name, CASE c.relkind WHEN 'S' THEN 2 ELSE 1 END AS ord
  FROM pg_class c JOIN target n ON c.relnamespace = n.oid WHERE c.relkind <> 'i'
    AND NOT (c.relkind = 'S' AND EXISTS (SELECT FROM pg_depend
      WHERE classid = 'pg_class'::regclass AND objid = c.oid AND deptype IN ('a','i')))
  UNION ALL
  SELECT p.proowner, CASE WHEN p.prokind = 'f' AND NOT p.prosecdef THEN 'FUNCTION' ELSE '' END,
         format('%I.%I(%s)', n.nspname, p.proname, pg_get_function_identity_arguments(p.oid)), 3
  FROM pg_proc p JOIN target n ON p.pronamespace = n.oid
  UNION ALL
  SELECT t.typowner, '', format('%I.%I', n.nspname, t.typname), 3
  FROM pg_type t JOIN target n ON t.typnamespace = n.oid WHERE t.typrelid = 0
    AND NOT EXISTS (SELECT FROM pg_type base WHERE base.typarray = t.oid)
  UNION ALL
  SELECT nspowner, 'SCHEMA', format('%I', nspname), 4 FROM target
)
SELECT CASE WHEN owner = (SELECT nspowner FROM target) THEN kind ELSE '' END AS kind, name
FROM objects WHERE owner = (SELECT oid FROM legacy) OR owner <> (SELECT nspowner FROM target) OR kind = ''
ORDER BY ord, name
`
