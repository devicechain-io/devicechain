// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/fatih/color"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/config"
)

// AnnotationFailedReplayActivation records that failed-event replay is on, as the number of
// this activation. Absent is off.
//
// THE ONE RULE. device-management and event-management must all have stopped between the last
// pod that ran without replay and the first that runs with it: event-management takes the
// newest sequence of each source stream as the cutoff when it first sees a number, and only
// sources after the cutoff are known to have been stored by a replay-aware writer. So:
//   - a run whose two live Deployments do not BOTH run the recorded number issues a new one
//     (settleFailedReplay), recorded before anything moves;
//   - a release that changes the number of either stops both and waits for their pods to be
//     gone before it is submitted (drainForFailedReplay).
//
// A run that dies anywhere leaves the Deployments off the recorded number, so the next run
// starts over with a new one.
const AnnotationFailedReplayActivation = "core.devicechain.io/failed-event-replay"

// failedReplayActivationValue is the chart value that carries the number. It is a string: a
// number this long would pass through a float on its way through Helm's values.
const failedReplayActivationValue = "failedEventReplayActivation"

var failedReplayAreas = []string{"device-management", "event-management"}

// failedReplayDrainTimeout bounds the wait for the two areas' pods to be gone. It is longer
// than the chart's termination grace period.
const failedReplayDrainTimeout = 5 * time.Minute

func formatActivation(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

// recordedFailedReplay reads the declaration's annotation, 0 when replay is off.
func recordedFailedReplay(annotations map[string]string) (int64, error) {
	raw, ok := annotations[AnnotationFailedReplayActivation]
	if !ok {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("the instance declaration's annotation %s is %q, not a number dcctl issued. "+
			"Remove the annotation, then run dcctl upgrade --failed-event-replay to switch replay on",
			AnnotationFailedReplayActivation, raw)
	}
	return n, nil
}

// liveActivation is one Deployment's activation: the number in its pod template, 0 without one.
func liveActivation(d *appsv1.Deployment) int64 {
	for _, c := range d.Spec.Template.Spec.Containers {
		for _, e := range c.Env {
			if e.Name == config.EnvFailedReplayActivation {
				if n, err := strconv.ParseInt(e.Value, 10, 64); err == nil {
					return n
				}
				return -1 // not a number dcctl issues, so it matches none
			}
		}
	}
	return 0
}

// failedReplayDeployments reads the two Deployments that must agree. A missing one is left out.
func failedReplayDeployments(ctx context.Context, typed kubernetes.Interface, instance string) ([]*appsv1.Deployment, error) {
	var out []*appsv1.Deployment
	for _, area := range failedReplayAreas {
		d, err := typed.AppsV1().Deployments(InstanceNamespace(instance)).Get(ctx, area, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading the %s Deployment for failed-event replay: %w", area, err)
		}
		out = append(out, d)
	}
	return out, nil
}

// settleFailedReplay decides this run's activation number: given is the flag, nil to keep what
// is recorded. It writes nothing.
func settleFailedReplay(ctx context.Context, typed kubernetes.Interface, st *State, recorded int64, given *bool) error {
	st.FailedReplayActivation, st.FailedReplayChange = recorded, false
	want := recorded != 0
	if given != nil {
		want = *given
	}
	if !want {
		st.FailedReplayActivation, st.FailedReplayChange = 0, recorded != 0
		return nil
	}
	live, err := failedReplayDeployments(ctx, typed, st.Instance)
	if err != nil {
		return err
	}
	next, settled := max(time.Now().UnixMilli(), recorded+1), recorded != 0 && len(live) == len(failedReplayAreas)
	for _, d := range live {
		n := liveActivation(d)
		settled = settled && n == recorded
		next = max(next, n+1)
	}
	if settled {
		return nil
	}
	st.FailedReplayActivation, st.FailedReplayChange = next, true
	return nil
}

// settleBootstrapFailedReplay is settleFailedReplay for a bootstrap re-run, which keeps what the
// declaration records and has no client of its own yet.
func settleBootstrapFailedReplay(ctx context.Context, st *State, recorded int64) error {
	if recorded == 0 {
		return nil
	}
	_, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return fmt.Errorf("connecting to the cluster to read failed-event replay: %w", err)
	}
	return settleFailedReplay(ctx, typed, st, recorded, nil)
}

// refuseFailedReplayWithoutItsBroker refuses a new activation this run cannot complete: replay
// needs its own broker logins and grants, which only the broker step of an upgrade writes.
func refuseFailedReplayWithoutItsBroker(st *State) error {
	if !st.FailedReplayChange || st.FailedReplayActivation == 0 {
		return nil
	}
	if !appliesInfrastructure(st) {
		return errors.New("failed-event replay needs broker permissions that --skip-infrastructure leaves out. " +
			"Run dcctl upgrade without --skip-infrastructure. Nothing has been changed")
	}
	if sharedLoginRetainedFor(st) {
		return errors.New("failed-event replay needs every service on its own broker login, and this upgrade still " +
			"keeps the shared one. Run dcctl upgrade once without --failed-event-replay, then again with it. Nothing has been changed")
	}
	return nil
}

func sayFailedReplay(c console, st *State) {
	switch {
	case st.FailedReplayActivation == 0 && !st.FailedReplayChange:
		return
	case !st.FailedReplayChange:
		c.printf("  %s %s\n", color.WhiteString("Failed-event replay:"), color.GreenString("on"))
		return
	}
	state := "switching on"
	if st.FailedReplayActivation == 0 {
		state = "switching off"
	}
	c.printf("  %s %s\n", color.WhiteString("Failed-event replay:"), color.YellowString(state+
		": device-management and event-management stop together and start again. Devices keep sending and their "+
		"messages wait, but Console calls to them and new device sign-ins fail for about 1 to 2 minutes"))
}

// recordFailedReplayFor is the bootstrap path's write of the annotation; an upgrade writes it
// with its version (setUpgradeAnnotations).
var recordFailedReplayFor = func(ctx context.Context, kubeContext, instance string, activation int64,
	confirm func(context.Context) error) error {
	dyn, _, _, err := kubeClients(kubeContext)
	if err != nil {
		return fmt.Errorf("connecting to the cluster to record failed-event replay: %w", err)
	}
	return recordFailedReplay(ctx, dyn, instance, activation, confirm)
}

func recordFailedReplay(ctx context.Context, dyn dynamic.Interface, instance string, activation int64,
	confirm func(context.Context) error) error {
	return updateInstanceMetadata(ctx, dyn, instance, "failed-event replay", confirm, func(inst *dcv1beta1.Instance) (bool, error) {
		if inst.Annotations == nil {
			inst.Annotations = map[string]string{}
		}
		return setOrDelete(inst.Annotations, AnnotationFailedReplayActivation, formatActivation(activation)), nil
	})
}

// drainForFailedReplay stops both areas and waits for their pods to be gone when the release
// about to be submitted changes either one's activation. The live Deployments are read here
// and not taken from the plan, which is minutes old. The release sets the replicas back.
func drainForFailedReplay(ctx context.Context, typed kubernetes.Interface, st *State, timeout, poll time.Duration) error {
	live, err := failedReplayDeployments(ctx, typed, st.Instance)
	if err != nil {
		return err
	}
	moves := false
	for _, d := range live {
		moves = moves || liveActivation(d) != st.FailedReplayActivation
	}
	if !moves {
		return nil
	}
	out(ctx).println("Stopping device-management and event-management for the failed-event replay switch")
	ns := InstanceNamespace(st.Instance)
	for _, d := range live {
		if _, err := typed.AppsV1().Deployments(ns).Patch(ctx, d.Name, types.StrategicMergePatchType,
			[]byte(`{"spec":{"replicas":0}}`), metav1.PatchOptions{}); err != nil {
			return fmt.Errorf("stopping %s for the failed-event replay switch: %w. Re-run the same command", d.Name, err)
		}
	}
	deadline := time.Now().Add(timeout)
	for {
		left := ""
		for _, d := range live {
			now, err := typed.AppsV1().Deployments(ns).Get(ctx, d.Name, metav1.GetOptions{})
			if err != nil {
				return fmt.Errorf("waiting for %s to stop: %w. Re-run the same command", d.Name, err)
			}
			if now.Status.ObservedGeneration < now.Generation {
				left = "Deployment " + d.Name
			}
			selector, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
			if err != nil {
				return fmt.Errorf("reading the pod selector of %s: %w", d.Name, err)
			}
			// A ReplicaSet that has not been scaled down yet can still make a pod, so an empty
			// list of pods says nothing before its controller has settled at zero.
			sets, err := typed.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
			if err != nil {
				return fmt.Errorf("waiting for %s to stop: %w. Re-run the same command", d.Name, err)
			}
			for _, rs := range sets.Items {
				if rs.Spec.Replicas == nil || *rs.Spec.Replicas != 0 || rs.Status.Replicas != 0 || rs.Status.ObservedGeneration < rs.Generation {
					left = "ReplicaSet " + rs.Name
				}
			}
			pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
			if err != nil {
				return fmt.Errorf("waiting for %s to stop: %w. Re-run the same command", d.Name, err)
			}
			for _, p := range pods.Items {
				// An evicted or finished pod keeps its object and runs nothing.
				if p.Status.Phase != corev1.PodFailed && p.Status.Phase != corev1.PodSucceeded {
					left = "Pod " + p.Name
				}
			}
		}
		if left == "" {
			return stillHoldsTheCluster(ctx, st, "submitting the release after stopping the event writers")
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not stop within %s, so the failed-event replay switch was not made. "+
				"device-management and event-management are stopped. Once it is gone, re-run the same command", left, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}
