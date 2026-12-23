// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

var restoreFenceClients = func(kubeContext string) (dynamic.Interface, kubernetes.Interface, error) {
	dyn, _, typed, err := kubeClients(kubeContext)
	return dyn, typed, err
}
var readRestoreFenceSQL = checkpointDatabases.primarySQL
var readRestoreBrokerConnections = func(ctx context.Context, typed kubernetes.Interface, ns, pod string) ([]byte, error) {
	return typed.CoreV1().Pods(ns).ProxyGet("http", pod, "8222", "/connz", map[string]string{"limit": "1"}).DoRaw(ctx)
}

func checkRestoreFences(ctx context.Context, st *State) error {
	if st.DryRun || st.Install == nil && !st.Restore.Active() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, cnpgClusterReadyTimeout)
	defer cancel()
	if err := verifyRestoreFences(ctx, st); err != nil {
		return fmt.Errorf("restore held before Helm: %w. Keep instance workloads, producers and consumers stopped. "+
			"Resolve the reported problem or recover a consistent database pair that honors the tenant deletions, then rerun dcctl bootstrap", err)
	}
	return nil
}

func verifyRestoreFences(ctx context.Context, st *State) error {
	dyn, typed, err := restoreFenceClients(st.KubeContext)
	if err != nil {
		return err
	}
	instance, err := readInstanceCR(ctx, dyn, st.Instance)
	if err != nil {
		return err
	}
	if instance == nil {
		return fmt.Errorf("instance declaration is missing")
	}
	ns := InstanceNamespace(st.Instance)
	installed := st.Install.lastCompleted()
	if installed == nil {
		return fmt.Errorf("completed cluster install record is missing")
	}
	rel := installed.Outputs.Rdb
	archive, err := clusterArchivePath(ctx, dyn, rel.Namespace, rel.ClusterName)
	if err != nil {
		return err
	}
	// The declaration and the shared store's owned archive survive without the flags.
	restoredRegistry := st.Restore.RestoresRelationalStore() || restoredArchiveSuffix.MatchString(archive.Path)
	restoredEvents := st.Restore.RestoresEventStore() || instance.Spec.Restored ||
		restoredArchiveSuffix.MatchString(st.Values["backupServerNameTsdb"])
	if !restoredRegistry && !restoredEvents {
		return nil
	}
	if err := stillHoldsTheCluster(ctx, st, "checking the recovered tenant deletion fences"); err != nil {
		return err
	}
	db := checkpointDatabases{kubeContext: st.KubeContext, instance: st.Instance, dyn: dyn, typed: typed}
	registryPrimary, err := db.waitRestorePrimary(ctx, rel.Namespace, rel.ClusterName)
	if err != nil {
		return fmt.Errorf("relational store %s: %w", rel.ClusterName, err)
	}
	eventPrimary, err := db.waitRestorePrimary(ctx, ns, TsdbClusterName)
	if err != nil {
		return fmt.Errorf("event store %s: %w", TsdbClusterName, err)
	}
	if !restoredEvents {
		// A new instance can share a registry an earlier restore left behind. Its event store has
		// no fences until the service migrates it, and it has no broker yet, so there is nothing
		// to compare and nothing to hold.
		present, err := readRestoreFenceSQL(db, ctx, eventPrimary, db.instance, restoreEventSchemaSQL)
		if err != nil {
			return fmt.Errorf("event store %s: %w", TsdbClusterName, err)
		}
		if present == "f" {
			return nil
		}
	}
	if err := db.restoreWorkloadsStopped(ctx, eventPrimary); err != nil {
		return err
	}
	registry, err := db.restoreFenceRows(ctx, registryPrimary, "user-management", restoreRegistrySQL, restoredRegistry)
	if err != nil {
		return fmt.Errorf("relational store %s: %w", rel.ClusterName, err)
	}
	events, err := db.restoreFenceRows(ctx, eventPrimary, "event-management", restoreEventsSQL, restoredEvents)
	if err != nil {
		return fmt.Errorf("event store %s: %w", TsdbClusterName, err)
	}
	if err := compareRestoreFences(registry, events); err != nil {
		return err
	}
	return stillHoldsTheCluster(ctx, st, "starting the recovered instance")
}

// Each store reads its evidence in a single statement. The registry's tenant
// rows and its journal must come from the same PostgreSQL snapshot.
const restoreRegistrySQL = `SELECT coalesce(json_agg(e), '[]') FROM (
 SELECT token, coalesce(extract(epoch FROM purge_epoch)::text, '') AS epoch, 'tenant/' || purge_state AS state
 FROM "user-management".iam_tenants WHERE deleted_at IS NULL OR purge_state <> 'active'
 UNION ALL
 SELECT token, extract(epoch FROM epoch)::text, CASE WHEN completed_at IS NULL THEN 'open' ELSE 'complete' END
 FROM "user-management".iam_tenant_purges) e`

const restoreEventSchemaSQL = `SELECT EXISTS (SELECT FROM pg_namespace WHERE nspname = 'event-management')`

const restoreEventsSQL = `SELECT coalesce(json_agg(e), '[]') FROM (
 SELECT token, extract(epoch FROM epoch)::text AS epoch, CASE WHEN completed_at IS NULL THEN 'standing' ELSE 'lifted' END AS state
 FROM "event-management".` + rdb.FenceTable + `) e`

type restoreFenceKey struct{ Token, Epoch string }
type restoreFenceRow struct {
	restoreFenceKey
	State string
}

func (d checkpointDatabases) waitRestorePrimary(ctx context.Context, ns, name string) (*unstructured.Unstructured, error) {
	var cluster *unstructured.Unstructured
	var last error
	err := wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
		cluster, last = d.dyn.Resource(clusterGVR).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		if last != nil {
			return false, nil
		}
		var promoted string
		promoted, last = readRestoreFenceSQL(d, ctx, cluster, "postgres", "SELECT NOT pg_is_in_recovery()")
		return last == nil && promoted == "t", nil
	})
	if err != nil {
		if last != nil {
			return nil, fmt.Errorf("waiting for a promoted primary: %w (%v)", err, last)
		}
		return nil, fmt.Errorf("waiting for a promoted primary: %w", err)
	}
	return cluster, nil
}

func (d checkpointDatabases) restoreFenceRows(ctx context.Context, cluster *unstructured.Unstructured, schema, query string, recovered bool) ([]restoreFenceRow, error) {
	state, err := readRestoreFenceSQL(d, ctx, cluster, d.instance, `SELECT CASE
 WHEN pg_is_in_recovery() THEN 'recovering'
 WHEN EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()
              AND backend_type IN ('client backend', 'walsender'))
   OR EXISTS (SELECT FROM pg_prepared_xacts WHERE database = current_database()) THEN 'active'
 WHEN EXISTS (SELECT FROM pg_namespace WHERE nspname = '`+schema+`') THEN 'ready' ELSE 'empty' END`)
	if err != nil {
		return nil, err
	}
	if state == "empty" && !recovered {
		return nil, nil // the other store can be initialized empty in a one-store restore
	}
	if state != "ready" {
		return nil, fmt.Errorf("cannot verify deletion evidence with primary state %q", state)
	}
	raw, err := readRestoreFenceSQL(d, ctx, cluster, d.instance, query)
	if err != nil {
		return nil, err
	}
	var rows []restoreFenceRow
	if err := json.Unmarshal([]byte(raw), &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("unreadable tenant deletion evidence")
	}
	return rows, nil
}

func (d checkpointDatabases) restoreWorkloadsStopped(ctx context.Context, eventStore *unstructured.Unstructured) error {
	ns := eventStore.GetNamespace()
	workloads, err := (v2Pause{kube: d.typed, dynamic: d.dyn}).workloads(ctx, ns)
	if err != nil {
		return err
	}
	const toolDeployment = natsStatefulSetName + "-box"
	for _, w := range workloads {
		if w.value != w.stop && (w.field != "replicas" || w.obj.GetName() != toolDeployment) {
			return fmt.Errorf("workload %q is still enabled in %s", w.obj.GetName(), ns)
		}
	}
	broker, err := d.typed.AppsV1().StatefulSets(ns).Get(ctx, natsStatefulSetName, metav1.GetOptions{})
	if err != nil {
		return err
	}
	pods, err := d.typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	var counted int32
	for _, pod := range pods.Items {
		if fenceTerminalPod(&pod) {
			continue
		}
		owner := metav1.GetControllerOf(&pod)
		switch {
		case owner != nil && owner.Kind == "Cluster" && owner.UID != "" && owner.UID == eventStore.GetUID():
		case owner != nil && owner.Kind == "ReplicaSet" && strings.HasPrefix(owner.Name, toolDeployment+"-"):
			// The broker's CLI toolbox can be idle. Account for its connections below.
		case owner != nil && owner.Kind == "StatefulSet" && owner.UID != "" && owner.UID == broker.UID && pod.DeletionTimestamp == nil:
			raw, err := readRestoreBrokerConnections(ctx, d.typed, ns, pod.Name)
			if err != nil {
				return fmt.Errorf("reading broker connections on %s: %w", pod.Name, err)
			}
			var census struct{ Total *int }
			if err := json.Unmarshal(raw, &census); err != nil || census.Total == nil || *census.Total != 0 {
				return fmt.Errorf("broker %s has client connections or its connection count is unreadable", pod.Name)
			}
			counted++
		default:
			return fmt.Errorf("pod %q in %s may still write or pull messages", pod.Name, ns)
		}
	}
	if broker.Spec.Replicas == nil || counted == 0 || counted != *broker.Spec.Replicas {
		return fmt.Errorf("could not verify every broker replica in %s", ns)
	}
	return nil
}

func compareRestoreFences(registry, events []restoreFenceRow) error {
	tenants := make(map[string]restoreFenceRow)
	journal := make(map[restoreFenceKey]string)
	for _, row := range registry {
		if row.Token == "" || row.State != "tenant/active" && row.Epoch == "" {
			return fmt.Errorf("unreadable tenant registry or deletion journal")
		}
		switch row.State {
		case "tenant/active", "tenant/purging":
			folded := strings.ToLower(row.Token)
			if _, exists := tenants[folded]; exists {
				return fmt.Errorf("ambiguous tenant registry for token %q", row.Token)
			}
			tenants[folded] = row
		case "open", "complete":
			journal[row.restoreFenceKey] = row.State
		default:
			return fmt.Errorf("unreadable registry lifecycle for tenant %q", row.Token)
		}
	}
	fences := make(map[restoreFenceKey]bool)
	standing := make(map[string]bool)
	for _, fence := range events {
		if fence.Token == "" || fence.Epoch == "" || fence.State != "standing" && fence.State != "lifted" {
			return fmt.Errorf("unreadable event-store deletion fence")
		}
		fences[fence.restoreFenceKey] = true
		if fence.State == "lifted" {
			continue
		}
		token := strings.ToLower(fence.Token)
		tenant, exists := tenants[token]
		state := journal[fence.restoreFenceKey]
		purging := tenant.State == "tenant/purging" && tenant.restoreFenceKey == fence.restoreFenceKey && state == "open"
		deleted := !exists && state == "complete"
		if standing[token] || !purging && !deleted {
			return fmt.Errorf("standing event-store deletion fence for tenant %q at epoch %s conflicts with the tenant registry", fence.Token, fence.Epoch)
		}
		standing[token] = true
	}
	for key, state := range journal {
		if events != nil && state == "complete" && !fences[key] {
			return fmt.Errorf("completed deletion for tenant %q at epoch %s has no matching event-store fence", key.Token, key.Epoch)
		}
	}
	return nil
}
