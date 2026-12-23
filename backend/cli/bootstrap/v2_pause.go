// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The stop this file performs must not be used to authorize a migration until four points are
// met: database background jobs (TimescaleDB refresh, retention and compression) are parked and
// counted; the primary database identity is proven; unsupported controllers are checked before
// any workload is scaled; and a restore recovers an instance whose controller was replaced.

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const v2PauseKey = "pause"

type pauseRecord struct {
	Phase     string
	Workloads map[types.UID]int64 // CronJobs use 0 (enabled) or 1 (suspended).
}

type v2Pause struct {
	kube    kubernetes.Interface
	dynamic dynamic.Interface
	writers *Writers
}

type pauseWorkload struct {
	api         dynamic.ResourceInterface
	obj         *unstructured.Unstructured
	field       string
	value, stop int64
}

func (p v2Pause) workloads(ctx context.Context, ns string) ([]pauseWorkload, error) {
	var out []pauseWorkload
	for _, resource := range []schema.GroupVersionResource{
		{Group: "apps", Version: "v1", Resource: "deployments"},
		{Group: "batch", Version: "v1", Resource: "cronjobs"},
	} {
		api := p.dynamic.Resource(resource).Namespace(ns)
		list, err := api.List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		for i := range list.Items {
			obj := &list.Items[i]
			w := pauseWorkload{api: api, obj: obj}
			if obj.GetUID() == "" || obj.GetDeletionTimestamp() != nil {
				return nil, fmt.Errorf("pause workload %s has missing identity or is being deleted", obj.GetName())
			}
			if resource.Resource == "deployments" {
				w.field, w.value = "replicas", 1
				if n, found, err := unstructured.NestedInt64(obj.Object, "spec", w.field); err != nil {
					return nil, err
				} else if found {
					w.value = n
				}
			} else {
				w.field, w.stop = "suspend", 1
				if suspended, _, err := unstructured.NestedBool(obj.Object, "spec", w.field); err != nil {
					return nil, err
				} else if suspended {
					w.value = 1
				}
			}
			out = append(out, w)
		}
	}
	// Request scale-down of intake first, then suspend schedules and stop workers.
	priority := func(w pauseWorkload) int {
		if w.field == "suspend" {
			return 1
		}
		switch w.obj.GetName() {
		case "frontend", "event-sources", "lwm2m-ingest", "sparkplug-ingest", "mcp", "device-management":
			return 0
		default:
			return 2
		}
	}
	slices.SortStableFunc(out, func(a, b pauseWorkload) int { return priority(a) - priority(b) })
	return out, nil
}

// reconcile loads the live entry on every invocation. The caller holds the
// existing upgrade claim and passes the admitted entry's UID. A killed run need
// only regain that claim and call again, including when an update reply was lost.
func (p v2Pause) reconcile(ctx context.Context, instance, entryNS, entryName string, entryUID types.UID,
	restore bool, relational, events *pgx.Conn,
) error {
	api := p.kube.CoreV1().ConfigMaps(entryNS)
	entry, err := api.Get(ctx, entryName, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if entryUID == "" || entry.UID != entryUID || entry.DeletionTimestamp != nil || entry.Data["schema"] != "1" {
		return fmt.Errorf("v2 entry changed before pausing %q", instance)
	}
	var record pauseRecord
	if raw := entry.Data[v2PauseKey]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &record); err != nil || record.Phase == "" {
			return fmt.Errorf("invalid v2 pause record")
		}
	}
	save := func(phase string) error {
		if phase == "" {
			delete(entry.Data, v2PauseKey)
		} else {
			record.Phase = phase
			data, err := json.Marshal(record)
			if err != nil {
				return err
			}
			entry.Data[v2PauseKey] = string(data)
		}
		return p.writers.Attempt(ctx, "recording v2 pause", 5*time.Second, func(ctx context.Context) error {
			next, err := api.Update(ctx, entry, metav1.UpdateOptions{})
			if err == nil {
				entry = next
			}
			return err
		})
	}
	switch record.Phase {
	case "", "stopping", "stopped":
		if restore && record.Phase == "" {
			return nil
		}
	case "restoring":
		if !restore {
			return fmt.Errorf("finish restoring the v2 pause before stopping again")
		}
	default:
		return fmt.Errorf("v2 pause phase %q disallows stop or restore", record.Phase)
	}

	ns := InstanceNamespace(instance)
	workloads, err := p.workloads(ctx, ns)
	if err != nil {
		return err
	}
	if record.Phase == "" {
		record.Workloads = make(map[types.UID]int64, len(workloads))
		for _, w := range workloads {
			record.Workloads[w.obj.GetUID()] = w.value
		}
	}
	saved := record.Workloads
	if !samePauseWorkloads(saved, workloads) {
		return fmt.Errorf("v2 pause workload identities changed in %s", ns)
	}
	phase := "stopping"
	if restore {
		phase = "restoring"
		slices.Reverse(workloads)
	}
	if phase != record.Phase {
		if err := save(phase); err != nil {
			return err
		}
	}
	for _, w := range workloads {
		value := w.stop
		if restore {
			value = saved[w.obj.GetUID()]
		}
		if w.value == value {
			continue
		}
		var setting any = value
		if w.field == "suspend" {
			setting = value != 0
		}
		if err := unstructured.SetNestedField(w.obj.Object, setting, "spec", w.field); err != nil {
			return err
		}
		if err := p.writers.Attempt(ctx, "setting v2 pause state of "+w.obj.GetName(), 5*time.Second, func(ctx context.Context) error {
			_, err := w.api.Update(ctx, w.obj, metav1.UpdateOptions{})
			return err
		}); err != nil {
			return err
		}
	}
	if restore {
		return save("")
	}
	for pass := range 2 {
		if pass > 0 {
			if err := sleepCtx(ctx, 3*time.Second); err != nil {
				return err
			}
		}
		if err := p.proveKube(ctx, ns, saved); err != nil {
			return err
		}
		if relational == events {
			return fmt.Errorf("v2 pause requires separate relational and event store census connections")
		}
		if err := provePauseSessions(ctx, relational, instance); err != nil {
			return fmt.Errorf("relational proof: %w", err)
		}
		if err := provePauseSessions(ctx, events, instance, dbRoleUsername); err != nil {
			return fmt.Errorf("event store proof: %w", err)
		}
	}
	return save("stopped")
}

func samePauseWorkloads(saved map[types.UID]int64, live []pauseWorkload) bool {
	return len(saved) == len(live) && !slices.ContainsFunc(live, func(w pauseWorkload) bool {
		_, known := saved[w.obj.GetUID()]
		return !known
	})
}

// The Instance reconciler writes status only. This census rejects native
// rescalers and checks desired state again. Quiesce external reconcilers and
// direct writes, and avoid forced Pod removal during this window.
func (p v2Pause) proveKube(ctx context.Context, ns string, saved map[types.UID]int64) error {
	live, err := p.workloads(ctx, ns)
	if err != nil {
		return err
	}
	if !samePauseWorkloads(saved, live) {
		return fmt.Errorf("v2 pause workload identities changed in %s", ns)
	}
	for _, w := range live {
		if w.value != w.stop {
			return fmt.Errorf("v2 pause workload %s is still enabled", w.obj.GetName())
		}
	}
	infra := make(map[types.UID]string)
	for _, resource := range []schema.GroupVersionResource{
		{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"},
		{Group: "apps", Version: "v1", Resource: "daemonsets"},
		{Group: "apps", Version: "v1", Resource: "statefulsets"},
		{Version: "v1", Resource: "replicationcontrollers"},
		{Group: "apps", Version: "v1", Resource: "replicasets"},
		{Group: "batch", Version: "v1", Resource: "jobs"},
	} {
		list, err := p.dynamic.Resource(resource).Namespace(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}
		for _, obj := range list.Items {
			if resource.Resource == "statefulsets" && obj.GetName() == natsStatefulSetName {
				infra[obj.GetUID()] = "StatefulSet"
				continue
			}
			replicas, _, _ := unstructured.NestedInt64(obj.Object, "spec", "replicas")
			done, _, _ := unstructured.NestedString(obj.Object, "status", "completionTime")
			if resource.Resource == "replicasets" && replicas == 0 || resource.Resource == "jobs" && done != "" {
				continue
			}
			return fmt.Errorf("v2 pause cannot exclude %s %s", resource.Resource, obj.GetName())
		}
	}
	db, err := p.dynamic.Resource(clusterGVR).Namespace(ns).Get(ctx, tsdbClusterName, metav1.GetOptions{})
	if err == nil {
		infra[db.GetUID()] = "Cluster"
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	pods, err := p.kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, pod := range pods.Items {
		owner := metav1.GetControllerOf(&pod)
		if owner != nil && owner.UID != "" && infra[owner.UID] == owner.Kind {
			continue
		}
		return fmt.Errorf("v2 pause pod %s is still present", pod.Name)
	}
	return nil
}

func provePauseSessions(ctx context.Context, conn *pgx.Conn, instance string, extraRoles ...string) error {
	if conn == nil || conn.PgConn().TxStatus() != 'I' {
		return fmt.Errorf("v2 pause requires a PostgreSQL census outside a transaction")
	}
	var visible bool
	if err := conn.QueryRow(ctx, `SELECT pg_has_role(current_user, 'pg_read_all_stats', 'USAGE')
		AND EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, instance).Scan(&visible); err != nil {
		return err
	}
	if !visible {
		return fmt.Errorf("v2 pause PostgreSQL census requires pg_read_all_stats and database %q", instance)
	}
	roles := append(append(areaLoginNames(instance), instance), extraRoles...)
	var role, app, addr string
	var pid int32
	err := conn.QueryRow(ctx, `
		SELECT coalesce(usename, ''), coalesce(application_name, ''), coalesce(client_addr::text, 'local'), pid
		FROM pg_stat_activity
		WHERE pid <> pg_backend_pid() AND backend_type IN ('client backend', 'walsender')
		  AND (datname = $1 OR usename = ANY($2))
		UNION ALL SELECT owner, 'prepared transaction ' || gid, 'local', 0
		FROM pg_prepared_xacts WHERE database = $1 OR owner = ANY($2)
		ORDER BY pid LIMIT 1`, instance, roles).Scan(&role, &app, &addr, &pid)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	kind := "workload session"
	if !slices.Contains(roles, role) {
		kind = "unknown client"
	}
	return fmt.Errorf("v2 pause %s: role %q, application %q, address %s, pid %d", kind, role, app, addr, pid)
}
