// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// Missing Helm history or a lost lifecycle ConfigMap cannot make orphaned
// provider outputs safe to uninstall through the observer command.
func (c dynamicFleetCluster) noRetainedProvider(ctx context.Context, ns string) error {
	for resource, names := range map[string][]string{
		"configmaps":             {reservationName, lifecycleName},
		"persistentvolumeclaims": {brokerClaim},
		"secrets":                providerOutputs,
	} {
		api := c.dyn.Resource(v1.SchemeGroupVersion.WithResource(resource)).Namespace(ns)
		for _, name := range names {
			if _, err := api.Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				return fmt.Errorf("cannot rule out provider state at %s/%s. Keep the observer in place", resource, name)
			}
		}
	}
	return nil
}

// UninstallProvider returns the same release to observer values. Helm's
// uninstall action would delete the observer and purge its history.
func UninstallProvider(ctx context.Context, o ProviderInstallOptions, out io.Writer) error {
	return uninstallProvider(ctx, o, out, connectProviderInstall)
}

func uninstallProvider(ctx context.Context, o ProviderInstallOptions, out io.Writer, connect func(string) (providerInstallCluster, error)) error {
	o.Operation = "uninstall"
	p, err := o.load()
	if err != nil {
		return fmt.Errorf("check --plan, --request and --namespace %s: %w", o.Namespace, err)
	}
	c, err := connect(o.Context)
	if err != nil {
		return errTarget
	}
	if _, err = fmt.Fprintln(out, "Provider uninstall targets namespace", p.Namespace); err != nil {
		return err
	}
	if err = o.recoverPublication(ctx, c, p); err != nil {
		return err
	}
	if err = checkProviderHistory(ctx, c.typed.CoreV1().Secrets(p.Namespace)); err != nil {
		return err
	}
	img, problems := providerInstallImages(StampedReleaseManifest())
	if len(problems) != 0 {
		return errors.Join(problems...)
	}
	return deployProvider(ctx, o, p, c, img, out, liveProviderSteps())
}

func (s providerReceipt) origin() string { return s.installID() }

func (r *providerRollout) origin() string {
	if r.fence != nil && r.fence.lifecycle != nil && r.fence.lifecycle.state.Origin != "" {
		return r.fence.lifecycle.state.Origin
	}
	return r.o.Request
}

func (r *providerRollout) uninstalling() bool { return r.o.Operation == "uninstall" }

var errRotationHandoff = errors.New("provider uninstall and reattachment after a rotation, including an aborted rotation, are unsupported")

// Even an abort followed by an upgrade leaves InstallRequest and the
// spent rotation requests, although it may have no generation overrides.
func (s providerReceipt) hasRotation() bool {
	return s.Operation.Kind == "rotate" || s.Rotation != nil || s.InstallRequest != "" || len(s.Generations) != 0 || len(s.UsedRequests) != 0
}

// A consistency check on the public history across operation changes.
// The reservation, lease and receipt CAS still establish ownership.
func (s providerReceipt) handoffDigest() string {
	return providerHash([]any{s.Origin, s.Version, s.Lineage, s.Retired, s.PreviousSession, s.Session, s.Operation.Kind, s.Operation.Request})
}

func (s providerReceipt) validHandoff() bool {
	if s.Handoff == "" {
		return s.PreviousSession == 0 && (s.Lineage == nil || s.Operation.Kind == "rotate")
	}
	l, op := s.Lineage, s.Operation
	if l == nil || s.hasRotation() || s.Origin == "" || s.BackupPair != "" || s.ReservationUID == "" || s.EscrowFingerprint == "" ||
		!validUpgradeHistory(s.Origin, l.Request, l.Observer, l.Previous) || len(s.Retired) == 0 || s.Retired[0] != l.Request ||
		op.Request == s.Origin || slices.Contains(l.Previous, op.Request) || s.Handoff != s.handoffDigest() {
		return false
	}
	if op.Phase == completedPhase && (op.Pending != "" || op.NextPhase != "" || op.Withdrawal != nil) {
		return false
	}
	switch op.Kind {
	case "install":
		return s.Session > 0 && s.PreviousSession >= 0 && s.PreviousSession < s.Session && len(s.Retired)%2 == 0
	case "uninstall":
		return s.PreviousSession == 0 && len(s.Retired)%2 == 1 && (s.Session == 0) == (len(s.Retired) == 1) && op.Phase != "identity"
	}
	return false
}

// A completed receipt may change hands only at these boundaries.
// Preserve the old request for immutable stamps and key derivation. Every
// request the lineage has completed stays spent, so a stale retry of an
// earlier uninstall or reattachment cannot act on a later one's console.
// The one exception is a restore, whose own request publishes it.
func (s *providerReceipt) advance(next providerOperation) bool {
	old := s.Operation
	if s.hasRotation() || old.Phase != completedPhase || old.Pending != "" || old.NextPhase != "" || old.Withdrawal != nil || old.Target != next.Target || s.ReservationUID == "" || s.EscrowFingerprint == "" {
		return false
	}
	fresh := !s.usedRequest(next.Request) && !slices.Contains(s.Retired, next.Request)
	switch {
	case (old.Kind == "install" || old.Kind == "upgrade") && s.validUpgrade() && next.Kind == "uninstall" && fresh:
		next.Phase = "publishing"
		s.Lineage = s.lastUpgrade()
		s.PreviousSession = 0
	case old.Kind == "uninstall" && next.Kind == "install" && fresh:
		if s.Lineage != nil {
			s.PreviousSession = s.Session
		}
		s.Session = s.Revision
	case old.Kind == "restore" && next.Kind == "install" && next.Request == old.Request && s.BackupPair != "":
	default:
		return false
	}
	s.Origin = s.origin()
	if old.Request != next.Request && old.Request != s.Origin && !slices.Contains(s.Retired, old.Request) {
		s.Retired = append(slices.Clone(s.Retired), old.Request)
	}
	s.Operation = next
	if s.Lineage != nil {
		s.Handoff = s.handoffDigest()
	}
	return true
}

func retainedClaim(pvc *v1.PersistentVolumeClaim, uid types.UID) error {
	if uid == "" || pvc.UID != uid || pvc.DeletionTimestamp != nil || len(pvc.OwnerReferences) != 0 || pvc.Labels["app.kubernetes.io/name"] != brokerService {
		return ownershipError("PersistentVolumeClaim/" + brokerClaim)
	}
	return nil
}

func retainBroker(obj *unstructured.Unstructured) error {
	for _, field := range []string{"whenDeleted", "whenScaled"} {
		value, found, err := unstructured.NestedString(obj.Object, "spec", "persistentVolumeClaimRetentionPolicy", field)
		if err != nil || found && value != "Retain" {
			return ownershipError("StatefulSet/" + brokerService)
		}
	}
	return nil
}

var errOldProvider = errors.New("provider workloads remain or inventory incomplete. Wait for all provider pods and controllers to disappear and retry")

// This is a dedicated namespace. Inspect without selectors, including
// terminating pods, orphans and controllers with missing or changed labels.
// Only the observer's own ReplicaSets and pods may survive.
func providerGone(ctx context.Context, k kubernetes.Interface, ns string) error {
	if !providerWritersOffline(ctx, k, ns) {
		return errOldProvider
	}
	apps := k.AppsV1()
	for _, name := range []string{providerService, identityService} {
		if _, err := apps.Deployments(ns).Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			return errOldProvider
		}
	}
	if _, err := apps.StatefulSets(ns).Get(ctx, brokerService, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		return errOldProvider
	}
	return providerReplicas(ctx, k, ns, nil)
}

// While published, a pod must belong to the pinned broker or to a
// ReplicaSet of a known Deployment. With no provider owners only the
// observer is allowed, even for pods with no labels.
func providerReplicas(ctx context.Context, k kubernetes.Interface, ns string, owners map[string]types.UID) error {
	apps := k.AppsV1()
	sets, err := apps.ReplicaSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil || sets.Continue != "" {
		return errOldProvider
	}
	allowed := map[types.UID]string{}
	for i := range sets.Items {
		rs := &sets.Items[i]
		owner := fenceWorkloadController(rs, "Deployment")
		if owner == nil || owner.UID == "" || rs.UID == "" {
			return contradicts(errOldProvider)
		}
		switch owner.Name {
		case "devicechain-fleet-manager":
			dep, e := apps.Deployments(ns).Get(ctx, owner.Name, metav1.GetOptions{})
			if e != nil || dep.UID != owner.UID {
				return refuse(e, errOldProvider)
			}
		case providerService, identityService:
			if owners["Deployment/"+owner.Name] != owner.UID {
				return contradicts(errOldProvider)
			}
		default:
			return contradicts(errOldProvider)
		}
		allowed[rs.UID] = owner.Name
	}
	pods, err := k.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil || pods.Continue != "" {
		return errOldProvider
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if owner := fenceWorkloadController(pod, "StatefulSet"); owner != nil && owner.UID != "" && owner.UID == owners["StatefulSet/"+brokerService] && pod.Name == brokerService+"-0" && pod.DeletionTimestamp == nil {
			continue
		}
		owner := fenceWorkloadController(pod, "ReplicaSet")
		if owner == nil || allowed[owner.UID] == "" {
			return contradicts(errOldProvider)
		}
		if name := allowed[owner.UID]; name != "devicechain-fleet-manager" && (pod.DeletionTimestamp != nil || pod.Labels["app.kubernetes.io/name"] != name) {
			if pod.DeletionTimestamp != nil {
				return errOldProvider // ours, and still stopping
			}
			return contradicts(errOldProvider)
		}
	}
	return nil
}

// Foreground deletion lets the garbage collector remove whatever a deleted
// controller owns. Everything uninstall retains must be owned by nothing,
// checked before the first deletion and again before and after each one.
func (l *providerLifecycle) retainedUnowned(ctx context.Context) error {
	s := l.state
	core := l.f.k.CoreV1()
	api := core.Secrets(s.Namespace)
	history, err := api.List(ctx, metav1.ListOptions{LabelSelector: releaseHistorySelector})
	if err != nil || history.Continue != "" {
		return errRevision
	}
	current := helmReleaseSecretName(s.Release, s.Revision)
	found := false
	for _, obj := range history.Items {
		if len(obj.OwnerReferences) != 0 {
			return ownershipError("Secret/" + obj.Name)
		}
		found = found || obj.Name == current && obj.UID == s.RevisionUID && obj.DeletionTimestamp == nil
	}
	if !found {
		return ownershipError("Secret/" + current)
	}
	for _, name := range slices.Concat(providerTLSSecrets, []string{"fleet-provider-operator", providerFinalizerSecret}) {
		obj, err := api.Get(ctx, name, metav1.GetOptions{})
		// The finalizer is optional. During withdrawal a confirmed absence
		// leaves no input for route deletion to garbage collect.
		if apierrors.IsNotFound(err) && (name == providerFinalizerSecret || s.Operation.Phase == "withdrawing") {
			continue
		}
		if err != nil || obj.DeletionTimestamp != nil || len(obj.OwnerReferences) != 0 {
			return ownershipError("Secret/" + name)
		}
	}
	for name := range s.outputNames() {
		key := "Secret/" + name
		if s.Objects[key] == "" && !s.rotationMayOmit(key) {
			return ownershipError(key)
		}
	}
	for key, uid := range s.Objects {
		name, ok := strings.CutPrefix(key, "Secret/")
		if !ok {
			continue
		}
		obj, err := api.Get(ctx, name, metav1.GetOptions{})
		if err != nil || !unownedProviderSecret(obj) || obj.UID != uid {
			return ownershipError(key)
		}
	}
	pvc, err := core.PersistentVolumeClaims(s.Namespace).Get(ctx, brokerClaim, metav1.GetOptions{})
	if err != nil || retainedClaim(pvc, s.Objects["PersistentVolumeClaim/"+brokerClaim]) != nil {
		return ownershipError("PersistentVolumeClaim/" + brokerClaim)
	}
	for _, name := range []string{lifecycleName, reservationName} {
		cm, err := core.ConfigMaps(s.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil || len(cm.OwnerReferences) != 0 {
			return fmt.Errorf("ConfigMap/%s conflicts with %w", name, errReceipt)
		}
	}
	return nil
}

func (r *providerRollout) checkUninstall(ctx context.Context) error {
	if err := r.checkRelease(ctx); err != nil {
		return err
	}
	if err := r.fence.lifecycle.retainedUnowned(ctx); err != nil {
		return err
	}
	if err := r.certificates(ctx); err != nil {
		return err
	}
	g, err := r.gateway(ctx)
	if err != nil {
		return err
	}
	r.proof = g
	if err = r.verify(ctx, false); err != nil {
		return err
	}
	s := r.fence.lifecycle.state
	if s.Objects["PersistentVolumeClaim/"+brokerClaim] == "" {
		return errReceipt
	}
	if r.phase == providerPublishPhase {
		// A retry can find either or both routes absent. Never let the
		// withdrawal loop remove a peer before checking both names.
		if w := s.Operation.Withdrawal; w != nil && *w != *r.withdrawal() {
			return errReceipt
		}
		for i, t := range r.routes {
			key := t.kind + "/" + t.name
			if r.record.UID[i] == "" || s.Operation.Withdrawal == nil && s.Objects[key] != r.record.UID[i] {
				return ownershipError(key)
			}
			obj, e := r.c.dyn.Resource(t.gvr).Namespace(r.p.Namespace).Get(ctx, t.name, metav1.GetOptions{})
			if !apierrors.IsNotFound(e) && (e != nil || !r.routeOwner(obj, i)) {
				return ambiguousRoute(key)
			}
		}
		if s.Operation.Phase != "withdrawing" {
			if err = providerReplicas(ctx, r.c.typed, r.p.Namespace, s.Objects); err != nil {
				return err
			}
			if r.versions, err = r.secretVersions(ctx); err != nil {
				return err
			}
			if err = r.backendTLS(ctx, g); err != nil {
				return err
			}
			if err = r.publishedWorkload(ctx, r.record.Workload); err != nil {
				return err
			}
		}
		// The operator may have closed a route by hand when a recheck or this
		// command could not. An absent route is what uninstall is here for.
		return r.exposureOf(ctx, 2, true)
	}
	if r.phase == providerObserverPhase {
		if err = providerGone(ctx, r.c.typed, r.p.Namespace); err != nil {
			return err
		}
	}
	return r.exposure(ctx, 0)
}

func (r *providerRollout) uninstall(ctx context.Context) error {
	if err := r.checkUninstall(ctx); err != nil {
		return err
	}
	if err := r.start(ctx); err != nil {
		return err
	}
	if r.phase == providerPublishPhase {
		if err := r.withdraw(ctx); err != nil {
			return err
		}
	}
	if err := r.boundary(ctx, 0); err != nil {
		return err
	}
	if r.phase == providerPrivatePhase {
		if err := r.finish(ctx); err != nil {
			return err
		}
		if err := r.removePrivate(ctx); err != nil {
			return err
		}
		if err := r.begin(ctx, providerObserverPhase); err != nil {
			return err
		}
	}
	if r.phase != providerObserverPhase {
		return errRevision
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	if err := providerGone(ctx, r.c.typed, r.p.Namespace); err != nil {
		return err
	}
	if err := r.boundary(ctx, 0); err != nil {
		return err
	}
	live, err := r.ownership(ctx)
	if err != nil {
		return err
	}
	return r.fence.lifecycle.complete(ctx, live)
}

// Keep the private revision as the deletion inventory until everything
// has drained. NetworkPolicies outlive the pods they isolate.
func (r *providerRollout) removePrivate(ctx context.Context) error {
	objects := r.phases[providerPrivatePhase].objects
	keys := slices.Sorted(maps.Keys(objects))
	for _, kind := range []string{"Deployment", "StatefulSet", "Service", "ConfigMap", "ServiceAccount", "NetworkPolicy"} {
		if kind == "Service" {
			if err := r.until(ctx, func(ctx context.Context) error { return providerGone(ctx, r.c.typed, r.p.Namespace) }); err != nil {
				return err
			}
		}
		for _, key := range keys {
			obj := objects[key]
			if obj.GetKind() != kind || r.phases[providerObserverPhase].objects[key] != nil {
				continue
			}
			if err := r.deletePrivate(ctx, key, obj); err != nil {
				return err
			}
		}
	}
	live, err := r.ownership(ctx)
	if err != nil {
		return err
	}
	if err = r.fence.lifecycle.compare(live); err != nil {
		return err
	}
	for key := range live.Objects {
		if !strings.HasPrefix(key, "Secret/") && key != "PersistentVolumeClaim/"+brokerClaim {
			return ownershipError(key)
		}
	}
	return nil
}

func (r *providerRollout) deletePrivate(ctx context.Context, key string, obj *unstructured.Unstructured) error {
	l := r.fence.lifecycle
	uid := l.state.Objects[key]
	api := r.c.dyn.Resource(providerResource(obj)).Namespace(r.p.Namespace)
	get := func(ctx context.Context) (*unstructured.Unstructured, error) {
		return api.Get(ctx, obj.GetName(), metav1.GetOptions{})
	}
	live, err := get(ctx)
	if uid == "" && apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil || uid == "" || live.GetUID() != uid || !r.owned(live) {
		return ownershipError(key)
	}
	if obj.GetKind() == "StatefulSet" {
		if err = retainBroker(live); err != nil {
			return err
		}
		pvc, e := r.c.typed.CoreV1().PersistentVolumeClaims(r.p.Namespace).Get(ctx, brokerClaim, metav1.GetOptions{})
		if e != nil || retainedClaim(pvc, l.state.Objects["PersistentVolumeClaim/"+brokerClaim]) != nil {
			return errReceipt
		}
	}
	if err = l.retainedUnowned(ctx); err != nil {
		return err
	}
	if err = l.plan(ctx, "delete "+key, ""); err != nil {
		return err
	}
	rv := live.GetResourceVersion()
	foreground := metav1.DeletePropagationForeground
	err = providerWrite(ctx, r.fence.claim, key, func(ctx context.Context) error {
		return api.Delete(ctx, obj.GetName(), metav1.DeleteOptions{PropagationPolicy: &foreground, Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
	})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("%s deletion unconfirmed", key)
	}
	if err = r.until(ctx, func(ctx context.Context) error {
		if _, e := get(ctx); apierrors.IsNotFound(e) {
			return nil
		}
		return ownershipError(key)
	}); err != nil {
		return err
	}
	// An owner reference added while the delete was settling.
	if err = l.retainedUnowned(ctx); err != nil {
		return err
	}
	return l.observed(ctx, key, "", "")
}

func (r *providerRollout) reportRetained(out io.Writer) error {
	s := r.fence.lifecycle.state
	if s.Operation.Phase != completedPhase || r.phase != providerObserverPhase {
		return errReceipt
	}
	_, err := fmt.Fprintf(out, "Observer only. Provider routes and workloads removed. Kept namespace %s, Helm history, identity database %s, Fleet database %s, broker PVC %s, encrypted escrow, ConfigMaps %s and %s, and Secrets %s.\n", s.Namespace, s.Identity.Database, s.Fleet.Database, brokerClaim, lifecycleName, reservationName, strings.Join(s.outputs(), ", "))
	if err != nil {
		return errors.New("could not write provider retention summary")
	}
	return nil
}
