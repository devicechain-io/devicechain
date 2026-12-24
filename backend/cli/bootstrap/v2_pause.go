// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Dormant. Wiring must quiesce external writers and reconcilers, prevent force
// deletion, and revalidate the stop immediately before dispatching migrations.

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

const (
	v2PauseKey = "pause"
	// The NATS chart's shell pod. Like the broker beside it, it writes to no database and keeps running.
	natsBoxDeployment = "dc-nats-box"
	pauseWait         = 5 * time.Minute
)

type pauseSetting struct {
	UID   types.UID
	Value int64 // CronJobs use 0 (enabled) or 1 (suspended).
}

type pauseRecord struct {
	Phase     string
	Workloads map[string]pauseSetting // spec field/name, distinguishing Deployment and CronJob
	Servers   [2]string
	Jobs      map[int32]bool

	Target        pauseTarget
	SubmitStarted bool
}

type v2Pause struct {
	kube    kubernetes.Interface
	dynamic dynamic.Interface
	writers *Writers
	upgrade *State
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
			if resource.Resource == "deployments" && list.Items[i].GetName() == natsBoxDeployment {
				continue
			}
			w := pauseWorkload{api: api, obj: &list.Items[i], field: "replicas"}
			if resource.Resource == "cronjobs" {
				w.field, w.stop = "suspend", 1
			}
			if err := w.readSetting(); err != nil {
				return nil, err
			}
			out = append(out, w)
		}
	}
	// Suspend schedules first, then scale down intake before other workers.
	priority := func(w pauseWorkload) int {
		if w.field == "suspend" {
			return 0
		}
		switch w.obj.GetName() {
		case "frontend", "event-sources", "lwm2m-ingest", "sparkplug-ingest", "mcp", "device-management":
			return 1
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
	restore bool, kubeContext string,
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
	ns := InstanceNamespace(instance)
	if restore {
		switch record.Phase {
		case "", "preparing", "stopping", "stopped", "restoring":
			if record.Workloads == nil {
				return nil
			}
		default:
			return fmt.Errorf("v2 pause phase %q disallows restore", record.Phase)
		}
		if record.Phase != "restoring" {
			if err := save("restoring"); err != nil {
				return err
			}
		}
		workloads, err := p.workloads(ctx, ns)
		if err != nil {
			return err
		}
		return p.restore(ctx, instance, ns, workloads, record, kubeContext, save)
	}
	switch record.Phase {
	case "", "preparing", "stopping":
		if err := p.stop(ctx, instance, ns, kubeContext, &record, save); err != nil {
			return err
		}
	case "stopped", "migration-started", "finalizing":
	case "done":
		return nil
	default:
		return fmt.Errorf("v2 pause phase %q disallows stop", record.Phase)
	}
	if p.upgrade == nil {
		return nil
	}
	return p.advance(ctx, &record, save)
}

func (p v2Pause) stop(ctx context.Context, instance, ns, kubeContext string, record *pauseRecord, save func(string) error) error {
	workloads, err := p.workloads(ctx, ns)
	if err != nil {
		return err
	}
	if p.upgrade != nil {
		if err := p.upgrade.pauseTarget.check(workloads, false); err != nil {
			return err
		}
	}
	if record.Workloads == nil {
		record.Workloads = make(map[string]pauseSetting, len(workloads))
		for _, w := range workloads {
			record.Workloads[w.key()] = pauseSetting{w.obj.GetUID(), w.value}
		}
	}
	if err := p.waitPausePods(ctx, ns, record.Workloads, false); err != nil {
		return err
	}
	db, err := pauseStores(p, ctx, instance, kubeContext)
	if err != nil {
		return err
	}
	servers, err := db.primaries(ctx, record.Servers)
	if err != nil {
		return err
	}
	if record.Servers == [2]string{} {
		if err := db.sessions(ctx, instance, true); err != nil {
			return err
		}
		if err := waitPauseJobs(ctx, db[1], 10*time.Second); err != nil {
			return err
		}
		state, err := pauseJobs(ctx, db[1])
		if err != nil {
			return err
		}
		record.Servers, record.Jobs = servers, state.Jobs
	}
	if record.Phase != "stopping" {
		if st := p.upgrade; st != nil {
			if err := resizeUpgradeLogin(ctx, st, loginResizeGrow); err != nil {
				return err
			}
			if st.bridgeWriters != nil {
				if err := checkBridgeIsolation(ctx, p.dynamic, st); err != nil {
					return err
				}
			}
		}
		// The checks above can take minutes. Save the counts as they are now, so a
		// restore does not undo a change made meanwhile.
		if workloads, err = p.workloads(ctx, ns); err != nil {
			return err
		}
		if len(workloads) != len(record.Workloads) {
			return fmt.Errorf("v2 pause workload identities changed in %s", ns)
		}
		for _, w := range workloads {
			if saved, ok := record.Workloads[w.key()]; !ok || saved.UID != w.obj.GetUID() {
				return fmt.Errorf("v2 pause workload %s was replaced before the stop", w.key())
			}
			record.Workloads[w.key()] = pauseSetting{w.obj.GetUID(), w.value}
		}
		if err := save("stopping"); err != nil {
			return err
		}
	}
	// A job launched since preflight can be cancelled by disable. Its schedule
	// runs it again after restore. Park first, then wait for workers to exit.
	if err := p.setPauseJobs(ctx, db[1], *record, false); err != nil {
		return err
	}
	if err := waitPauseJobs(ctx, db[1], pauseWait); err != nil {
		return err
	}
	for _, w := range workloads {
		if err := p.setPauseWorkload(ctx, w, w.stop); err != nil {
			return err
		}
	}
	for pass := range 2 {
		if pass > 0 {
			if err := sleepCtx(ctx, 3*time.Second); err != nil {
				return err
			}
		}
		if err := p.waitPausePods(ctx, ns, record.Workloads, true); err != nil {
			return err
		}
		if err := db.prove(ctx, instance, *record); err != nil {
			return err
		}
	}
	return save("stopped")
}

func (w pauseWorkload) key() string { return w.field + "/" + w.obj.GetName() }

func (w *pauseWorkload) readSetting() error {
	if w.field == "suspend" {
		on, _, err := unstructured.NestedBool(w.obj.Object, "spec", w.field)
		w.value = 0
		if on {
			w.value = 1
		}
		return err
	}
	n, found, err := unstructured.NestedInt64(w.obj.Object, "spec", w.field)
	w.value = 1
	if found {
		w.value = n
	}
	return err
}

func (p v2Pause) setPauseWorkload(ctx context.Context, w pauseWorkload, value int64) error {
	name, uid := w.obj.GetName(), w.obj.GetUID()
	read := func() error {
		live, err := w.api.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if uid == "" || live.GetUID() != uid || live.GetDeletionTimestamp() != nil {
			return fmt.Errorf("v2 pause workload %s changed before update", name)
		}
		w.obj = live
		return w.readSetting()
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := read(); err != nil || w.value == value {
			return err
		}
		var setting any = value
		if w.field == "suspend" {
			setting = value != 0
		}
		if err := unstructured.SetNestedField(w.obj.Object, setting, "spec", w.field); err != nil {
			return err
		}
		return p.writers.Attempt(ctx, "setting v2 pause state of "+name, 5*time.Second, func(ctx context.Context) error {
			_, err := w.api.Update(ctx, w.obj, metav1.UpdateOptions{})
			if err != nil && read() == nil && w.value == value {
				return nil // the server applied the write before the reply was lost
			}
			return err
		})
	})
}

func (p v2Pause) restore(ctx context.Context, instance, ns string, workloads []pauseWorkload,
	record pauseRecord, kubeContext string, save func(string) error,
) error {
	slices.Reverse(workloads)
	var failures []error
	restoreField := func(field string) {
		for _, w := range workloads {
			if saved, ok := record.Workloads[w.key()]; ok && w.field == field {
				if saved.UID != w.obj.GetUID() {
					failures = append(failures, fmt.Errorf("saved workload %s was replaced", w.key()))
					continue
				}
				failures = append(failures, p.setPauseWorkload(ctx, w, saved.Value))
			}
		}
	}
	readback := func(ctx context.Context, deploymentsOnly bool) error {
		live, err := p.workloads(ctx, ns)
		if err != nil {
			return err
		}
		return restoredPauseWorkloads(record.Workloads, live, deploymentsOnly)
	}
	restoreField("replicas")
	if errors.Join(failures...) == nil {
		err := wait.PollUntilContextTimeout(ctx, time.Second, pauseWait, true, func(ctx context.Context) (bool, error) {
			return readback(ctx, true) == nil, nil
		})
		failures = append(failures, err)
	}
	failures = append(failures, p.restorePauseJobs(ctx, instance, kubeContext, record))
	restoreField("suspend")
	if err := errors.Join(append(failures, readback(ctx, false))...); err != nil {
		return err
	}
	return save("")
}

func (p v2Pause) restorePauseJobs(ctx context.Context, instance, kubeContext string, record pauseRecord) error {
	if len(record.Jobs) == 0 {
		return nil
	}
	db, err := pauseStores(p, ctx, instance, kubeContext)
	if err != nil {
		return err
	}
	return errors.Join(p.setPauseJobs(ctx, db[1], record, true), db.restoredJobs(ctx, record))
}

func restoredPauseWorkloads(saved map[string]pauseSetting, live []pauseWorkload, deploymentsOnly bool) error {
	for key, setting := range saved {
		deployment := strings.HasPrefix(key, "replicas/")
		if deploymentsOnly && !deployment {
			continue
		}
		i := slices.IndexFunc(live, func(w pauseWorkload) bool { return w.key() == key })
		switch {
		case i < 0 || live[i].obj.GetDeletionTimestamp() != nil:
			return fmt.Errorf("saved workload %s is missing, so dcctl cannot return this instance to v1.18. Keep the pause record, and restore the instance from the backup you took before the pause", key)
		case live[i].obj.GetUID() != setting.UID:
			return fmt.Errorf("saved workload %s was replaced, so dcctl cannot return this instance to v1.18. Keep the pause record, and restore the instance from the backup you took before the pause", key)
		case live[i].value != setting.Value:
			return fmt.Errorf("%s has not reached its saved setting", key)
		case deployment:
			var d appsv1.Deployment
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(live[i].obj.Object, &d); err != nil {
				return err
			} else if reason := rolloutUnfinished(&d); reason != "" || setting.Value == 0 && d.Status.Replicas != 0 {
				return fmt.Errorf("%s is still rolling out (%s)", key, reason)
			}
		}
	}
	return nil
}

// Pod absence requires graceful removal. A forced deletion can hide a live writer.
func (p v2Pause) waitPausePods(ctx context.Context, ns string, saved map[string]pauseSetting, stopped bool) error {
	var pending string
	err := wait.PollUntilContextTimeout(ctx, time.Second, pauseWait, true, func(ctx context.Context) (bool, error) {
		live, err := p.workloads(ctx, ns)
		if err != nil {
			return false, err
		}
		if len(saved) != len(live) {
			return false, fmt.Errorf("v2 pause workload identities changed in %s", ns)
		}
		deployments := make(map[types.UID]bool)
		settling := ""
		for _, w := range live {
			if w.obj.GetUID() == "" || saved[w.key()].UID != w.obj.GetUID() || w.obj.GetDeletionTimestamp() != nil || stopped && w.value != w.stop {
				return false, fmt.Errorf("v2 pause workload %s has no stable identity or is still enabled", w.obj.GetName())
			}
			if w.field == "replicas" {
				deployments[w.obj.GetUID()] = true
				// Until its controller has seen the scale-down, it can still create a pod.
				seen, _, _ := unstructured.NestedInt64(w.obj.Object, "status", "observedGeneration")
				pods, _, _ := unstructured.NestedInt64(w.obj.Object, "status", "replicas")
				if stopped && (seen < w.obj.GetGeneration() || pods != 0) {
					settling = "Deployment " + w.obj.GetName() + " has not finished scaling down"
				}
			}
		}
		pending, err = p.pausePods(ctx, ns, deployments, stopped)
		if pending == "" {
			pending = settling
		}
		return pending == "", err
	})
	if err != nil && pending != "" {
		return fmt.Errorf("waiting for v2 pause (%s): %w", pending, err)
	}
	return err
}

func (p v2Pause) pausePods(ctx context.Context, ns string, deployments map[types.UID]bool, stopped bool) (string, error) {
	var pending string
	infra := make(map[types.UID]string)
	replicaSets := make(map[types.UID]bool)
	for _, resource := range []schema.GroupVersionResource{
		{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"},
		{Group: "apps", Version: "v1", Resource: "daemonsets"},
		{Group: "apps", Version: "v1", Resource: "statefulsets"},
		{Version: "v1", Resource: "replicationcontrollers"},
		{Group: "apps", Version: "v1", Resource: "replicasets"},
	} {
		list, err := p.dynamic.Resource(resource).Namespace(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return "", err
		}
		for _, obj := range list.Items {
			if resource.Resource == "statefulsets" && obj.GetName() == natsStatefulSetName {
				infra[obj.GetUID()] = "StatefulSet"
				continue
			}
			if resource.Resource == "replicasets" {
				owner := fenceWorkloadController(&obj, "Deployment")
				if owner != nil && owner.Name == natsBoxDeployment {
					infra[obj.GetUID()] = "ReplicaSet"
					continue
				}
				if owner != nil && deployments[owner.UID] {
					replicaSets[obj.GetUID()] = true
					if replicas, _, _ := unstructured.NestedInt64(obj.Object, "spec", "replicas"); stopped && replicas != 0 {
						pending = "ReplicaSet " + obj.GetName() + " is still scaled up"
					}
					continue
				}
			}
			return "", fmt.Errorf("v2 pause cannot exclude %s %s", resource.Resource, obj.GetName())
		}
	}
	db, err := p.dynamic.Resource(clusterGVR).Namespace(ns).Get(ctx, tsdbClusterName, metav1.GetOptions{})
	if err == nil {
		infra[db.GetUID()] = "Cluster"
	} else if !apierrors.IsNotFound(err) {
		return "", err
	}

	jobs, err := p.kube.BatchV1().Jobs(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	jobUIDs := make(map[types.UID]bool)
	for _, job := range jobs.Items {
		jobUIDs[job.UID] = true
		if pauseJobCondition(job, batchv1.JobComplete, batchv1.JobFailed) {
			continue
		}
		if job.DeletionTimestamp != nil || pauseJobCondition(job, batchv1.JobSuccessCriteriaMet, batchv1.JobFailureTarget) {
			pending = "job " + job.Name + " is finishing"
			continue
		}
		return "", fmt.Errorf("v2 pause cannot exclude active job %s", job.Name)
	}
	pods, err := p.kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	for _, pod := range pods.Items {
		owner := metav1.GetControllerOf(&pod)
		if owner != nil && infra[owner.UID] != "" && infra[owner.UID] == owner.Kind {
			continue
		}
		if owner != nil && owner.Kind == "Job" && owner.APIVersion == "batch/v1" && owner.UID != "" && jobUIDs[owner.UID] {
			if !fenceTerminalPod(&pod) {
				pending = "job pod " + pod.Name + " has yet to exit"
			}
			continue
		}
		if pod.DeletionTimestamp != nil {
			pending = "pod " + pod.Name + " is terminating"
			continue
		}
		if owner := fenceWorkloadController(&pod, "ReplicaSet"); owner != nil &&
			replicaSets[owner.UID] && pod.Labels[areaLabel] != "" {
			if stopped {
				pending = "pod " + pod.Name + " is still present"
			}
			continue
		}
		return "", fmt.Errorf("v2 pause pod %s is still present with missing label or controller", pod.Name)
	}
	return pending, nil
}

func pauseJobCondition(job batchv1.Job, types ...batchv1.JobConditionType) bool {
	return slices.ContainsFunc(job.Status.Conditions, func(c batchv1.JobCondition) bool {
		return c.Status == corev1.ConditionTrue && slices.Contains(types, c.Type)
	})
}
