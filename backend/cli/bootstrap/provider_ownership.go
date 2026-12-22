// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"

	"helm.sh/helm/v3/pkg/release"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

func (l *providerLifecycle) inventory(ctx context.Context, revision int, phase string, requireAll bool) (providerReceipt, error) {
	s := l.state
	s.Operation.Phase = phase
	if phase != "publishing" {
		s.Operation.Withdrawal = nil
	}
	s.Objects = map[string]types.UID{}
	api := l.f.k.CoreV1().Secrets(s.Namespace)
	s.Revision = revision
	helm, err := api.Get(ctx, helmReleaseSecretName(s.Release, revision), metav1.GetOptions{})
	if err != nil || helm.UID == "" || helm.DeletionTimestamp != nil || helm.Type != "helm.sh/release.v1" {
		return s, errRevision
	}
	s.RevisionUID = helm.UID
	s.EscrowFingerprint = ""
	for name, request := range l.state.outputNames() {
		key := "Secret/" + name
		obj, err := api.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) && (!requireAll || l.state.rotationMayOmit(key)) {
			continue
		}
		if err != nil || obj.UID == "" || obj.Name != name || obj.DeletionTimestamp != nil || obj.Immutable == nil || !*obj.Immutable || len(obj.OwnerReferences) != 0 {
			return s, ownershipError(key)
		}
		for k, v := range (providerSecrets{binding: s.Realm, target: s.Operation.Target, cluster: s.Cluster, request: request}).annotations() {
			if obj.Annotations[k] != v {
				return s, ownershipError(key)
			}
		}
		if name == "fleet-provider-intent" {
			fp := string(obj.Data["fingerprint"])
			if raw, e := hex.DecodeString(fp); e != nil || len(raw) != 32 || string(obj.Data["target"]) != s.Operation.Target {
				return s, ownershipError(key)
			}
			s.EscrowFingerprint = fp
		}
		s.Objects[key] = obj.UID
	}
	return s, nil
}

func providerResource(obj *unstructured.Unstructured) schema.GroupVersionResource {
	resource := strings.ToLower(obj.GetKind()) + "s"
	if obj.GetKind() == "NetworkPolicy" {
		resource = "networkpolicies"
	}
	return obj.GroupVersionKind().GroupVersion().WithResource(resource)
}

func routeKey(key string) bool {
	return key == "HTTPRoute/"+issuerRoute || key == "TLSRoute/"+consoleRoute
}

var lifecyclePhases = [...]string{"preparing", "identity", "private", "publishing"}

// Reconstruct the exact provider delta, excluding the shared observer, Gateway,
// input Secrets and ephemeral replicas. A pending revision can still have the
// previous identity spec. Deployed revisions must be complete.
func (r *providerRollout) ownership(ctx context.Context) (providerReceipt, error) {
	l := r.fence.lifecycle
	s, err := l.inventory(ctx, r.last.Version, lifecyclePhases[r.phase], r.phase != providerObserverPhase)
	if err != nil {
		return s, err
	}
	pending := r.last.Info.Status == release.StatusPendingUpgrade
	if r.phase != providerObserverPhase || r.uninstalling() {
		// A pending revision also changes its predecessor's Helm status.
		prev, e := r.c.typed.CoreV1().Secrets(s.Namespace).Get(ctx, helmReleaseSecretName(s.Release, s.Revision-1), metav1.GetOptions{})
		if e != nil || prev.UID == "" || prev.DeletionTimestamp != nil {
			return s, errRevision
		}
		s.PreviousRevisionUID = prev.UID
		rel, e := r.history(ctx, nil).Get(s.Release, s.Revision-1)
		if e != nil || rel.Info == nil {
			return s, errRevision
		}
		priorStatus := rel.Info.Status
		if priorStatus != release.StatusSuperseded && !(pending && (priorStatus == release.StatusDeployed || priorStatus == release.StatusPendingUpgrade)) {
			return s, errRevision
		}
		info := *rel.Info
		info.Status = release.StatusDeployed
		rel.Info = &info
		prior, e := r.identify(rel)
		withdrawing := prior == providerPublishPhase && r.phase == providerPrivatePhase
		rotating := r.rotationTransition() && prior == providerPrivatePhase && (pending || priorStatus != release.StatusPendingUpgrade)
		publishingRotation := pending && s.Operation.Kind == "rotate" && r.phase == providerPublishPhase && prior == providerPrivatePhase
		removing := r.uninstalling() && r.phase == providerObserverPhase && prior == providerPrivatePhase && priorStatus != release.StatusPendingUpgrade
		if e != nil || !rotating && !publishingRotation && !withdrawing && !removing && (prior+1 != r.phase || priorStatus == release.StatusPendingUpgrade) {
			return s, errRevision
		}
	}
	if l.state.Operation.Phase == "withdrawing" && r.phase == providerPublishPhase {
		s.Operation.Phase = "withdrawing"
	}
	// Only the matching rotate command can resume a pending guard
	// adjacent to a complete receipt. A missing route can be reported only
	// when Helm and the receipt agree on both acknowledged UIDs.
	guarded := r.phase == providerPublishPhase && r.o.Operation == "rotate" && r.record.Rotation != ""
	if l.state.Operation.Phase == completedPhase && (pending && !guarded || r.phase != providerPublishPhase && !r.uninstalling() && l.state.Operation.Kind != "restore") {
		return s, errRevision
	}
	for key, obj := range r.phases[providerPrivatePhase].objects {
		if r.phases[providerObserverPhase].objects[key] != nil {
			continue
		}
		wanted := r.phases[r.phase].objects[key]
		if r.sourceRevision(r.last.Version) {
			wanted = r.source.phases[r.phase].objects[key]
		}
		live, e := r.c.dyn.Resource(providerResource(obj)).Namespace(r.p.Namespace).Get(ctx, obj.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(e) && (wanted == nil || pending && r.phase != providerPublishPhase || r.uninstalling() && r.phase == providerPrivatePhase) {
			continue
		}
		if e != nil || wanted == nil || !r.owned(live) || live.GroupVersionKind() != wanted.GroupVersionKind() {
			return s, ownershipError(key)
		}
		if r.uninstalling() && live.GetKind() == "StatefulSet" {
			if err := retainBroker(live); err != nil {
				return s, err
			}
		}
		// A Deployment's last environment entry is injected after rendering.
		// Compare all chart entries here. The full pin and template are
		// verified against the current inputs before serving.
		if live.GetKind() == "Deployment" {
			if !removeServingPin(live) {
				return s, ownershipError(key)
			}
		}
		if !containsDesired(live.Object, wanted.Object) && !r.drainedDeployment(live, key) {
			prev := r.previousObject(key)
			if !pending || r.phase != providerPrivatePhase || prev == nil || !containsDesired(live.Object, prev.Object) {
				return s, ownershipError(key)
			}
		}
		s.Objects[key] = live.GetUID()
	}
	for i, t := range r.routes {
		key := t.kind + "/" + t.name
		if l.state.Operation.Phase == completedPhase && r.o.Operation == "rotate" &&
			(r.record.UID[i] == "" || r.record.UID[i] != l.state.Objects[key]) {
			return s, ownershipError(key)
		}
		live, e := r.c.dyn.Resource(t.gvr).Namespace(r.p.Namespace).Get(ctx, t.name, metav1.GetOptions{})
		if apierrors.IsNotFound(e) {
			continue
		}
		if e != nil || r.phase != providerPublishPhase {
			return s, fmt.Errorf("foreign route: %w", ownershipError(key))
		}
		// Pending publication and withdrawal are reconciled directly from
		// Helm. In particular, a lost POST reply cannot populate Objects.
		if pending && (!guarded || r.record.UID[i] == "") || s.Operation.Phase == "withdrawing" {
			continue
		}
		if !r.routeOwner(live, i) || r.record.UID[i] == "" {
			return s, ambiguousRoute(key)
		}
		s.Objects[key] = live.GetUID()
	}
	pvc, e := r.c.typed.CoreV1().PersistentVolumeClaims(s.Namespace).Get(ctx, brokerClaim, metav1.GetOptions{})
	key := "PersistentVolumeClaim/" + brokerClaim
	if apierrors.IsNotFound(e) && (r.phase == providerObserverPhase || pending && r.phase == providerIdentityPhase) {
		return s, nil
	}
	// Retain-policy StatefulSet claims have no controller reference. Prove
	// the link through the actual ordinal-zero pod and its volume instead.
	if e == nil && l.state.Objects[key] != "" {
		if err := retainedClaim(pvc, l.state.Objects[key]); err != nil {
			return s, err
		}
		if r.phase == providerObserverPhase || r.uninstalling() || pending && r.phase == providerIdentityPhase && s.Session > 0 {
			s.Objects[key] = pvc.UID
			return s, nil
		}
	}
	if e != nil || pvc.UID == "" || pvc.DeletionTimestamp != nil || pvc.Labels["app.kubernetes.io/name"] != brokerService || s.Objects["StatefulSet/"+brokerService] == "" {
		return s, ownershipError(key)
	}
	pod, e := r.c.typed.CoreV1().Pods(s.Namespace).Get(ctx, brokerService+"-0", metav1.GetOptions{})
	if e == nil {
		owner := fenceWorkloadController(pod, "StatefulSet")
		if owner != nil && owner.UID == s.Objects["StatefulSet/"+brokerService] {
			for _, v := range pod.Spec.Volumes {
				if v.Name == "store" && v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == brokerClaim {
					s.Objects[key] = pvc.UID
					return s, nil
				}
			}
		}
	}
	return s, ownershipError(key)
}

func (r *providerRollout) inspect(ctx context.Context) error {
	kind := "install"
	if r.o.Operation == "uninstall" {
		kind = "uninstall"
	}
	if err := r.fence.inspect(ctx, r.p, r.o.Request, kind, r.img.operator.Tag); err != nil {
		return err
	}
	l := r.fence.lifecycle
	if kind == "uninstall" && l.current == nil {
		return errReceipt
	}
	if r.img.session != l.state.Session {
		r.img.session = l.state.Session
		if err := r.render(r.chart); err != nil {
			return err
		}
	}
	if err := r.readRevision(ctx); err != nil {
		return err
	}
	live, err := r.ownership(ctx)
	if err != nil {
		return err
	}
	if err = r.fence.lifecycle.compareInventory(live, true); err != nil {
		return err
	}
	r.before = live
	r.started = false
	r.fence.observer = r.checkRelease
	return nil
}

func (r *providerRollout) start(ctx context.Context) error {
	if err := r.guard(ctx); err != nil {
		return err
	}
	live, err := r.ownership(ctx)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(r.before, live) {
		return errReceipt
	}
	r.started = true
	return r.fence.lifecycle.start(ctx, live)
}

func removeServingPin(live *unstructured.Unstructured) bool {
	containers, _, _ := unstructured.NestedSlice(live.Object, "spec", "template", "spec", "containers")
	if len(containers) != 1 {
		return false
	}
	container, _ := containers[0].(map[string]any)
	env, _ := container["env"].([]any)
	if len(env) == 0 {
		return false
	}
	pin, _ := env[len(env)-1].(map[string]any)
	if pin["name"] != "DC_PROVIDER_SERVING_PIN" {
		return false
	}
	container["env"] = env[:len(env)-1]
	if unstructured.SetNestedSlice(live.Object, containers, "spec", "template", "spec", "containers") != nil {
		return false
	}
	return true
}
