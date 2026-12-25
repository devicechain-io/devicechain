// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
)

type pauseDatabases [2]checkpointPSQL

// Resolve the deployed aliases to their verified primaries before each SQL call.
// CNPG grants the needed access on the primary's local socket.
func (p v2Pause) databases(ctx context.Context, instance, kubeContext string) (pauseDatabases, error) {
	cfg, err := deployedInstanceConfig(ctx, p.kube, instance)
	if err != nil {
		return pauseDatabases{}, err
	}
	var db pauseDatabases
	for i, cfg := range []map[string]any{cfg.Persistence.Rdb.Configuration, cfg.Persistence.Tsdb.Configuration} {
		host, _ := cfg["hostname"].(string)
		port, ok := intFromConfigMap(cfg, "port")
		if host == "" || !ok || port != 5432 {
			return db, fmt.Errorf("v2 pause requires a configured PostgreSQL Service on port 5432")
		}
		db[i] = func(ctx context.Context, sql ...string) (string, error) {
			return p.pausePrimarySQL(ctx, kubeContext, instance, host, sql...)
		}
	}
	return db, nil
}

func (p v2Pause) pausePrimarySQL(ctx context.Context, kubeContext, instance, host string, sql ...string) (string, error) {
	service, ns, _ := strings.Cut(strings.TrimSuffix(strings.ToLower(host), "."), ".")
	ns = strings.TrimSuffix(strings.TrimSuffix(ns, ".cluster.local"), ".svc")
	if ns == "" {
		ns = InstanceNamespace(instance)
	}
	svc, err := p.kube.CoreV1().Services(ns).Get(ctx, service, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	owner := metav1.GetControllerOf(svc)
	if owner == nil || owner.UID == "" || owner.Kind != "Cluster" || owner.APIVersion != clusterGVR.GroupVersion().String() {
		return "", fmt.Errorf("v2 pause Service %s has no verified database Cluster", host)
	}
	cluster, err := p.dynamic.Resource(clusterGVR).Namespace(ns).Get(ctx, owner.Name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	primary, _, _ := unstructured.NestedString(cluster.Object, "status", "currentPrimary")
	if cluster.GetUID() != owner.UID || cluster.GetDeletionTimestamp() != nil || primary == "" {
		return "", fmt.Errorf("v2 pause database Cluster is unsettled for %s", host)
	}
	endpoints, err := p.kube.DiscoveryV1().EndpointSlices(ns).List(ctx, metav1.ListOptions{
		LabelSelector: "kubernetes.io/service-name=" + service,
	})
	if err != nil {
		return "", err
	}
	count := 0
	for _, slice := range endpoints.Items {
		if len(slice.Ports) != 1 || slice.Ports[0].Port == nil || *slice.Ports[0].Port != 5432 {
			return "", fmt.Errorf("v2 pause Service %s has no PostgreSQL target port", host)
		}
		for _, e := range slice.Endpoints {
			if e.TargetRef == nil || e.TargetRef.Kind != "Pod" || e.TargetRef.Name != primary ||
				e.TargetRef.Namespace != ns || e.Conditions.Ready == nil || !*e.Conditions.Ready {
				return "", fmt.Errorf("v2 pause Service %s has an unverified primary endpoint", host)
			}
			count++
		}
	}
	if count == 0 {
		return "", fmt.Errorf("v2 pause Service %s has no primary endpoint", host)
	}
	return (checkpointDatabases{kubeContext: kubeContext, typed: p.kube}).primarySQL(ctx, cluster, instance, sql...)
}

// Include the database OID so dropping and recreating it changes the identity.
const pauseIdentitySQL = `SELECT system_identifier::text || '/' || oid::text
    FROM pg_control_system(), pg_database WHERE datname = current_database() AND NOT pg_is_in_recovery()`

func (d pauseDatabases) primaries(ctx context.Context, saved [2]string) (ids [2]string, err error) {
	for i, run := range d {
		ids[i], err = run(ctx, pauseIdentitySQL)
		if err != nil {
			return ids, err
		}
		if ids[i] == "" {
			return ids, fmt.Errorf("v2 pause census reached a PostgreSQL standby")
		}
	}
	if saved != [2]string{} && ids != saved {
		return ids, fmt.Errorf("v2 pause database identities changed")
	}
	return ids, nil
}

func (d pauseDatabases) sessions(ctx context.Context, instance string, preflight bool) error {
	roles := append(areaLoginNames(instance), instance, dbRoleUsername)
	for i, run := range d {
		if err := provePauseSessions(ctx, run, preflight, roles); err != nil {
			return fmt.Errorf("v2 pause store %d: %w", i+1, err)
		}
	}
	return nil
}

func provePauseSessions(ctx context.Context, run checkpointPSQL, preflight bool, roles []string) error {
	quoted := make([]string, len(roles))
	for i, role := range roles {
		quoted[i] = pq.QuoteLiteral(role)
	}
	blocker, err := run(ctx, fmt.Sprintf(`
        WITH roles AS (SELECT ARRAY[%s]::text[] AS known)
        SELECT format('%%s: role %%L, application %%L, pid %%s', backend_type, usename, application_name, pid)
        FROM pg_stat_activity, roles
        WHERE pid <> pg_backend_pid() AND
          ((backend_type IN ('client backend', 'walsender') AND (datname = current_database() OR usename = ANY(known))
            AND (NOT %t OR NOT coalesce(usename = ANY(known), false)))
           OR (datname = current_database() AND backend_type LIKE 'logical replication%%'))
        UNION ALL
        SELECT 'prepared transaction ' || gid FROM pg_prepared_xacts, roles
        WHERE database = current_database() OR owner = ANY(known) LIMIT 1`, strings.Join(quoted, ","), preflight))
	if err == nil && blocker != "" {
		err = errors.New(blocker)
	}
	return err
}

type pauseJobState struct {
	Jobs    map[int32]bool
	Running bool
}

func pauseJobs(ctx context.Context, run checkpointPSQL) (state pauseJobState, err error) {
	raw, err := run(ctx, `
        SELECT json_build_object('Jobs', (SELECT json_object_agg(job_id, scheduled) FROM timescaledb_information.jobs),
          'Running', EXISTS (SELECT 1 FROM _timescaledb_internal.bgw_job_stat
            WHERE total_runs > 0 AND last_finish = '-infinity'
            UNION ALL SELECT 1 FROM pg_stat_activity WHERE datname = current_database()
              AND backend_type NOT IN ('client backend', 'autovacuum worker', 'walsender', 'TimescaleDB Background Worker Scheduler')))
    `)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &state)
	}
	return state, err
}

func waitPauseJobs(ctx context.Context, run checkpointPSQL, limit time.Duration) error {
	err := wait.PollUntilContextTimeout(ctx, time.Second, limit, true, func(ctx context.Context) (bool, error) {
		state, err := pauseJobs(ctx, run)
		return !state.Running, err
	})
	if err != nil {
		return fmt.Errorf("waiting for database jobs to drain: %w", err)
	}
	return nil
}

func (p v2Pause) setPauseJobs(ctx context.Context, run checkpointPSQL, record pauseRecord, restore bool) error {
	var failures []error
	for id, saved := range record.Jobs {
		enabled := restore && saved
		err := p.writers.Attempt(ctx, "setting TimescaleDB job schedules", 5*time.Second, func(ctx context.Context) error {
			_, err := run(ctx, fmt.Sprintf(`SELECT alter_job(job_id, scheduled => %t)::text
                FROM timescaledb_information.jobs WHERE job_id = %d AND scheduled <> %t
                AND (%s) = %s`, enabled, id, enabled, pauseIdentitySQL, pq.QuoteLiteral(record.Servers[1])))
			return err
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("TimescaleDB job %d: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

// Read the identity and evidence through the same SQL connection.
func boundPauseSQL(run checkpointPSQL, expected string) checkpointPSQL {
	return func(ctx context.Context, sql ...string) (string, error) {
		raw, err := run(ctx, append([]string{pauseIdentitySQL}, sql...)...)
		id, evidence, _ := strings.Cut(raw, "\n")
		if err == nil && id != expected {
			err = fmt.Errorf("v2 pause database identities changed")
		}
		return evidence, err
	}
}

func (d pauseDatabases) prove(ctx context.Context, instance string, record pauseRecord) error {
	for i := range d {
		d[i] = boundPauseSQL(d[i], record.Servers[i])
	}
	if err := d.sessions(ctx, instance, false); err != nil {
		return err
	}
	state, err := pauseJobs(ctx, d[1])
	if err != nil {
		return err
	}
	for _, enabled := range state.Jobs {
		if enabled {
			return fmt.Errorf("TimescaleDB jobs still scheduled")
		}
	}
	if state.Running {
		return fmt.Errorf("TimescaleDB jobs still running")
	}
	return nil
}

func (d pauseDatabases) restoredJobs(ctx context.Context, record pauseRecord) error {
	state, err := pauseJobs(ctx, boundPauseSQL(d[1], record.Servers[1]))
	if err != nil {
		return err
	}
	var failures []error
	for id, saved := range record.Jobs {
		if enabled, exists := state.Jobs[id]; !exists {
			out(ctx).printf("TimescaleDB job %d disappeared during startup (replaced or retired).\n", id)
		} else if enabled != saved {
			failures = append(failures, fmt.Errorf("TimescaleDB job %d has not reached its saved schedule state", id))
		}
	}
	return errors.Join(failures...)
}
