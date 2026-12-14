// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"maps"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// InstanceReconciler reconciles a Instance object.
//
// Static workload rendering (namespace, ConfigMaps, Deployments, Services per
// functional area) has moved to the Helm chart at deploy/helm/devicechain
// (ADR-022 decision 4); the operator no longer imperatively stamps it. The one
// genuine control-loop responsibility that remains on the Instance is OBSERVED
// STATUS: on every reconcile it reads the chart-rendered Deployments and writes
// what it saw (conditions, per-area replicas and images, the running version) to
// Instance.status. It is the ONLY writer of that status — dcctl asserts intent in
// annotations and claims through a Lease, and never writes status.
//
// 🔴 CONFIG HOT-RELOAD IS NOT ON THAT LIST, AND IT USED TO BE. It was removed
// because it describes something this platform deliberately does not do, and
// naming it as a follow-up told readers to wait for it — the claim reached the
// published docs that way. Configuration lives in two planes and neither one
// reloads in place:
//
//   - The NON-DATABASE config — infrastructure coordinates and credentials — is
//     a mounted file, read ONCE at startup (core.LoadInstanceConfiguration, which
//     says so itself: "hence Load rather than Reload"). A change is adopted by
//     CYCLING THE POD, via the checksum annotations the chart stamps on each
//     per-area Deployment's pod template. Nothing in any service watches, polls
//     or re-reads that file. That is the whole mechanism.
//   - Everything dynamic — per-tenant ceilings, shed priority, DETECT rules,
//     connectors, dashboards, notification policy — is DATABASE-backed and
//     already changes live, with no restart and no operator involvement.
//
// So there is no third thing left for this loop to reload. It could not do it
// anyway: InstanceSpec is cluster-scoped, therefore public, and by its own rule
// holds nothing derived from a secret, so it carries no configuration to
// reconcile from — and the RBAC below covers instances only, not the config
// Secret or ConfigMap.
type InstanceReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// APIReader bypasses the cache for both the status precondition and workload observations.
	APIReader client.Reader
	// Now is the clock; nil means time.Now. Tests set it to move time without waiting.
	Now func() time.Time
}

func (r *InstanceReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

//+kubebuilder:rbac:groups=core.devicechain.io,resources=instances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core.devicechain.io,resources=instances/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=core.devicechain.io,resources=instances/finalizers,verbs=update
//+kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch
//+kubebuilder:rbac:groups=apps,resources=replicasets,verbs=list;watch
//+kubebuilder:rbac:groups="",resources=pods,verbs=list;watch
//+kubebuilder:rbac:groups="",resources=nodes,verbs=get

// Reconcile observes an Instance and writes its OBSERVED status.
//
// Nothing here changes a workload: they are rendered by Helm, and deleting the
// Instance is ordinary resource lifecycle. Each attempt reads the latest Instance
// and observes its workloads. The primary watch filters status-only updates.
//
// Status reflects the workloads the operator sees. The phase annotation tracks
// the intent of a dcctl run.
//
// The operator reads the published broker-certificate expiry dates
// (AnnotationBrokerCertificateNotAfter, AnnotationBrokerCANotAfter). The operator has no
// access to Secrets, so the step that mints or renews the certificate publishes a
// non-secret date and the operator compares it with its OWN clock; the condition it
// writes is therefore an observation about time. The operator also reads the
// published alert routing summary, which contains only receiver kinds.
func (r *InstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var result ctrl.Result
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var err error
		result, err = r.reconcileStatus(ctx, req)
		return err
	})
	return result, client.IgnoreNotFound(err)
}

func (r *InstanceReconciler) reconcileStatus(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	instance := &dcv1.Instance{}
	if err := reader.Get(ctx, req.NamespacedName, instance); err != nil {
		return ctrl.Result{}, err
	}

	workloads := []client.ListOption{
		client.InNamespace(dcv1beta1.InstanceNamespace(instance.Name)),
		client.MatchingLabels{instanceLabel: instance.Name},
	}
	var deployments appsv1.DeploymentList
	var sets appsv1.ReplicaSetList
	var pods corev1.PodList
	for _, list := range []client.ObjectList{&deployments, &sets, &pods} {
		if err := reader.List(ctx, list, workloads...); err != nil {
			return ctrl.Result{}, err
		}
	}
	if snapshotRegressed(instance.Status.Areas, deployments.Items) {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	now := r.now()
	nodes := newNodePlatforms(ctx, reader)
	versions := observedPodVersions(deployments.Items, sets.Items, pods.Items, nodes.of)
	desired := computeStatus(instance, deployments.Items, versions, now)
	// 🔴 TIME IS AN INPUT NO EVENT ANNOUNCES. A certificate crosses its warning window
	// and then its expiry with nothing in the cluster changing, so every pass schedules
	// its own next look (a published expiry is re-read at least hourly).
	_, recheck := certificateVerdict(instance, now)
	// Nor does a node announce that it became readable: a pass that could not read a
	// Pod's node looks again soon, or a platform child stays uncounted until some
	// unrelated event arrives.
	if nodes.unread && (recheck == 0 || recheck > nodeRecheck) {
		recheck = nodeRecheck
	}
	result := ctrl.Result{RequeueAfter: recheck}
	if apiequality.Semantic.DeepEqual(instance.Status, desired) {
		return result, nil
	}
	if !apiequality.Semantic.DeepEqual(instance.Status.LastUpgrade, desired.LastUpgrade) {
		// The lists above are separate API reads. Check the Deployment evidence
		// again after reading the ReplicaSets and Pods before publishing an attempt.
		var current appsv1.DeploymentList
		if err := reader.List(ctx, &current, workloads...); err != nil {
			return ctrl.Result{}, err
		}
		if !maps.Equal(deploymentResourceVersions(deployments.Items), deploymentResourceVersions(current.Items)) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
	}
	patch := client.MergeFromWithOptions(instance.DeepCopy(), client.MergeFromWithOptimisticLock{})
	instance.Status = desired
	if err := r.Status().Patch(ctx, instance, patch); err != nil {
		return ctrl.Result{}, err
	}
	logf.FromContext(ctx).V(1).Info("Updated instance status", "instance", instance.Name)
	return result, nil
}

func snapshotRegressed(areas []dcv1.AreaStatus, ds []appsv1.Deployment) bool {
	prior := make(map[string]*dcv1.DeploymentRevision, len(areas))
	for _, area := range areas {
		prior[area.Name] = area.Deployment
	}
	for i := range ds {
		d := &ds[i]
		old := prior[d.Labels[areaLabel]]
		if old == nil || string(d.UID) != old.UID {
			continue
		}
		current := observedRevision(d)
		if current.Generation < old.Generation ||
			(current.Revision < old.Revision && (current.Revision > 0 || current.Generation == old.Generation)) {
			return true
		}
	}
	return false
}

func deploymentResourceVersions(ds []appsv1.Deployment) map[string]string {
	versions := make(map[string]string, len(ds))
	for _, d := range ds {
		versions[string(d.UID)+"/"+d.Name] = d.ResourceVersion
	}
	return versions
}

// workloadToInstance maps child workload events to the Instance that owns them.
func workloadToInstance(_ context.Context, obj client.Object) []reconcile.Request {
	if id := instanceForWorkload(obj); id != "" {
		return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: id}}}
	}
	return nil
}

func instanceStatusPredicate() predicate.Predicate {
	return predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
		if e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() {
			return true
		}
		oldAnnotations, newAnnotations := e.ObjectOld.GetAnnotations(), e.ObjectNew.GetAnnotations()
		for _, key := range []string{
			dcv1.AnnotationBrokerCertificateNotAfter,
			dcv1.AnnotationBrokerCANotAfter,
			dcv1beta1.AnnotationAlertRouting,
		} {
			old, oldOK := oldAnnotations[key]
			current, currentOK := newAnnotations[key]
			if old != current || oldOK != currentOK {
				return true
			}
		}
		return false
	}}
}

func childWorkloadPredicate(reader client.Reader) predicate.Predicate {
	return predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
		old, current := e.ObjectOld, e.ObjectNew
		if old.GetUID() != current.GetUID() ||
			old.GetLabels()[instanceLabel] != current.GetLabels()[instanceLabel] ||
			old.GetLabels()[areaLabel] != current.GetLabels()[areaLabel] ||
			!apiequality.Semantic.DeepEqual(metav1.GetControllerOf(old), metav1.GetControllerOf(current)) {
			return true
		}
		if pod, ok := old.(*corev1.Pod); ok {
			return !sameRunningContainers(reader, pod, current.(*corev1.Pod))
		}
		return false
	}}
}

// SetupWithManager wires the controller to reconcile on Instance changes.
//
// 🔴 NOTHING REGISTERED HERE MAY WATCH A CRD THAT IS OPTIONAL ON THE CLUSTER, and
// the constraint has already changed shape once. The operator used to be
// installed after the infrastructure apply, so CloudNativePG's CRDs were always
// present by the time this ran; ADR-080 moved the operator to the FRONT of the
// bootstrap so the Instance CRD exists before anything declares an instance, and
// for a while that meant CNPG, cert-manager and the monitoring stack did not exist
// yet when this ran. Today `dcctl install` puts all three in place before any
// bootstrap can start — but a cluster installed --no-cnpg or --no-monitoring
// legitimately never gets them, so a CRD this controller cannot count on is still
// a CRD it must not watch.
//
// A Watches/Owns source registered against a missing CRD does not fail fast and
// does not recover on its own either. controller-runtime retries GetInformer
// every 10s, but the controller wraps that wait in CacheSyncTimeout — 2 minutes
// by default, and this manager sets no override — and when it expires the
// manager returns the error and the process exits. A CRD that lands inside the
// window is picked up; anything slower is a crash-loop until it appears.
//
// Observed state for a resource that MAY be absent is read by an unstructured Get
// on a requeue instead, where the manager's mapper-backed client answers
// meta.IsNoMatchError for a missing CRD and IsNotFound for a missing object.
// Neither is health, and they are different answers: "CloudNativePG is not
// installed" and "the database has not been created yet" call for different
// reports. (clusterArchivePath in the CLI's restore.go is NOT the model — it
// deliberately collapses both into "not there", and it reads through the dynamic
// client, which has no RESTMapper, so a missing resource type comes back as a
// plain 404 and NoMatch never arises there at all.)
func (r *InstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}
	mapWorkload := handler.EnqueueRequestsFromMapFunc(workloadToInstance)
	childPredicate := childWorkloadPredicate(mgr.GetCache())
	return ctrl.NewControllerManagedBy(mgr).
		For(&dcv1.Instance{}, builder.WithPredicates(instanceStatusPredicate())).
		// Deployments are a core API and always present, so watching them is safe where
		// watching an optional CRD is not (above). Only an instance's own functional-area
		// workloads can enqueue anything.
		Watches(&appsv1.Deployment{}, mapWorkload).
		Watches(&appsv1.ReplicaSet{}, mapWorkload, builder.WithPredicates(childPredicate)).
		Watches(&corev1.Pod{}, mapWorkload, builder.WithPredicates(childPredicate)).
		Complete(r)
}
