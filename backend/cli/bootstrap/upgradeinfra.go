// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/hashicorp/terraform-exec/tfexec"
	tfjson "github.com/hashicorp/terraform-json"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"
)

// What `dcctl upgrade` applies below the chart: the instance's OpenTofu root — its
// message broker and its event store.
//
// 🔴 THIS IS WHERE A RELEASE'S BROKER AND EVENT STORE CHANGES REACH A RUNNING INSTANCE,
// AND BEFORE IT NOTHING DID. Only `dcctl bootstrap` applied the instance root, and it
// refuses an instance that is already running, so a release that changed the NATS
// servers' resources or the event store's settings changed only instances built after
// it. An upgraded instance kept its old broker and store configuration and nothing said
// so — drift the operator could not see.
//
// 🔑 IT REUSES BOOTSTRAP'S APPLY AND FEEDS IT WHAT THE INSTANCE IS RUNNING ON. The root,
// its fences and its variables are bootstrap's (openInstanceRoot, instanceRootVars); what
// differs is where each input comes from. A bootstrap mints or derives them; an upgrade
// reads them back from the running instance — the broker's authority and logins, the
// path its event store archives under, the sizes of its volumes, the recovery source of
// a restored store — because an input this verb got wrong would not fail. It would
// reconfigure the instance: a broker with no auth, an archiver retargeted at a prefix
// holding no base backup, a volume asked to shrink.
//
// Plan under the cluster lock, before recording the upgrade or applying infrastructure.
// The plan is saved, judged (reviewUpgradePlan) and only then applied — the saved plan,
// not a second computation of it — so what was judged is what runs.

const (
	// natsReleaseAddress is the broker in the instance root's state, as
	// tsdbReleaseAddress (destroy_infra.go) is the event store. A plan that would CREATE
	// either is a plan made against a state that does not describe the running instance.
	natsReleaseAddress = "module.nats.helm_release.nats"

	// upgradePlanPattern names the saved plan, beside the state in the instance's own
	// directory (mode 0700); the star is filled in per run. It carries bcrypt hashes and the
	// CA, as the state does, and is removed when the upgrade ends.
	//
	// Keep a distinct file for each plan, including an admission retry.
	upgradePlanPattern = "upgrade-*.tfplan"

	// brokerRolloutTimeout matches the nats release's own timeout
	// (modules/nats/main.tf), which is sized for a rolling restart of every server.
	brokerRolloutTimeout = 15 * time.Minute
	// brokerClaimGrowTimeout is how long the claims get, after the servers are ready, to show the
	// capacity they asked for (a filesystem resize finishes seconds after a pod mounts the claim).
	brokerClaimGrowTimeout = 2 * time.Minute
)

// liveVolumes are the sizes an existing instance's volumes have.
type liveVolumes struct{ JetStream, EventStore string }

// volumeSize is the size an apply passes for one volume: the size the volume already
// has, when it has one, or what this run would otherwise pass.
//
// 🔴 AN UPGRADE NEVER RESIZES A VOLUME. Growing one is a disk and cost decision some
// StorageClasses refuse, and a JetStream volume cannot change at all — a StatefulSet's
// volumeClaimTemplates are immutable, so the broker's release would fail outright. And
// an event store an operator grew by hand would be asked to SHRINK back to the default.
//
// 🔑 THE LIVE SIZE IS PASSED ONLY WHEN IT DIFFERS BY VALUE. The API server returns a
// canonical quantity — a volume created at 16384Mi reads back as 16Gi — and the broker's
// file-store ceiling is derived from the size STRING (90% of its magnitude, in its unit).
// Passing the read-back spelling would turn 14745Mi into 14Gi: a config change that rolls
// the broker and lowers its ceiling, over a volume that did not change. So a live size
// equal to what would otherwise be passed yields that, spelled as it always was — and a
// live size that differs arrives here already spelled as the state recorded it
// (spellVolumesAsRecorded), for the same reason.
func volumeSize(live, otherwise string) string {
	if live == "" {
		return otherwise
	}
	if otherwise != "" {
		l, lerr := resource.ParseQuantity(live)
		o, oerr := resource.ParseQuantity(otherwise)
		if lerr == nil && oerr == nil && l.Cmp(o) == 0 {
			return otherwise
		}
	}
	return live
}

// liveInfra is what the instance's broker and event store are running as.
type liveInfra struct {
	// Broker is nil only when the StatefulSet is gone but the broker's volume claims are
	// not: the state the documented volume-growth recipe (delete the StatefulSet with
	// --cascade=orphan, patch the claims) leaves behind. BrokerClaims then carry the
	// volume size, and the apply recreates the StatefulSet.
	Broker       *appsv1.StatefulSet
	BrokerClaims []corev1.PersistentVolumeClaim
	BrokerPods   []corev1.Pod
	EventStore   *unstructured.Unstructured
	// StoreImages are the postgres container images of the event store's pods.
	StoreImages []string
}

// readLiveInfra reads the instance's broker and event store. Indirected like
// readLiveArchiveState, so the decisions made from it can be exercised without a cluster.
var readLiveInfra = func(ctx context.Context, kubeContext, instance string) (liveInfra, error) {
	dyn, _, typed, err := kubeClients(kubeContext)
	if err != nil {
		return liveInfra{}, fmt.Errorf("connecting to the cluster to read the instance's broker and event store: %w", err)
	}
	return readInfraFrom(ctx, typed, dyn, InstanceNamespace(instance))
}

// readInfraFrom is readLiveInfra against given clients. A missing broker or event store
// is an ERROR, not an absence: an instance without them is not one this verb can keep
// the volumes of, and treating it as "nothing to keep" would hand the apply the roots'
// defaults.
func readInfraFrom(ctx context.Context, typed kubernetes.Interface, dyn dynamic.Interface, ns string) (liveInfra, error) {
	var out liveInfra
	sts, err := typed.AppsV1().StatefulSets(ns).Get(ctx, natsStatefulSetName, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		// 🔴 A MISSING STATEFULSET IS NOT ALWAYS A MISSING BROKER. Growing the JetStream volume
		// is documented as: delete the StatefulSet with --cascade=orphan (its claims and pods
		// stay), patch the claims, run the upgrade again. That upgrade must be able to START
		// from exactly that state, or the recipe cannot be completed. The claims are then the
		// record of the volume's size, and the apply recreates the StatefulSet from them.
		claims, pods, cerr := orphanedBroker(ctx, typed, ns)
		if cerr != nil {
			return liveInfra{}, cerr
		}
		if len(claims) == 0 {
			return liveInfra{}, fmt.Errorf("reading the broker (StatefulSet %s/%s): %w", ns, natsStatefulSetName, err)
		}
		out.BrokerClaims, out.BrokerPods = claims, pods
	case err != nil:
		return liveInfra{}, fmt.Errorf("reading the broker (StatefulSet %s/%s): %w", ns, natsStatefulSetName, err)
	default:
		out.Broker = sts
		if sel := sts.Spec.Selector; sel != nil {
			pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
				LabelSelector: metav1.FormatLabelSelector(sel)})
			if err != nil {
				return liveInfra{}, fmt.Errorf("listing the broker's pods in %s: %w", ns, err)
			}
			out.BrokerPods = pods.Items
		}
	}
	cl, err := dyn.Resource(clusterGVR).Namespace(ns).Get(ctx, TsdbClusterName, metav1.GetOptions{})
	if err != nil {
		return liveInfra{}, fmt.Errorf("reading the event store (Cluster %s/%s): %w", ns, TsdbClusterName, err)
	}
	out.EventStore = cl
	if out.StoreImages, err = cnpgInstancePodImages(ctx, typed, ns, TsdbClusterName); err != nil {
		return liveInfra{}, err
	}
	return out, nil
}

var (
	brokerClaimNameRe = regexp.MustCompile(`^` + regexp.QuoteMeta(natsStatefulSetName+"-js-"+natsStatefulSetName) + `-\d+$`)
	brokerPodNameRe   = regexp.MustCompile(`^` + regexp.QuoteMeta(natsStatefulSetName) + `-\d+$`)
)

// orphanedBroker finds the broker's JetStream claims and pods by name, for a broker whose
// StatefulSet has been deleted with --cascade=orphan. A StatefulSet names its claims
// <template>-<pod>, so a claim is dc-nats-js-dc-nats-N.
func orphanedBroker(ctx context.Context, typed kubernetes.Interface, ns string) ([]corev1.PersistentVolumeClaim, []corev1.Pod, error) {
	cl, err := typed.CoreV1().PersistentVolumeClaims(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("listing the broker's volume claims in %s: %w", ns, err)
	}
	var claims []corev1.PersistentVolumeClaim
	for _, c := range cl.Items {
		// A claim that is being deleted is on its way out, not part of the volume.
		if brokerClaimNameRe.MatchString(c.Name) && c.DeletionTimestamp == nil {
			claims = append(claims, c)
		}
	}
	if len(claims) == 0 {
		return nil, nil, nil
	}
	pl, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("listing the broker's pods in %s: %w", ns, err)
	}
	var pods []corev1.Pod
	for _, p := range pl.Items {
		if brokerPodNameRe.MatchString(p.Name) {
			pods = append(pods, p)
		}
	}
	return claims, pods, nil
}

// ordinalOf is the trailing server number of a claim or pod name (dc-nats-js-dc-nats-2, dc-nats-2).
func ordinalOf(name string) int {
	i := strings.LastIndex(name, "-")
	n, err := strconv.Atoi(name[i+1:])
	if err != nil {
		return -1
	}
	return n
}

// forReplicas narrows an orphaned broker to the servers this instance is configured to run: a
// claim left by a larger cluster that was scaled down (the StatefulSet never deletes them) is not
// part of the volume, and a stale higher-ordinal claim must not set its size or block an upgrade.
// extra names the claims left out.
func (i liveInfra) forReplicas(replicas int) (narrowed liveInfra, extra []string) {
	if i.Broker != nil || len(i.BrokerClaims) == 0 {
		return i, nil
	}
	narrowed = i
	narrowed.BrokerClaims, narrowed.BrokerPods = nil, nil
	for _, c := range i.BrokerClaims {
		if o := ordinalOf(c.Name); o >= 0 && o < replicas {
			narrowed.BrokerClaims = append(narrowed.BrokerClaims, c)
		} else {
			extra = append(extra, c.Name)
		}
	}
	for _, p := range i.BrokerPods {
		if o := ordinalOf(p.Name); o >= 0 && o < replicas {
			narrowed.BrokerPods = append(narrowed.BrokerPods, p)
		}
	}
	sort.Strings(extra)
	return narrowed, extra
}

// volumes reads the two volume sizes off the running objects: the StatefulSet's template,
// or, for a broker whose StatefulSet is gone, the SMALLEST of its claims (the one that
// bounds what the servers can store, so a half-patched set reads as not yet grown).
func (i liveInfra) volumes() (liveVolumes, error) {
	if i.Broker != nil || len(i.BrokerClaims) == 0 {
		return liveVolumesFrom(i.Broker, i.EventStore)
	}
	var smallest *resource.Quantity
	for _, c := range i.BrokerClaims {
		q, ok := c.Spec.Resources.Requests[corev1.ResourceStorage]
		if !ok {
			return liveVolumes{}, fmt.Errorf("the broker's volume claim %q states no storage size", c.Name)
		}
		if smallest == nil || q.Cmp(*smallest) < 0 {
			q := q
			smallest = &q
		}
	}
	// The event store is read the same way whichever way the broker's size was found.
	return liveVolumesFrom(&appsv1.StatefulSet{Spec: appsv1.StatefulSetSpec{
		VolumeClaimTemplates: []corev1.PersistentVolumeClaim{{
			ObjectMeta: metav1.ObjectMeta{Name: natsStatefulSetName + "-js"},
			Spec: corev1.PersistentVolumeClaimSpec{Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: *smallest}}},
		}}}}, i.EventStore)
}

// orphanedBrokerNotReady says what stops an orphaned broker being taken over, or "" when nothing
// does: a volume claim whose expansion has not finished, or a server that EXISTS and is not ready.
//
// 🔴 A SERVER THAT IS GONE DOES NOT STOP IT. Nothing owns an orphaned pod, so a pod that was
// deleted or evicted never comes back by itself, and the only thing that starts it is the
// StatefulSet this apply recreates. Refusing on it would leave an operator unable to do the one
// thing that fixes it. Proceeding with fewer servers than the claims is what a normal Helm upgrade
// of a broker that lost a node does too: the quorum that was up stays up while the rest start.
func orphanedBrokerNotReady(pods []corev1.Pod, claims []corev1.PersistentVolumeClaim) string {
	// A volume claim whose expansion has not finished still has its old capacity, and the
	// broker's file-store ceiling would be derived from a size the disk does not have yet.
	//
	// 🔴 EXCEPT A CLAIM WHOSE ONLY OUTSTANDING STEP IS THE FILESYSTEM HALF AND WHOSE SERVER IS GONE.
	// The controller half of the expansion is done (FileSystemResizePending, no Resizing), and the
	// filesystem half completes only when a pod mounts the claim. Nothing owns an orphaned pod, so
	// the only thing that starts that pod is the StatefulSet this apply recreates: refusing would
	// be a permanent deadlock. With the server present the refusal stands (it is mounted and the
	// resize is still being applied, or it is not ready), and so does every other unfinished state.
	// The exception also needs the controller to have allocated the FULL request (a request raised
	// again mid-resize is not yet allocated, and only the controller can take it further), and no
	// node-side failure: a resize the node reported impossible will not finish by a pod starting.
	present := make(map[int]bool, len(pods))
	for _, p := range pods {
		present[ordinalOf(p.Name)] = true
	}
	var growing, failed []string
	for _, c := range claims {
		want, ok := c.Spec.Resources.Requests[corev1.ResourceStorage]
		if !ok {
			continue
		}
		resizing, fsPending, nodeFailed := false, false, false
		for _, cond := range c.Status.Conditions {
			if cond.Status != corev1.ConditionTrue {
				continue
			}
			switch cond.Type {
			case corev1.PersistentVolumeClaimResizing:
				resizing = true
			case corev1.PersistentVolumeClaimFileSystemResizePending:
				fsPending = true
			case corev1.PersistentVolumeClaimNodeResizeError:
				nodeFailed = true
			}
		}
		if c.Status.AllocatedResourceStatuses[corev1.ResourceStorage] == corev1.PersistentVolumeClaimNodeResizeInfeasible {
			nodeFailed = true
		}
		if nodeFailed {
			failed = append(failed, c.Name)
			continue
		}
		allocated, hasAllocated := c.Status.AllocatedResources[corev1.ResourceStorage]
		if fsPending && !resizing && hasAllocated && allocated.Cmp(want) >= 0 && !present[ordinalOf(c.Name)] {
			continue
		}
		have, ok := c.Status.Capacity[corev1.ResourceStorage]
		if !ok || have.Cmp(want) < 0 || resizing || fsPending {
			growing = append(growing, c.Name)
		}
	}
	if len(failed) > 0 {
		sort.Strings(failed)
		return "the node failed to resize the volume of " + strings.Join(failed, ", ") +
			" (NodeResizeError or NodeResizeInfeasible): starting a server will not finish it, so the " +
			"broker's file-store ceiling would be sized from a disk that is not there. Fix the " +
			"resize (kubectl -n <namespace> describe pvc) or set the claim's request back"
	}
	if len(growing) > 0 {
		sort.Strings(growing)
		return "volume expansion has not finished for " + strings.Join(growing, ", ")
	}
	var stuck []string
	for _, p := range pods {
		ready := false
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue && p.DeletionTimestamp == nil {
				ready = true
			}
		}
		if !ready {
			stuck = append(stuck, p.Name+" "+string(p.Status.Phase))
		}
	}
	sort.Strings(stuck)
	if len(stuck) > 0 {
		return "not ready: " + strings.Join(stuck, ", ")
	}
	return ""
}

// liveVolumesFrom reads the two volume sizes off the running objects. A missing
// template or size is an error naming which: emitting nothing would let the root's
// default resize the volume.
func liveVolumesFrom(sts *appsv1.StatefulSet, cluster *unstructured.Unstructured) (liveVolumes, error) {
	var out liveVolumes
	if sts == nil {
		return out, fmt.Errorf("the broker's StatefulSet was not read, so its JetStream volume size is unknown")
	}
	want := natsStatefulSetName + "-js"
	for _, t := range sts.Spec.VolumeClaimTemplates {
		if t.Name != want {
			continue
		}
		q, ok := t.Spec.Resources.Requests[corev1.ResourceStorage]
		if !ok {
			return out, fmt.Errorf("the broker's volume claim template %q states no storage size", want)
		}
		out.JetStream = q.String()
	}
	if out.JetStream == "" {
		return out, fmt.Errorf("the broker's StatefulSet has no volume claim template %q, so its "+
			"JetStream volume size is unknown", want)
	}
	if cluster == nil {
		return out, fmt.Errorf("the event store's Cluster was not read, so its volume size is unknown")
	}
	size, found, err := unstructured.NestedString(cluster.Object, "spec", "storage", "size")
	if err != nil || !found || size == "" {
		return out, fmt.Errorf("the event store's Cluster states no spec.storage.size, so its volume size is unknown")
	}
	out.EventStore = size
	return out, nil
}

// statefulSetRolledOut is deploymentRolledOut for the broker.
//
// 🔴 "READY == REPLICAS" ALONE IS TRUE OF THE OLD PODS, the same trap waitForRollout
// documents for Deployments: before the controller has started the roll every old
// server is ready. The revision check is the one that says the roll FINISHED — the
// StatefulSet controller moves currentRevision to updateRevision only once every pod
// runs the new template.
func statefulSetRolledOut(s *appsv1.StatefulSet) bool {
	desired := int32(1)
	if s.Spec.Replicas != nil {
		desired = *s.Spec.Replicas
	}
	st := s.Status
	return st.ObservedGeneration >= s.Generation &&
		st.UpdatedReplicas == desired &&
		st.ReadyReplicas == desired &&
		st.CurrentRevision == st.UpdateRevision
}

// brokerRollUnfinished reports whether the broker is part-way through a roll: the
// StatefulSet controller has a template not every server runs yet. It is the one
// unhealthy broker an upgrade applies over — see settleUpgradeInfraInputs.
func brokerRollUnfinished(s *appsv1.StatefulSet) bool {
	return s.Status.UpdateRevision != "" && s.Status.CurrentRevision != s.Status.UpdateRevision
}

// brokerNotReady says which broker pod is not ready and what it is doing, for a
// refusal or a timeout an operator can act on — "dc-nats-2 Pending" is a node with no
// room for the server.
func brokerNotReady(sts *appsv1.StatefulSet, pods []corev1.Pod) string {
	desired := int32(1)
	if sts.Spec.Replicas != nil {
		desired = *sts.Spec.Replicas
	}
	var stuck []string
	for _, p := range pods {
		ready := false
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
				ready = true
			}
		}
		if !ready {
			stuck = append(stuck, p.Name+" "+string(p.Status.Phase))
		}
	}
	sort.Strings(stuck)
	s := sts.Status
	out := fmt.Sprintf("%d/%d servers ready, %d/%d on the new revision", s.ReadyReplicas, desired,
		s.UpdatedReplicas, desired)
	if len(stuck) > 0 {
		out += "; not ready: " + strings.Join(stuck, ", ")
	}
	if desired == 1 && s.ReadyReplicas == 0 {
		// 🔴 ONE SERVER IS NOT A DEGRADED BROKER, IT IS NO BROKER. Under --ha two of three
		// keep serving while one waits for room; without it nothing does.
		out += ". This instance runs ONE broker server, so the broker is DOWN, not degraded: " +
			"no device or service can connect until it runs"
	}
	return out
}

func asInt64(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}

// pollUntil polls check until it has held for `consecutive` polls in a row, or the
// timeout passes. The sleep is clamped to what is left of the deadline, as waitForRollout's
// is, so the limit reported is the limit enforced.
func pollUntil(ctx context.Context, timeout, interval time.Duration, consecutive int,
	check func() (bool, string, error)) (string, error) {
	deadline := time.Now().Add(timeout)
	held := 0
	last := ""
	for {
		ok, why, err := check()
		switch {
		case err != nil:
			held, last = 0, err.Error()
		case ok:
			held++
			if held >= consecutive {
				return "", nil
			}
		default:
			held, last = 0, why
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return last, fmt.Errorf("not within %s: %s", timeout, last)
		}
		wait := interval
		if remaining < wait {
			wait = remaining
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// verifyBrokerClaimsGrown fails the upgrade when a broker server's volume claim is still smaller
// than its request once the servers run. The broker's file-store ceiling is sized from the REQUEST,
// so a resize that never completed (a node-side failure) would let JetStream write past a disk
// that is not there. Claims of servers beyond the StatefulSet's replicas are not judged.
func verifyBrokerClaimsGrown(ctx context.Context, typed kubernetes.Interface, ns string, timeout, interval time.Duration) error {
	_, err := pollUntil(ctx, timeout, interval, 1, func() (bool, string, error) {
		sts, err := typed.AppsV1().StatefulSets(ns).Get(ctx, natsStatefulSetName, metav1.GetOptions{})
		if err != nil {
			return false, "", fmt.Errorf("reading the broker to check its volumes: %w", err)
		}
		replicas := 1
		if sts.Spec.Replicas != nil {
			replicas = int(*sts.Spec.Replicas)
		}
		cl, err := typed.CoreV1().PersistentVolumeClaims(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return false, "", fmt.Errorf("listing the broker's volume claims in %s: %w", ns, err)
		}
		var short []string
		for _, c := range cl.Items {
			if !brokerClaimNameRe.MatchString(c.Name) || c.DeletionTimestamp != nil {
				continue
			}
			if o := ordinalOf(c.Name); o < 0 || o >= replicas {
				continue
			}
			want, ok := c.Spec.Resources.Requests[corev1.ResourceStorage]
			if !ok {
				continue
			}
			have, ok := c.Status.Capacity[corev1.ResourceStorage]
			if !ok || have.Cmp(want) < 0 {
				short = append(short, fmt.Sprintf("claim %s capacity %s < request %s", c.Name, have.String(), want.String()))
			}
		}
		if len(short) > 0 {
			sort.Strings(short)
			return false, strings.Join(short, "; "), nil
		}
		return true, "", nil
	})
	if err != nil {
		return fmt.Errorf("upgrade incomplete: %w. The broker's file-store ceiling follows the request, so "+
			"do not leave it: finish or revert the volume resize (kubectl -n %s describe pvc)", err, ns)
	}
	return nil
}

// waitForBrokerRollout blocks until every broker server runs the current template and
// is ready. Helm already waits for a release it changed; this also covers a broker an
// earlier, failed run left part-rolled — whose release now plans no change, so nothing
// else would wait for it at all.
func waitForBrokerRollout(ctx context.Context, typed kubernetes.Interface, ns string, timeout, interval time.Duration) error {
	_, err := pollUntil(ctx, timeout, interval, 1, func() (bool, string, error) {
		sts, err := typed.AppsV1().StatefulSets(ns).Get(ctx, natsStatefulSetName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			// The release plans no change when the volume size it is given equals the one it
			// last applied, and a release that plans no change does not recreate a StatefulSet
			// somebody deleted.
			return false, "", fmt.Errorf("the broker's StatefulSet %s/%s still does not exist after the "+
				"apply. Its release only recreates it when it has a change to apply, which the grown "+
				"JetStream volume is: patch the broker's claims to a size larger than the one the release "+
				"last applied, then run the upgrade again", ns, natsStatefulSetName)
		}
		if err != nil {
			return false, "", err
		}
		if statefulSetRolledOut(sts) {
			return true, "", nil
		}
		var pods []corev1.Pod
		if sts.Spec.Selector != nil {
			if l, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
				LabelSelector: metav1.FormatLabelSelector(sts.Spec.Selector)}); err == nil {
				pods = l.Items
			}
		}
		return false, brokerNotReady(sts, pods), nil
	})
	if err != nil {
		return fmt.Errorf("waiting for the broker's servers to restart: %w", err)
	}
	return nil
}

// settleUpgradeInfraInputs reads, from the running instance, every instance-root input
// bootstrap derives for itself, and refuses an instance whose broker or event store is
// not healthy. It reads and decides; it writes nothing.
//
// 🔴 EACH OF THESE IS AN INPUT AN UPGRADE WOULD OTHERWISE GET WRONG WITHOUT AN ERROR.
// The apply takes the broker's authority only when it is given one, turns broker auth on
// only when it is given the issuer, archives under the Cluster's own name unless told
// otherwise, and sizes volumes from the roots' defaults — and every one of those defaults
// is a reconfiguration of a running instance rather than a failure.
func settleUpgradeInfraInputs(ctx context.Context, st *State) error {
	// The notes describe THIS settle's findings. The upgrade settles twice when it holds the callout
	// key back from the broker, and a note carried over from the first would tell the operator the
	// second apply leaves the broker as it is while it is the apply that turns the key on.
	st.InfraNotes = nil
	// The broker's authority, as the services hold it (applyDeployedInfrastructure).
	if st.Values["natsCA"] == "" {
		return fmt.Errorf("instance %q runs a configuration that carries no broker certificate "+
			"authority, so its broker cannot be applied without breaking TLS for every client. "+
			"Nothing has been changed. Re-run with --skip-infrastructure to move only the services",
			st.Instance)
	}
	// Its logins, with the hashes the broker already holds.
	creds, err := brokerCredentialsFromRunning(ctx, st, st.Values["natsCalloutIssuerSeed"],
		st.Values["natsCalloutXKeySeed"], st.Values["natsIdentityPassword"], loginsInValues(st), st.Values["natsServicePassword"],
		st.Values["natsSysPassword"])
	if err != nil {
		return fmt.Errorf("reusing instance %q's broker logins for its broker's configuration: %w. "+
			"Nothing has been changed", st.Instance, err)
	}
	// 🔴 AN UPGRADE MINTS NOTHING, AND THIS IS THE ONE PLACE IT COULD. An instance whose
	// configuration carries no system-account password would be handed a freshly generated
	// one here (CredentialsFromDeployed fills the gap for a bootstrap). Without it the
	// module renders SYS with no users, which is what such an instance runs today, so it
	// is kept that way rather than given a credential nobody asked this verb for. Only an
	// instance with no device callout gets this far without one: one WITH the callout is
	// refused earlier (refuseNoSystemLogin), because its event-sources cannot start without it.
	if st.Values["natsSysPassword"] == "" {
		creds.SysPassword, creds.SysPasswordBcrypt = "", ""
	}
	setBrokerCredentialValues(st, creds)
	// The MQTT 5 Preview's logins, when active, with the hashes the broker already holds for them.
	if st.Values[mqtt5PreviewGenerationValue] != "" {
		deployed := lookupDeployedBrokerHashes(ctx, st.KubeContext, InstanceNamespace(st.Instance), natsStatefulSetName)
		if err := introduceMQTT5PreviewLoginsWith(st, deployed.Logins); err != nil {
			return fmt.Errorf("reusing instance %q's MQTT 5 Preview broker logins: %w. Nothing has been changed", st.Instance, err)
		}
	}
	// 🔴 A BROKER THAT DOES NOT ENCRYPT ITS CALLOUT YET IS NOT TOLD TO IN THIS APPLY: the services
	// have not rolled onto a responder that can read it. See withholdXKeyFromBroker; the second apply
	// (enableCalloutEncryption) follows the service rollout.
	if withholdXKeyFromBroker(ctx, st) {
		st.InfraNotes = append(st.InfraNotes, "the broker will start encrypting its device auth callout "+
			"after the services have rolled onto a responder that can read it; this apply leaves it as it is")
	}

	// The archive path the event store owns: the live one, always. See resolveArchivePath.
	live, err := readLiveArchiveState(ctx, st.KubeContext, st.Instance)
	if err != nil {
		return err
	}
	if !live.Exists {
		return fmt.Errorf("instance %q has no event store (Cluster %s in %s), so there is no "+
			"infrastructure here to upgrade. Nothing has been changed. Destroy the instance and "+
			"bootstrap it again", st.Instance, TsdbClusterName, InstanceNamespace(st.Instance))
	}
	st.Values["backupServerNameTsdb"] = resolveArchivePaths(live, RestorePlan{}, "", time.Now().UTC()).Tsdb

	// The local MQTT node port, which another instance may hold.
	held, err := readClusterSingletons(ctx, st.KubeContext, st.Instance, ingressHostFor(st))
	if err != nil {
		return err
	}
	// An upgrade keeps the node port the instance has and never hands it a new one; see
	// keptMQTTNodePort. Only a local apply asks for one at all (mqttNodePortOf, infraVars).
	if monitoringSlim(st) {
		port := keptMQTTNodePort(held, recordedMQTTNodePort(st.Instance))
		st.Values[mqttNodePortKey] = strconv.Itoa(int(port))
	}

	infra, err := readLiveInfra(ctx, st.KubeContext, st.Instance)
	if err != nil {
		return err
	}
	infra, st.OrphanExtraClaims = infra.forReplicas(brokerTopology(st).ServerReplicas)
	st.OrphanedClaims = nil
	if infra.Broker == nil {
		for _, c := range infra.BrokerClaims {
			q := c.Spec.Resources.Requests[corev1.ResourceStorage]
			st.OrphanedClaims = append(st.OrphanedClaims, OrphanedClaim{Name: c.Name, Size: q.String()})
		}
	}
	if st.LiveVolumes, err = infra.volumes(); err != nil {
		return err
	}

	// 🔴 HEALTHY BEFORE THE FIRST WRITE. An apply over a broker already short a server,
	// or a store already failing over, is a roll that cannot finish — the upgrade would
	// time out a quarter of an hour later with the infrastructure half moved. Refused
	// here, while a refusal still means nothing has moved.
	//
	// 🔴 EXCEPT A ROLL THAT DID NOT FINISH, BECAUSE ONLY AN APPLY CAN FINISH IT. A broker
	// whose servers are part-way onto a new template got there through an apply — most
	// likely an earlier run of this upgrade — and a server that cannot run that template
	// (killed for memory, Pending for want of the CPU it requests) is fixed by applying a
	// different one: the remedy the docs give is to raise nats_memory_limit, or lower a
	// request, in terraform.tfvars and run the upgrade again. Refusing here would make that
	// remedy unreachable — nothing else applies the broker of a running instance. So an
	// unfinished roll is let through, said out loud, and the wait after the apply decides
	// whether the new template rolls out. A broker short of a server on the template it
	// already runs (a lost node, a crashing server nobody changed) is still refused: an
	// apply would add a restart to it and fix nothing.
	if infra.Broker == nil {
		// The StatefulSet was deleted with --cascade=orphan to grow the volume: its servers
		// run on, unowned, and this apply recreates the StatefulSet around them.
		if why := orphanedBrokerNotReady(infra.BrokerPods, infra.BrokerClaims); why != "" {
			return fmt.Errorf("instance %q's broker StatefulSet is gone and %s, so recreating it would "+
				"restart servers of a broker that is not settled. Nothing has been changed. Wait for the "+
				"claims to finish expanding and the servers that exist to become ready (kubectl -n %s get "+
				"pvc,pods), then run the upgrade again. A server that is gone altogether does not block it: "+
				"the recreated StatefulSet starts it", st.Instance, why, InstanceNamespace(st.Instance))
		}
		if len(st.OrphanExtraClaims) > 0 {
			st.InfraNotes = append(st.InfraNotes, fmt.Sprintf("volume claim(s) %s belong to servers this "+
				"instance no longer runs (a scaled-down cluster leaves them) and were not counted",
				strings.Join(st.OrphanExtraClaims, ", ")))
		}
		st.InfraNotes = append(st.InfraNotes, fmt.Sprintf("the broker's StatefulSet is gone (deleted with "+
			"--cascade=orphan) and its servers run unowned; this apply recreates it with its JetStream "+
			"volume at %s, the size of the broker's volume claims", st.LiveVolumes.JetStream))
	} else if !statefulSetRolledOut(infra.Broker) {
		if !brokerRollUnfinished(infra.Broker) {
			return fmt.Errorf("instance %q's broker is not healthy (%s), so this upgrade would restart "+
				"servers of a broker that is already short of one. Nothing has been changed. Bring it "+
				"back first, then run the upgrade again", st.Instance, brokerNotReady(infra.Broker, infra.BrokerPods))
		}
		st.InfraNotes = append(st.InfraNotes, fmt.Sprintf("the broker's last roll did not finish (%s). "+
			"This apply replaces the template it is rolling to, and the upgrade waits for that one "+
			"to roll out", brokerNotReady(infra.Broker, infra.BrokerPods)))
	}
	if ok, why := cnpgClusterReady(infra.EventStore, infra.StoreImages); !ok {
		return fmt.Errorf("instance %q's event store is not healthy (%s), so this upgrade would "+
			"restart instances of a database that is already degraded. Nothing has been changed. "+
			"Bring it back first, then run the upgrade again", st.Instance, why)
	}
	return nil
}

// carriedRestoreVars reads a restored event store's recovery source out of the instance
// root's own state, so an upgrade re-passes it and the Cluster's spec.bootstrap is
// rendered exactly as it was.
//
// 🔴 WITHOUT THEM THE STORE'S CHART RENDERS spec.bootstrap AS initdb, over a store that
// was recovered. What CloudNativePG does with a changed spec.bootstrap on a running
// Cluster is not something this code relies on either way: it re-passes the same values,
// so nothing changes. A recovery target it cannot re-pass is refused by name rather than
// dropped.
func carriedRestoreVars(state *tfjson.State) ([]string, error) {
	vals, found, err := releaseValuesInState(state, tsdbReleaseAddress)
	if err != nil || !found {
		return nil, err
	}
	restore, ok := vals["restore"].(map[string]interface{})
	if !ok || restore["enabled"] != true {
		return nil, nil
	}
	source, _ := restore["sourceServerName"].(string)
	if source == "" {
		return nil, fmt.Errorf("the event store's recorded restore names no source archive, so an " +
			"upgrade cannot re-pass it. Nothing has been changed")
	}
	if imm, _ := restore["recoveryTargetImmediate"].(bool); imm {
		return nil, fmt.Errorf("the event store was restored with recoveryTargetImmediate, which " +
			"dcctl cannot re-pass, and dropping it would re-render the store's spec.bootstrap. " +
			"Nothing has been changed. Re-run with --skip-infrastructure to move only the services")
	}
	out := []string{"restore_tsdb_from=" + source}
	if target, ok := restore["recoveryTarget"].(map[string]interface{}); ok {
		keys := make([]string, 0, len(target))
		for k := range target {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k != "targetTime" {
				return nil, fmt.Errorf("the event store was restored to a recovery target by %s, which "+
					"dcctl cannot re-pass, and dropping it would re-render the store's spec.bootstrap. "+
					"Nothing has been changed. Re-run with --skip-infrastructure to move only the services", k)
			}
			if tt, _ := target[k].(string); tt != "" {
				out = append(out, "restore_tsdb_target_time="+tt)
			}
		}
	}
	return out, nil
}

// carryUpgradeSettings recovers instance-root inputs that may have been set only
// in bootstrap's environment. Helm records their effects, not the TF_VARs. Keep
// this list explicit: release images and charts must move, and credentials,
// topology managed by dcctl and restore inputs have their own sources.
func carryUpgradeSettings(st *State, state *tfjson.State, rootdir string, vars []string) ([]string, error) {
	store, _, err := releaseValuesInState(state, tsdbReleaseAddress)
	if err != nil {
		return nil, err
	}
	broker, _, err := releaseValuesInState(state, natsReleaseAddress)
	if err != nil {
		return nil, err
	}

	// A -var beats even an explicit false in TF_VAR_* or a variables file.
	// Leave those inputs to OpenTofu. A size preset, on the other hand, was
	// already subordinate to the operator's settings at bootstrap.
	presetVars := sizeFor(st).tofuVarNames()
	carry := func(name, value string) {
		if statedByOperator(rootdir, name) {
			return
		}
		for i, v := range vars {
			if strings.HasPrefix(v, name+"=") {
				if slices.Contains(presetVars, name) {
					vars[i] = name + "=" + value
				}
				return
			}
		}
		vars = append(vars, name+"="+value)
	}

	// Changing the preload restarts PostgreSQL. A SQL extension or a tracking
	// parameter alone does not mean the library was preloaded.
	libs, found, err := unstructured.NestedStringSlice(store, "sharedPreloadLibraries")
	if err != nil {
		return nil, fmt.Errorf("reading the event store's recorded sharedPreloadLibraries: %w", err)
	}
	if found {
		carry("timescale_statement_stats", strconv.FormatBool(slices.Contains(libs, "pg_stat_statements")))
	}

	// The reservation precheck already uses this ceiling and clears it on
	// volume growth. Give the apply the same value when it survives.
	if st.LiveMaxFileStore != "" {
		carry("nats_jetstream_max_file_store", st.LiveMaxFileStore)
	}
	// A clustered broker renders no compression key for "off".
	if enabled, _, err := unstructured.NestedBool(broker, "config", "cluster", "enabled"); err != nil {
		return nil, fmt.Errorf("reading the broker's recorded cluster settings: %w", err)
	} else if enabled {
		mode, found, err := unstructured.NestedString(broker, "config", "cluster", "merge", "compression")
		if err != nil {
			return nil, fmt.Errorf("reading the broker's recorded route compression: %w", err)
		}
		if !found {
			mode = "off"
		}
		carry("nats_route_compression", mode)
	}

	for _, setting := range []struct {
		values map[string]interface{}
		name   string
		path   string
	}{
		{store, "timescale_instances", "instances"},
		{store, "timescale_storage_class", "storage.storageClass"},
		{store, varCheckpointTimeout, "parameters.checkpoint_timeout"},
		{store, "backup_schedule", "backup.schedule"},
		{store, "backup_object_store_schedule", "backup.objectStoreSchedule"},
		{store, "backup_retention_tsdb", "backup.retentionPolicy"},
		{broker, "nats_cpu_request", "container.resources.requests.cpu"},
		{broker, "nats_memory_request", "container.resources.requests.memory"},
		{broker, "nats_memory_limit", "container.resources.limits.memory"},
		{broker, "nats_prom_exporter", "promExporter.enabled"},
		{broker, "nats_mqtt_reject_qos2_publish", "config.mqtt.merge.reject_qos2_publish"},
		{broker, "nats_max_connections", "config.merge.max_connections"},
		{broker, "nats_max_payload", "config.merge.max_payload"},
		{broker, "nats_profiling_port", "config.merge.prof_port"},
		{broker, "nats_profiling_block_rate", "config.merge.prof_block_rate"},
	} {
		v, ok := lookupPath(setting.values, splitPath(setting.path))
		if !ok {
			continue
		}
		// Turning off the profiling port must also remove its dependent block rate.
		if setting.name == "nats_profiling_block_rate" && statedByOperator(rootdir, "nats_profiling_port") {
			continue
		}
		switch value := v.(type) {
		case string:
			carry(setting.name, value)
		case bool:
			carry(setting.name, strconv.FormatBool(value))
		case float64:
			carry(setting.name, strconv.FormatFloat(value, 'f', -1, 64))
		default:
			return nil, fmt.Errorf("cannot recover %s from the recorded %s", setting.name, setting.path)
		}
	}

	// max_wal_size is rendered in MB even when derived from the volume. Let
	// OpenTofu recalculate it after a resize instead of pinning the old result.
	if size, ok := nestedString(store, "storage", "size"); ok && size == st.LiveVolumes.EventStore && st.EventStoreMaxWALMiB == nil {
		if wal, ok := nestedString(store, "parameters", "max_wal_size"); ok {
			mib, ok := parseMiB(wal)
			if !ok {
				return nil, fmt.Errorf("cannot recover the event store's recorded max_wal_size")
			}
			carry(varMaxWALMiB, strconv.Itoa(mib))
		}
	}
	return vars, nil
}

// spellVolumesAsRecorded gives each live volume size the spelling the instance root's
// state recorded for it, when the two are the same quantity.
//
// 🔴 THE API SERVER RETURNS A CANONICAL QUANTITY, AND THE BROKER READS THE STRING. A
// JetStream volume created at 12288Mi reads back as 12Gi, and the broker's file-store
// ceiling is derived from the size string (90% of its magnitude, floored, in its unit):
// 11059Mi for one spelling, 10Gi for the other. Passing the read-back spelling would
// change the broker's configuration, roll every server and LOWER its ceiling, over a
// volume that did not change. The state holds the spelling the volume was created with,
// so that is what is passed. A recorded size that is a different quantity is not used:
// the live volume is what an upgrade keeps (see volumeSize).
func spellVolumesAsRecorded(st *State, state *tfjson.State) error {
	for _, v := range []struct {
		live    *string
		address string
		path    []string
	}{
		{&st.LiveVolumes.JetStream, natsReleaseAddress, []string{"config", "jetstream", "fileStore", "pvc", "size"}},
		{&st.LiveVolumes.EventStore, tsdbReleaseAddress, []string{"storage", "size"}},
	} {
		if *v.live == "" {
			continue
		}
		vals, found, err := releaseValuesInState(state, v.address)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		recorded, ok := nestedString(vals, v.path...)
		if !ok || recorded == "" {
			continue
		}
		l, lerr := resource.ParseQuantity(*v.live)
		r, rerr := resource.ParseQuantity(recorded)
		if lerr == nil && rerr == nil && l.Cmp(r) == 0 {
			*v.live = recorded
		}
	}
	return nil
}

// releaseValuesInState finds a helm_release in the state and decodes its values.
func releaseValuesInState(state *tfjson.State, address string) (map[string]interface{}, bool, error) {
	if state == nil || state.Values == nil {
		return nil, false, nil
	}
	r := findStateResource(state.Values.RootModule, address)
	if r == nil {
		return nil, false, nil
	}
	vals, err := decodeReleaseValues(r.AttributeValues)
	if err != nil {
		return nil, false, fmt.Errorf("reading %s's values out of the infrastructure state: %w", address, err)
	}
	return vals, true, nil
}

// decodeReleaseValues merges a helm_release's `values` documents the way Helm does:
// later documents over earlier ones, maps merged key by key.
func decodeReleaseValues(attrs interface{}) (map[string]interface{}, error) {
	m, ok := attrs.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("the resource has no attributes")
	}
	docs, ok := m["values"].([]interface{})
	if !ok {
		if m["values"] == nil {
			return map[string]interface{}{}, nil
		}
		return nil, fmt.Errorf("its values are %T, not a list of documents", m["values"])
	}
	out := map[string]interface{}{}
	for i, d := range docs {
		s, ok := d.(string)
		if !ok {
			return nil, fmt.Errorf("values document %d is %T, not a string", i, d)
		}
		var doc map[string]interface{}
		if err := yaml.Unmarshal([]byte(s), &doc); err != nil {
			return nil, fmt.Errorf("values document %d does not decode: %w", i, err)
		}
		mergeValues(out, doc)
	}
	return out, nil
}

func mergeValues(dst, src map[string]interface{}) {
	for k, v := range src {
		if sm, ok := v.(map[string]interface{}); ok {
			if dm, ok := dst[k].(map[string]interface{}); ok {
				mergeValues(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

// plannedChange is one resource a saved plan would create or update.
type plannedChange struct {
	Address string
	Action  string
}

// planReview is what reviewUpgradePlan found acceptable in a plan, and what it has to say.
type planReview struct {
	Changes []plannedChange
	// Lines are said with the plan: which settings of the broker and the event store
	// move. Warnings are said loudly.
	Lines    []string
	Warnings []string
	// WALRise is set when the event store's max_wal_size rises. See eventstorewal.go.
	WALRise *walRise
}

// operatorInputs says where an instance-root variable's value comes from, for the
// judgements that depend on whether an operator chose it.
type operatorInputs struct {
	webSocketOff bool
	// declared: the operator states it in a variables file OpenTofu loads on its own, or
	// in TF_VAR_<name> (statedByOperator).
	declared func(string) bool
	// passed: dcctl passes it itself, with -var.
	passed func(string) bool
}

// kept reports whether a value the operator declared is the one the apply runs with.
//
// 🔴 A DECLARATION dcctl ALSO PASSES IS NOT KEPT. OpenTofu takes a -var over
// terraform.tfvars, *.auto.tfvars and TF_VAR_ alike, so for every variable dcctl emits
// itself — the compact preset's broker requests and volumes, enable_database_backups,
// backup_snapshot_class, the database placement — a file entry is read and then
// overridden. Counting it as stated would accept a change on the strength of a value
// that never reaches the apply.
func (o operatorInputs) kept(name string) bool {
	return !o.passed(name) && o.declared(name)
}

// passedIn reports whether vars (name=value strings) set name.
func passedIn(vars []string, name string) bool {
	for _, v := range vars {
		if strings.HasPrefix(v, name+"=") {
			return true
		}
	}
	return false
}

// reviewUpgradePlan judges a saved plan before it is applied, and refuses — by name,
// with nothing changed — what an upgrade must not do.
//
// A change that would cost data is accepted when the operator declared the value it
// comes from somewhere the apply honours (operatorInputs.kept), because then it is what
// they asked for; it is refused when it comes from nobody stating anything.
//
// 🔴 IT JUDGES RESOURCES, NOT THE OBJECTS INSIDE A CHART. A helm_release update that
// drops an object from its manifest is an UPDATE here, and Helm deletes the object; what
// this refuses is a resource the configuration manages being deleted or replaced. The
// settings checks below are what look inside the two releases.
func reviewUpgradePlan(instance string, plan *tfjson.Plan, in operatorInputs) (planReview, error) {
	var out planReview
	if plan == nil {
		return out, fmt.Errorf("the infrastructure plan for instance %q could not be read. Nothing has been changed", instance)
	}
	var destructive, missing, unreadable []string
	for _, rc := range plan.ResourceChanges {
		if rc == nil {
			continue
		}
		if rc.Change == nil {
			unreadable = append(unreadable, rc.Address)
			continue
		}
		a := rc.Change.Actions
		switch {
		case a.NoOp() || a.Read():
			continue
		case in.webSocketOff && len(a) == 1 && a[0] == tfjson.ActionDelete &&
			(rc.Address == "module.nats.kubernetes_service_v1.mqtt_websocket[0]" ||
				rc.Address == "module.nats.kubernetes_network_policy_v1.mqtt_websocket[0]"):
			out.Changes = append(out.Changes, plannedChange{rc.Address, "delete"})
		case actionsDelete(a):
			// terraform_data guards hold nothing: their replacement is a re-evaluation.
			if rc.Type == "terraform_data" {
				out.Changes = append(out.Changes, plannedChange{rc.Address, "re-check"})
				continue
			}
			destructive = append(destructive, rc.Address)
		case a.Create():
			if rc.Address == natsReleaseAddress || rc.Address == tsdbReleaseAddress {
				missing = append(missing, rc.Address)
				continue
			}
			out.Changes = append(out.Changes, plannedChange{rc.Address, "create"})
		case a.Update():
			out.Changes = append(out.Changes, plannedChange{rc.Address, "update"})
			if rc.Address == natsReleaseAddress || rc.Address == tsdbReleaseAddress {
				if err := reviewReleaseChange(&out, rc, in); err != nil {
					return planReview{}, fmt.Errorf("applying this release's infrastructure to instance %q: %w", instance, err)
				}
			}
		default:
			unreadable = append(unreadable, rc.Address)
		}
	}
	switch {
	case len(unreadable) > 0:
		return planReview{}, fmt.Errorf("the infrastructure plan for instance %q does something this "+
			"upgrade cannot read to %s, so it is not applied. Nothing has been changed",
			instance, strings.Join(unreadable, ", "))
	case len(missing) > 0:
		return planReview{}, fmt.Errorf("this machine holds no infrastructure state for instance %q "+
			"(the plan would create %s, which the instance already runs), so the upgrade cannot apply "+
			"its message broker and event store without trying to create them again. Nothing has been "+
			"changed. Run the upgrade from the machine that bootstrapped the instance, or copy its "+
			"~/.devicechain/instances/%s/ directory here first (it holds credentials: keep it private, "+
			"mode 0700). To move only the services and leave the broker and event store as they are, "+
			"re-run with --skip-infrastructure", instance, strings.Join(missing, " and "), instance)
	case len(destructive) > 0:
		return planReview{}, fmt.Errorf("applying this release's infrastructure to instance %q would "+
			"delete or replace:\n  %s\nAn upgrade does not delete or replace anything the instance's "+
			"OpenTofu configuration manages, so nothing has been changed. The release notes for this "+
			"version say how to move an instance whose infrastructure has to be replaced. To move only "+
			"the services, re-run with --skip-infrastructure", instance, strings.Join(destructive, "\n  "))
	}
	return out, nil
}

func actionsDelete(a tfjson.Actions) bool {
	for _, x := range a {
		if x == tfjson.ActionDelete {
			return true
		}
	}
	return false
}

// reviewReleaseChange looks inside one release's values: it names every setting that
// moves, and refuses the moves that lose something.
func reviewReleaseChange(out *planReview, rc *tfjson.ResourceChange, in operatorInputs) error {
	// Values the plan cannot know until it applies cannot be judged, and reading them as
	// absent would judge an empty release: refused, not passed.
	if u, ok := rc.Change.AfterUnknown.(map[string]interface{}); ok && containsTrue(u["values"]) {
		return fmt.Errorf("the plan cannot say what %s's values will be until it applies them, so "+
			"this upgrade cannot check them. Nothing has been changed", rc.Address)
	}
	before, err := decodeReleaseValues(rc.Change.Before)
	if err != nil {
		return fmt.Errorf("reading what %s holds now: %w", rc.Address, err)
	}
	after, err := decodeReleaseValues(rc.Change.After)
	if err != nil {
		return fmt.Errorf("reading what %s would hold: %w", rc.Address, err)
	}
	what := "the message broker"
	if rc.Address == tsdbReleaseAddress {
		what = "the event store"
	}
	for _, d := range diffValues(before, after) {
		out.Lines = append(out.Lines, what+": "+d)
	}
	if rc.Address == natsReleaseAddress {
		out.Warnings = append(out.Warnings, brokerResourceDecreases(before, after, in)...)
		return nil
	}
	if r, ok := walRiseOf(before, after); ok {
		out.WALRise = &r
	}
	return refuseEventStoreLosses(before, after, in)
}

// refuseEventStoreLosses refuses the event store changes that cost something an
// operator set and nothing here would restore.
//
// 🔴 THESE ARE VALUES OPERATORS ARE TOLD TO SET ON THE INSTANCE ROOT THEMSELVES, AND
// UNTIL AN UPGRADE APPLIED THE ROOT NOTHING EVER REVERTED THEM. Set by hand with -var,
// they are not in anything this apply reads, so the upgrade would put back the default:
//
//   - a shorter recovery window makes the backup plugin PRUNE every base backup and WAL
//     segment older than it — lost recovery range, which no later change gives back;
//   - an analytics reader that disappears from the declared roles stops being managed,
//     so the documented password rotation silently stops working for it.
//
// 🔴 SWITCHING BACKUPS OFF IS REFUSED WHATEVER IS DECLARED. dcctl decides
// enable_database_backups itself, from the install record, and passes it with -var — so
// no terraform.tfvars entry reaches it, and no declaration lets this through.
func refuseEventStoreLosses(before, after map[string]interface{}, in operatorInputs) error {
	if b, ok := nestedMap(before, "backup"); ok && b["enabled"] == true {
		a, aok := nestedMap(after, "backup")
		if !aok || a["enabled"] != true {
			return fmt.Errorf("the event store's backups would be switched off, and with them every " +
				"archived base backup and WAL segment would stop being kept. An upgrade never switches " +
				"an event store's backups off, and no setting in terraform.tfvars changes that: dcctl " +
				"decides it from how the cluster was installed. Nothing has been changed. To move only " +
				"the services and leave the event store as it is, re-run with --skip-infrastructure")
		}
		br, _ := b["retentionPolicy"].(string)
		ar, _ := a["retentionPolicy"].(string)
		if br != ar && !in.kept("backup_retention_tsdb") {
			shorter, known := retentionShorter(ar, br)
			if !known || shorter {
				return fmt.Errorf("the event store's recovery window would change from %q to %q, and a "+
					"shorter window prunes every backup older than it. That value is not set anywhere this "+
					"upgrade reads, so it was most likely set by hand and would be lost. Nothing has been "+
					"changed. To keep it, set backup_retention_tsdb = %q in the terraform.tfvars beside the "+
					"instance's infrastructure state (~/.devicechain/instances/<instance>/infra/instance/), "+
					"which every dcctl apply reads, then run the upgrade again", displayRetention(br),
					displayRetention(ar), br)
			}
		}
	}
	if lost := lostLoginRoles(before, after); len(lost) > 0 && !in.kept("timescale_analytics_readers") {
		return fmt.Errorf("the event store would stop declaring the analytics reader role(s) %s. A role "+
			"that is no longer declared is no longer managed, so its password rotation stops working. "+
			"They are not set anywhere this upgrade reads, so they were most likely declared by hand and "+
			"would be lost. Nothing has been changed. Declare them in timescale_analytics_readers in the "+
			"terraform.tfvars beside the instance's infrastructure state "+
			"(~/.devicechain/instances/<instance>/infra/instance/), which every dcctl apply reads, then "+
			"run the upgrade again", strings.Join(lost, ", "))
	}
	// 🔴 CloudNativePG refuses, when a Cluster has more than one instance, an update that
	// changes its image AND any parameter at once (modules/cnpg-cluster/chart/templates/
	// cluster.yaml). The release rolls back atomically and every re-run is refused the
	// same way, so it is refused here, by name, with the order that gets through.
	bi, _ := before["imageName"].(string)
	ai, _ := after["imageName"].(string)
	if bi != "" && bi != ai && !jsonEqual(before["parameters"], after["parameters"]) {
		if n, _ := asInt64(after["instances"]); n > 1 {
			return fmt.Errorf("this release changes the event store's image (%s to %s) and its "+
				"settings in the same apply, which the database operator refuses for a store of more "+
				"than one instance. Nothing has been changed. Set timescale_image = %q in the "+
				"terraform.tfvars beside the instance's infrastructure state "+
				"(~/.devicechain/instances/<instance>/infra/instance/), run the upgrade, then remove that "+
				"line and run it again: the first run moves the settings, the second the image", bi, ai, bi)
		}
	}
	return nil
}

// brokerResourceDecreases names any broker request or limit this apply lowers. A lower
// value is not a loss of data, so it is reported rather than refused — loudly, because
// the most likely cause is a value set by hand that this apply does not know about.
//
// The advice depends on who sets the variable: a terraform.tfvars entry is the way to
// keep a value only when dcctl does not pass that variable itself (operatorInputs.kept).
// For a compact instance dcctl passes both requests, so telling its operator to set them
// in a file would be advice the apply silently ignores.
func brokerResourceDecreases(before, after map[string]interface{}, in operatorInputs) []string {
	var out []string
	for _, r := range []struct {
		path     []string
		variable string
	}{
		{[]string{"container", "resources", "requests", "cpu"}, "nats_cpu_request"},
		{[]string{"container", "resources", "requests", "memory"}, "nats_memory_request"},
		{[]string{"container", "resources", "limits", "memory"}, "nats_memory_limit"},
	} {
		path := r.path
		b, bok := nestedString(before, path...)
		a, aok := nestedString(after, path...)
		if !bok || !aok {
			continue
		}
		bq, berr := resource.ParseQuantity(b)
		aq, aerr := resource.ParseQuantity(a)
		if berr != nil || aerr != nil || aq.Cmp(bq) >= 0 {
			continue
		}
		what := fmt.Sprintf("the broker's %s is LOWERED from %s to %s.", strings.Join(path[1:], "."), b, a)
		if in.passed(r.variable) {
			out = append(out, what+fmt.Sprintf(" dcctl sets %s itself for this instance (--compact or --size), "+
				"so a value in terraform.tfvars would not change it", r.variable))
			continue
		}
		out = append(out, what+fmt.Sprintf(" If you raised it by hand, set %s in the terraform.tfvars "+
			"beside the instance's infrastructure state (~/.devicechain/instances/<instance>/infra/instance/), "+
			"which every dcctl apply reads", r.variable))
	}
	return out
}

// containsTrue reports whether an after_unknown fragment marks anything unknown.
func containsTrue(v interface{}) bool {
	switch x := v.(type) {
	case bool:
		return x
	case []interface{}:
		for _, e := range x {
			if containsTrue(e) {
				return true
			}
		}
	case map[string]interface{}:
		for _, e := range x {
			if containsTrue(e) {
				return true
			}
		}
	}
	return false
}

func nestedMap(m map[string]interface{}, key string) (map[string]interface{}, bool) {
	v, ok := m[key].(map[string]interface{})
	return v, ok
}

func nestedString(m map[string]interface{}, path ...string) (string, bool) {
	var cur interface{} = m
	for _, p := range path {
		mm, ok := cur.(map[string]interface{})
		if !ok {
			return "", false
		}
		cur = mm[p]
	}
	s, ok := cur.(string)
	return s, ok
}

func lostLoginRoles(before, after map[string]interface{}) []string {
	names := func(m map[string]interface{}, loginOnly bool) map[string]bool {
		out := map[string]bool{}
		roles, _ := m["extraRoles"].([]interface{})
		for _, r := range roles {
			rm, ok := r.(map[string]interface{})
			if !ok {
				continue
			}
			if loginOnly && rm["login"] != true {
				continue
			}
			if n, _ := rm["name"].(string); n != "" {
				out[n] = true
			}
		}
		return out
	}
	had, has := names(before, true), names(after, false)
	var lost []string
	for n := range had {
		if !has[n] {
			lost = append(lost, n)
		}
	}
	sort.Strings(lost)
	return lost
}

var retentionRe = regexp.MustCompile(`^([0-9]+)([dwm])$`)

// retentionDays reads a recovery window ("7d", "4w", "3m"); empty keeps everything.
func retentionDays(s string) (days int, forever bool, ok bool) {
	if s == "" {
		return 0, true, true
	}
	m := retentionRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false, false
	}
	switch m[2] {
	case "w":
		n *= 7
	case "m":
		n *= 30
	}
	return n, false, true
}

// retentionShorter reports whether window a keeps less than window b. known is false
// when either cannot be read, which the caller treats as a refusal: it cannot tell.
func retentionShorter(a, b string) (shorter, known bool) {
	ad, af, aok := retentionDays(a)
	bd, bf, bok := retentionDays(b)
	if !aok || !bok {
		return false, false
	}
	switch {
	case af:
		return false, true
	case bf:
		return true, true
	}
	return ad < bd, true
}

func displayRetention(s string) string {
	if s == "" {
		return "keep everything"
	}
	return s
}

func jsonEqual(a, b interface{}) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

// shownValuePaths are the settings whose VALUES may be printed with a plan. Everything
// else is named by path only: the broker's values carry bcrypt hashes and its
// authority, and nothing about a plan should put those on a terminal or in a CI log.
var shownValuePaths = []string{
	"imageName", "instances", "storage.size", "walStorage.size", "parameters.",
	"container.resources.", "container.env.GOMEMLIMIT", "backup.retentionPolicy",
	"backup.schedule", "backup.walCompression", "backup.dataCompression",
	"backup.snapshotClass", "backup.objectStoreSchedule", "backup.walMaxParallel",
	"config.jetstream.fileStore.pvc.size",
	// The broker's route compression mode (nats_route_compression): one of five
	// words, and the reason the servers are about to restart.
	"config.cluster.merge.compression",
}

func shownValue(path string) bool {
	for _, p := range shownValuePaths {
		if path == p || (strings.HasSuffix(p, ".") && strings.HasPrefix(path, p)) {
			return true
		}
	}
	return false
}

// diffValues lists the settings that differ between two decoded values maps, one line
// each, sorted: the path, and for a shown setting its old and new values.
func diffValues(before, after map[string]interface{}) []string {
	fb, fa := map[string]interface{}{}, map[string]interface{}{}
	flattenValues("", before, fb)
	flattenValues("", after, fa)
	paths := map[string]bool{}
	for k := range fb {
		paths[k] = true
	}
	for k := range fa {
		paths[k] = true
	}
	var out []string
	for p := range paths {
		b, bok := fb[p]
		a, aok := fa[p]
		if bok && aok && jsonEqual(a, b) {
			continue
		}
		line := p
		if shownValue(p) {
			line += fmt.Sprintf(" %s -> %s", showLeaf(b, bok), showLeaf(a, aok))
		} else {
			switch {
			case !bok:
				line += " (added)"
			case !aok:
				line += " (removed)"
			default:
				line += " (changed)"
			}
		}
		out = append(out, line)
	}
	sort.Strings(out)
	return out
}

func showLeaf(v interface{}, ok bool) string {
	if !ok {
		return "(unset)"
	}
	if s, isStr := v.(string); isStr {
		return s
	}
	j, _ := json.Marshal(v)
	return string(j)
}

func flattenValues(prefix string, v interface{}, out map[string]interface{}) {
	m, ok := v.(map[string]interface{})
	if !ok || len(m) == 0 {
		if prefix != "" {
			out[prefix] = v
		}
		return
	}
	for k, child := range m {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		flattenValues(p, child, out)
	}
}

// statedByOperator reports whether the operator declared an instance-root variable
// themselves: in TF_VAR_<name>, or in a variables file OpenTofu loads on its own from
// the root's directory (terraform.tfvars, *.auto.tfvars, and their .json forms). Those
// are the places a dcctl apply honours, because tofu reads them with dcctl's own -var
// on top: a value set there survives every bootstrap and upgrade, one passed by hand
// with -var survives none.
func statedByOperator(rootdir, name string) bool {
	// The exact, case-sensitive prefix OpenTofu reads. os.Getenv is case-insensitive on Windows,
	// where tf_var_nats_memory_limit would otherwise count as stated and tofu would ignore it.
	for _, e := range os.Environ() {
		if v, ok := strings.CutPrefix(e, "TF_VAR_"+name+"="); ok && v != "" {
			return true
		}
	}
	entries, err := os.ReadDir(rootdir)
	if err != nil {
		return false
	}
	decl := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(name) + `\s*=`)
	for _, e := range entries {
		n := e.Name()
		// The two fixed names are found case-insensitively where the file system is (Windows finds
		// Terraform.tfvars for tofu); the auto-file suffixes are matched exactly, as tofu does.
		fixed := n
		if runtime.GOOS == "windows" {
			fixed = strings.ToLower(n)
		}
		if e.IsDir() || !(fixed == "terraform.tfvars" || fixed == "terraform.tfvars.json" ||
			strings.HasSuffix(n, ".auto.tfvars") || strings.HasSuffix(n, ".auto.tfvars.json")) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(rootdir, n))
		if err != nil {
			continue
		}
		// A .json form is read as JSON: its top-level keys are the declarations, on one
		// line or many. A file that does not parse is not read as declaring anything,
		// which leaves the refusal standing — the side to fail on.
		if strings.HasSuffix(n, ".json") {
			var m map[string]json.RawMessage
			if json.Unmarshal(b, &m) == nil {
				if _, ok := m[name]; ok {
					return true
				}
			}
			continue
		}
		if decl.Match(b) {
			return true
		}
	}
	return false
}

// sayKeptVolumes says which volumes keep a size other than the one this release
// creates. Volume sizes are kept on purpose (see volumeSize); saying so is what keeps the
// difference from being a surprise later.
func sayKeptVolumes(st *State) []string {
	var out []string
	for _, v := range []struct {
		what, live, release, name string
	}{
		{"JetStream volume", st.LiveVolumes.JetStream, releaseVolumeSize(st, "nats_jetstream_storage"), "nats_jetstream_storage"},
		{"event store volume", st.LiveVolumes.EventStore, releaseVolumeSize(st, "timescale_storage"), "timescale_storage"},
	} {
		if v.live == "" || v.release == "" || volumeSize(v.live, v.release) == v.release {
			continue
		}
		out = append(out, fmt.Sprintf("%s kept at %s; this release creates new instances with %s "+
			"(an upgrade never resizes a volume)", v.what, v.live, v.release))
	}
	return out
}

// releaseVolumeSize is the size this release gives a NEW instance's volume.
func releaseVolumeSize(st *State, name string) string {
	if p := sizeFor(st); p != nil {
		switch name {
		case "nats_jetstream_storage":
			return p.JetStreamStorage
		case "timescale_storage":
			return p.TimescaleStorage
		}
	}
	if st.Compact {
		switch name {
		case "nats_jetstream_storage":
			return compact.JetStreamStorage
		case "timescale_storage":
			return compact.TimescaleStorage
		}
	}
	return embeddedInstanceDefault(name)
}

// upgradeTofu is what the upgrade needs of a tofu runner. *tofuExec satisfies it.
type upgradeTofu interface {
	stateLister
	Plan(ctx context.Context, opts ...tfexec.PlanOption) (bool, error)
	ShowPlanFile(ctx context.Context, planPath string, opts ...tfexec.ShowOption) (*tfjson.Plan, error)
	Apply(ctx context.Context, opts ...applyOption) error
	infraOutputReader
}

// upgradeInfraPlan is a judged, saved plan of the instance root, ready to apply.
type upgradeInfraPlan struct {
	tf       upgradeTofu
	rootdir  string
	planPath string
	instance string
	vars     []string
	review   planReview
	kept     []string
	notes    []string
	// walNotice and walWarnings are said when the event store's max_wal_size rises.
	walNotice   string
	walWarnings []string
}

// say prints what the plan changes. It never prints a value outside shownValuePaths.
func (p *upgradeInfraPlan) say() {
	fmt.Println(color.WhiteString("\n  The instance's message broker and event store, from this release's infrastructure configuration:"))
	if len(p.review.Changes) == 0 {
		fmt.Println(color.GreenString("    already at this release; nothing to apply"))
	}
	for _, c := range p.review.Changes {
		gloss := ""
		switch c.Address {
		case natsReleaseAddress:
			gloss = " (the message broker: its servers restart one at a time when their settings change)"
		case tsdbReleaseAddress:
			gloss = " (the event store)"
		}
		fmt.Printf("    %s %s%s\n", c.Action, c.Address, gloss)
	}
	for _, l := range p.review.Lines {
		fmt.Printf("      %s\n", l)
	}
	for _, k := range p.kept {
		fmt.Println(color.YellowString("    %s", k))
	}
	for _, n := range p.notes {
		fmt.Println(color.YellowString("    ⚠ %s", n))
	}
	if p.walNotice != "" {
		fmt.Println(color.YellowString("    %s", p.walNotice))
	}
	for _, w := range p.walWarnings {
		fmt.Println(color.RedString("    ⚠ %s", w))
	}
	for _, w := range p.review.Warnings {
		fmt.Println(color.YellowString("    ⚠ %s", w))
	}
}

func removeSavedPlan(path string) (string, error) {
	err := os.Remove(path)
	switch {
	case err == nil:
		return "removed the saved plan", nil
	case os.IsNotExist(err):
		return "found the saved plan already absent", nil
	default:
		return fmt.Sprintf("could not remove the saved plan at %q: %s", path, operatorValue(err.Error())), err
	}
}

// Close removes this run's saved plan. State still needs hardening if removal fails.
func (p *upgradeInfraPlan) Close() error {
	_, err := removeSavedPlan(p.planPath)
	return errors.Join(err, hardenStateFiles(p.rootdir))
}

func (p *upgradeInfraPlan) closeAfterUpgrade(ctx context.Context, runErr error) error {
	status, err := removeSavedPlan(p.planPath)
	var local *plannedLocallyError
	if errors.As(runErr, &local) && local.cleanup == "" {
		local.cleanup = status
	}
	if err != nil {
		out(ctx).println(color.YellowString("warning: cleaning up the saved infrastructure plan: %s", status))
	}
	if err := hardenStateFiles(p.rootdir); err != nil {
		out(ctx).println(color.YellowString("warning: %s", operatorValue(err.Error())))
	}
	return runErr
}

// planUpgradeInfra settles the instance's inputs, opens the instance root (bootstrap's
// extract, init and fences) and returns a judged plan of it. It changes nothing in the
// cluster. The caller closes a real plan. A rehearsal returns only the review
// after deleting its temporary files. Tests can substitute a planner without tofu.
var planUpgradeInfra = planUpgradeInfraNow

func planUpgradeInfraNow(ctx context.Context, st *State) (_ *upgradeInfraPlan, err error) {
	if err := settleUpgradeInfraInputs(ctx, st); err != nil {
		return nil, err
	}
	inst, err := openInstanceRoot(ctx, st)
	if inst.rootdir != "" {
		defer func() {
			var local *plannedLocallyError
			if err != nil && !errors.As(err, &local) {
				local = &plannedLocallyError{err: err, rootdir: inst.rootdir}
				err = local
			}
			if inst.rehearsal != "" {
				if cleanup := os.RemoveAll(inst.rehearsal); cleanup != nil {
					err = errors.Join(err, fmt.Errorf("removing temporary rehearsal directory %q: %w", inst.rehearsal, cleanup))
				} else if local != nil {
					local.rehearsal = true
				}
			}
		}()
	}
	if err != nil {
		return nil, fmt.Errorf("opening instance %q's infrastructure configuration: %w. "+
			"--skip-infrastructure moves only the services", st.Instance, err)
	}
	p, err := prepareUpgradePlan(ctx, st, inst.tf, inst.rootdir)
	if err != nil {
		return nil, errors.Join(err, hardenStateFiles(inst.rootdir))
	}
	if r := p.review.WALRise; r != nil {
		p.walNotice, p.walWarnings = walNotices(ctx, st, *r)
	}
	return p, nil
}

// prepareUpgradePlan combines bootstrap's inputs with the choices recorded in state
// and plans through the gate.
func prepareUpgradePlan(ctx context.Context, st *State, tf upgradeTofu, rootdir string) (*upgradeInfraPlan, error) {
	state, err := tf.Show(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading instance %q's infrastructure state: %w", st.Instance, err)
	}
	if st.CarriedRestoreVars, err = carriedRestoreVars(state); err != nil {
		return nil, err
	}
	if err := spellVolumesAsRecorded(st, state); err != nil {
		return nil, err
	}
	if err := refuseUnchangedOrphanedVolume(state, st); err != nil {
		return nil, err
	}
	st.LiveMaxFileStore = maxStoreAfterGrowth(state, rootdir, st.LiveVolumes.JetStream, liveMaxFileStore(state))
	vars, err := instanceRootVarsIn(st, rootdir)
	if err != nil {
		return nil, err
	}
	vars, err = carryUpgradeSettings(st, state, rootdir, vars)
	if err != nil {
		return nil, err
	}
	p, err := planGated(ctx, tf, rootdir, vars, st.Instance)
	if err != nil {
		return nil, err
	}
	p.kept = sayKeptVolumes(st)
	p.notes = st.InfraNotes
	return p, nil
}

// planGated plans to a saved file and judges it. Its stdout stays quiet: see tofuExec.
func planGated(ctx context.Context, tf upgradeTofu, rootdir string, vars []string, instance string) (_ *upgradeInfraPlan, err error) {
	f, err := os.CreateTemp(rootdir, upgradePlanPattern)
	if err != nil {
		return nil, fmt.Errorf("making a file for instance %q's infrastructure plan: %w", instance, err)
	}
	planPath := f.Name()
	defer func() {
		if err != nil {
			status, _ := removeSavedPlan(planPath)
			err = &plannedLocallyError{err: err, rootdir: rootdir, cleanup: status}
		}
	}()
	if err := f.Close(); err != nil {
		return nil, err
	}
	opts := []tfexec.PlanOption{tfexec.Out(planPath)}
	for _, v := range vars {
		opts = append(opts, tfexec.Var(v))
	}
	if _, err := tf.Plan(ctx, opts...); err != nil {
		return nil, fmt.Errorf("planning instance %q's infrastructure: %w", instance, err)
	}
	// Before it is read, not after: the file holds what the state holds.
	if err := os.Chmod(planPath, stateFileMode); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	plan, err := tf.ShowPlanFile(ctx, planPath)
	if err != nil {
		return nil, fmt.Errorf("reading instance %q's infrastructure plan: %w", instance, err)
	}
	review, err := reviewUpgradePlan(instance, plan, operatorInputs{
		webSocketOff: slices.Contains(vars, "nats_mqtt_websocket=false"),
		declared:     func(name string) bool { return statedByOperator(rootdir, name) },
		passed:       func(name string) bool { return passedIn(vars, name) },
	})
	if err != nil {
		return nil, err
	}
	return &upgradeInfraPlan{tf: tf, rootdir: rootdir, planPath: planPath, instance: instance, vars: vars, review: review}, nil
}

// infraWaits are the waits applyUpgradeInfra makes, as functions so its decisions can
// be exercised without a cluster.
type infraWaits struct {
	admission func(context.Context) error
	broker    func(context.Context) error
	store     func(context.Context) error
	// claims re-reads the broker's volume claims after the rollout and fails when one is still
	// smaller than its request. Nil in a test that does not exercise it.
	claims func(context.Context) error
}

func clusterInfraWaits(st *State, typed kubernetes.Interface, dyn dynamic.Interface) infraWaits {
	ns := InstanceNamespace(st.Instance)
	return infraWaits{
		admission: func(ctx context.Context) error {
			return waitForCNPGAdmission(ctx, st.KubeContext, cnpgAdmissionTimeout)
		},
		broker: func(ctx context.Context) error {
			return waitForBrokerRollout(ctx, typed, ns, brokerRolloutTimeout, rolloutPollInterval)
		},
		claims: func(ctx context.Context) error {
			return verifyBrokerClaimsGrown(ctx, typed, ns, brokerClaimGrowTimeout, rolloutPollInterval)
		},
		store: func(ctx context.Context) error {
			if err := waitForCNPGClusterReady(ctx, dyn, typed, ns, TsdbClusterName, cnpgClusterReadyTimeout, rolloutPollInterval); err != nil {
				return fmt.Errorf("waiting for the event store to be healthy: %w", err)
			}
			return nil
		},
	}
}

var errRehearsalApplies = errors.New("a rehearsal (--dry-run) applies nothing; refusing to apply the infrastructure plan")

// applyUpgradeInfra applies the SAVED plan, records what the apply reports, and waits
// for the broker and the event store to be healthy.
//
// 🔴 BOTH WAITS RUN WHETHER OR NOT THIS PLAN TOUCHED THEM. A run that failed part-way
// leaves the releases already carrying the new values, so the re-run an operator is
// told to make plans no change at all — and a wait keyed on the plan would then move the
// services onto a broker still short a server. The broker wait costs one poll when healthy; the event store wait holds for three.
//
// The CloudNativePG admission race is retried once, as bootstrap's apply does — but by
// planning AGAIN through the gate, not by re-applying: a saved plan is stale after a
// partial apply, and an unjudged one is exactly what the gate exists to prevent.
func applyUpgradeInfra(ctx context.Context, st *State, p *upgradeInfraPlan, waits infraWaits) error {
	if st.DryRun {
		return errRehearsalApplies
	}
	// 🔴 THE EVENT STORE TUNING IS RECORDED BEFORE THE APPLY, NOT AFTER IT. The flags reach the
	// apply as -var on the plan, so nothing else holds them: an apply that reloads the store and
	// then fails, or an output read that fails after it, would leave the next (flagless) run
	// deriving the value the operator had just replaced. The plan has been judged by now, so a
	// refused one never gets here.
	if err := stillHoldsTheCluster(ctx, st, "recording the event store tuning"); err != nil {
		return err
	}
	if err := writeEventStoreVarFile(p.rootdir, st); err != nil {
		return err
	}
	// 🔴 THE FENCE SITS DIRECTLY BEFORE THE APPLY, after any planning: a lock reclaimed while
	// the plan was being made or read must stop this run before it applies it.
	if err := stillHoldsTheCluster(ctx, st, "applying the instance infrastructure plan"); err != nil {
		return err
	}
	if err := p.tf.Apply(ctx, applyPlan(p.planPath)); err != nil {
		if !isCNPGWebhookUnavailable(err.Error()) {
			return fmt.Errorf("applying instance %q's infrastructure: %w", st.Instance, err)
		}
		reportCNPGAdmissionWait(out(ctx))
		if werr := waits.admission(ctx); werr != nil {
			return fmt.Errorf("applying instance %q's infrastructure failed because the CloudNativePG "+
				"admission webhook was unreachable, and it did not recover: %w (original apply error: %v)",
				st.Instance, werr, err)
		}
		// 🔴 THE ADMISSION WAIT CAN TAKE MINUTES; the re-plan and the second apply are writes.
		if ferr := stillHoldsTheCluster(ctx, st, "re-planning and re-applying the instance infrastructure"); ferr != nil {
			return ferr
		}
		again, perr := planGated(ctx, p.tf, p.rootdir, p.vars, p.instance)
		if perr != nil {
			return fmt.Errorf("%w (the apply that triggered the re-plan failed with: %v)", perr, err)
		}
		again.kept, again.notes = p.kept, p.notes
		again.walNotice, again.walWarnings = p.walNotice, p.walWarnings
		// The plan this run reviewed first is replaced by the one it just judged; its file is
		// this run's own to remove.
		if status, err := removeSavedPlan(p.planPath); err != nil {
			out(ctx).println(color.YellowString("warning: %s", status))
		}
		*p = *again
		p.say()
		// ...and again after the re-plan, which is the part of the retry that takes the time.
		if ferr := stillHoldsTheCluster(ctx, st, "re-applying the instance infrastructure"); ferr != nil {
			return ferr
		}
		if rerr := p.tf.Apply(ctx, applyPlan(p.planPath)); rerr != nil {
			return fmt.Errorf("applying instance %q's infrastructure, retried after waiting on the "+
				"CloudNativePG admission webhook: %w (the apply that triggered the wait failed with: %v)",
				st.Instance, rerr, err)
		}
	}
	if err := readInstanceInfraOutputs(ctx, st, p.tf); err != nil {
		return err
	}
	st.InfraApplied = true
	recordMQTTNodePortAfterApply(out(ctx), st)
	if err := waits.broker(ctx); err != nil {
		return err
	}
	if waits.claims != nil {
		if err := waits.claims(ctx); err != nil {
			return err
		}
	}
	return waits.store(ctx)
}

// refuseUnchangedOrphanedVolume refuses, before anything is written, an upgrade over an orphaned
// broker whose claims are all still at the size the release last applied.
//
// 🔴 NOTHING WOULD RECREATE THE STATEFULSET. The helm provider upgrades a release only when its
// plan has a difference, and the only difference an orphaned broker brings is a volume size that
// moved. With the claims at the recorded size the plan is empty, the apply does nothing, and the
// upgrade would finish all its other work and then wait out the broker's rollout for a
// StatefulSet that was never coming back. The refusal names every claim below the largest, which
// is the one a half-finished patch leaves behind.
func refuseUnchangedOrphanedVolume(state *tfjson.State, st *State) error {
	if len(st.OrphanedClaims) == 0 {
		return nil
	}
	vals, found, err := releaseValuesInState(state, natsReleaseAddress)
	if err != nil || !found {
		return nil
	}
	recorded, ok := nestedString(vals, "config", "jetstream", "fileStore", "pvc", "size")
	if !ok || recorded == "" {
		return nil
	}
	rq, rerr := resource.ParseQuantity(recorded)
	lq, lerr := resource.ParseQuantity(st.LiveVolumes.JetStream)
	if rerr != nil || lerr != nil || rq.Cmp(lq) != 0 {
		return nil
	}
	largest := resource.Quantity{}
	for _, c := range st.OrphanedClaims {
		if q, err := resource.ParseQuantity(c.Size); err == nil && q.Cmp(largest) > 0 {
			largest = q
		}
	}
	var below []string
	for _, c := range st.OrphanedClaims {
		if q, err := resource.ParseQuantity(c.Size); err == nil && q.Cmp(largest) < 0 {
			below = append(below, fmt.Sprintf("%s (%s)", c.Name, c.Size))
		}
	}
	msg := fmt.Sprintf("instance %q's broker StatefulSet is gone, but its volume claims are at %s, the size the "+
		"broker was last applied with, so the apply has nothing to change and nothing would recreate the "+
		"StatefulSet. Nothing has been changed. Patch every claim to the new size first", st.Instance, recorded)
	if len(below) > 0 {
		msg += "; these are below the largest: " + strings.Join(below, ", ")
	}
	return fmt.Errorf("%s", msg)
}
