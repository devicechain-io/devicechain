// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	apply "github.com/devicechain-io/dc-k8s/apply"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

type upgradePause struct {
	entry        *corev1.ConfigMap
	record       pauseRecord
	beforeSubmit func(context.Context) error
	readyStamped bool
	replay       bool
}

// Find the record by live Instance UID before hydration can derive a source
// from the updated declaration, or Helm can report an already deployed v2.
func findUpgradePause(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface,
	opts UpgradeOptions,
) (*upgradePause, error) {
	inst, err := readInstanceCR(ctx, dyn, opts.Instance)
	if err != nil || inst == nil {
		return nil, err
	}
	if inst.UID == "" || inst.DeletionTimestamp != nil {
		return nil, fmt.Errorf("Instance %q has no stable identity for v2 pause recovery", opts.Instance)
	}
	ns, err := operator.Namespace()
	if err != nil {
		return nil, err
	}
	entry, err := typed.CoreV1().ConfigMaps(ns).Get(ctx, v2EntryName(string(inst.UID)), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the v2 pause entry for Instance %q: %w", opts.Instance, err)
	}
	if entry.Data[v2PauseKey] == "" {
		return nil, nil
	}
	revision, err := strconv.Atoi(entry.Data["helmRevision"])
	if err != nil || revision < 1 || entry.UID == "" || entry.DeletionTimestamp != nil ||
		entry.Data["schema"] != "1" || entry.Data["instanceUID"] != string(inst.UID) {
		return nil, fmt.Errorf("invalid v2 pause entry for Instance %q", opts.Instance)
	}
	p := &upgradePause{entry: entry}
	if err := json.Unmarshal([]byte(entry.Data[v2PauseKey]), &p.record); err != nil {
		return nil, fmt.Errorf("reading the v2 pause phase for Instance %q: %w", opts.Instance, err)
	}
	switch p.record.Phase {
	case "preparing", "stopping", "stopped", "restoring", "migration-started", "finalizing", "done":
	default:
		return nil, fmt.Errorf("unknown v2 pause phase %q for Instance %q", p.record.Phase, opts.Instance)
	}
	if p.record.Phase == "done" {
		return nil, nil // The crossing is complete. A later run is an ordinary upgrade.
	}
	version, registry := opts.ImageVersion, opts.ImageRegistry
	if version == "" {
		version = inst.Spec.ImageVersion
	}
	if registry == "" {
		registry = inst.Spec.ImageRegistry
	}
	if err := p.matchTarget(opts, version, registry); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *upgradePause) matchTarget(opts UpgradeOptions, version, registry string) error {
	data := p.entry.Data
	if opts.areaChangeRequested() {
		return fmt.Errorf("Instance %q must finish its v2 pause before changing areas", opts.Instance)
	}
	if version != data["targetVersion"] || normalizeRegistry(registry) != normalizeRegistry(data["targetRegistry"]) ||
		DefaultImageVersion != data["targetVersion"] {
		return fmt.Errorf("Instance %q has a v2 pause in phase %q for %s from %s. Rerun the same dcctl upgrade with that target and its matching dcctl build",
			opts.Instance, p.record.Phase, data["targetVersion"], data["targetRegistry"])
	}
	target, err := StampedReleaseManifest()
	if err != nil {
		return err
	}
	digest, err := releasemanifest.Digest(target)
	if err != nil {
		return err
	}
	if digest != data["targetManifest"] {
		return fmt.Errorf("Instance %q has a v2 pause for a different build of %s. Rerun the same dcctl upgrade with the previously accepted build",
			opts.Instance, data["targetVersion"])
	}
	return nil
}

func acceptMajorPausePlan(ctx context.Context, plan *corev1.ConfigMap, opts UpgradeOptions, ask func(string) bool) error {
	if plan == nil {
		return fmt.Errorf("the approved v1.18 source revision changed before planning the pause")
	}
	out(ctx).printf(`
Planned service pause for %s at Helm revision %s → %s.
  The API and console will be unavailable. Check interrupted writes before retrying.
  Only publishes that reach the broker's bounded capture storage can be retained. A full buffer or leader change can lose acknowledged messages. MQTT QoS 0 is best effort. New connections and reconnects can fail.
  HTTP ingest and LoRaWAN webhooks are not accepted or stored during the pause. The pause does not buffer LwM2M, external MQTT or Sparkplug.
`, plan.Data["bridgeRelease"], plan.Data["helmRevision"], plan.Data["targetVersion"])
	if opts.DryRun || opts.AcceptMajorPause || ask("Accept the planned service pause?") {
		return nil
	}
	return fmt.Errorf("planned service pause declined. To accept without a prompt, rerun with --accept-major-pause")
}

func recordMajorPausePlan(ctx context.Context, typed kubernetes.Interface, claim *Claim, accepted, current *corev1.ConfigMap, target pauseTarget) error {
	if current == nil || accepted == nil || !maps.Equal(accepted.Data, current.Data) {
		return fmt.Errorf("the v2 pause plan changed before admission. Rerun dcctl upgrade to review the new plan")
	}
	writers, err := newWriters(ctx, claim)
	if err != nil {
		return err
	}
	current = current.DeepCopy()
	raw, err := json.Marshal(pauseRecord{Phase: "preparing", Target: target})
	if err != nil {
		return err
	}
	current.Data[v2PauseKey] = string(raw)
	if err := writers.Attempt(ctx, "recording the accepted v2 pause plan", 5*time.Second, func(ctx context.Context) error {
		return writeV2EntryAttempt(ctx, typed, current)
	}); err != nil {
		return fmt.Errorf("recording the accepted v2 pause plan: %w", err)
	}
	return nil
}

// Keep manual claim and pending Helm recovery on their existing paths.
func resumeUpgradePauseAdmission(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface,
	st *State, opts UpgradeOptions, install string, p *upgradePause,
) error {
	if err := p.matchTarget(opts, st.ImageVersion, st.ImageRegistry); err != nil {
		return err
	}
	check := func(ctx context.Context) error {
		crd, storage, err := readLiveInstanceCRD(ctx, dyn, false)
		if err != nil {
			return err
		}
		proof, err := checkInstanceStorageProof(ctx, typed, p.entry.Namespace, crd, storage)
		if err != nil {
			return err
		}
		data := p.entry.Data
		if st.InstanceUID != data["instanceUID"] || string(crd.UID) != data["crdUID"] ||
			proof.Data["clusterUID"] != data["clusterUID"] || proof.Data["rewriteID"] != data["rewriteID"] {
			return fmt.Errorf("the Instance or storage proof changed since the v2 pause plan was accepted")
		}
		return nil
	}
	if opts.DryRun {
		if err := check(ctx); err != nil {
			return err
		}
		out(ctx).printf("Would resume the accepted v2 pause in phase %q.\n", p.record.Phase)
		return nil
	}
	claim, err := takeUpgradeClaim(ctx, st.KubeContext, st.Instance, func(ctx context.Context) error {
		live, err := findUpgradePause(ctx, dyn, typed, opts)
		if err != nil {
			return err
		}
		if live == nil || live.entry.UID != p.entry.UID || live.entry.ResourceVersion != p.entry.ResourceVersion {
			return fmt.Errorf("the v2 pause entry changed before taking the upgrade claim. Rerun dcctl upgrade")
		}
		if err := requireOperatorFor(ctx, st.KubeContext, "an upgrade", install); err != nil {
			return err
		}
		if err := precheckPendingRelease(st); err != nil {
			return err
		}
		if err := precheckPublisherCensusWith(ctx, typed, st); err != nil {
			return err
		}
		if err := RefuseForPendingOperation(ctx, dyn, st.Instance, "an upgrade"); err != nil {
			return err
		}
		if err := recheckInstallRecord(ctx, typed, st, install); err != nil {
			return err
		}
		return check(ctx)
	})
	if err != nil {
		return err
	}
	st.Claim = claim
	return finishUpgradePhase(ctx, dyn, st.Instance, st, claim, finishFleetOTAAfterPause(ctx, st, executeUpgradePause(ctx, dyn, typed, st)))
}

var (
	pauseStores = v2Pause.databases
	pauseHelm   = helmInstall
)

func executeUpgradePause(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface, st *State) error {
	writers, err := newWriters(ctx, st.Claim)
	if err != nil {
		return err
	}
	p := v2Pause{typed, dyn, writers, st}
	entry := st.pause.entry
	run := func(ctx context.Context, restore bool) error {
		return p.reconcile(ctx, st.Instance, entry.Namespace, entry.Name, entry.UID, restore, st.KubeContext)
	}
	if st.pause.record.Phase == "restoring" {
		return errors.Join(errors.New("previous stop failed. Rerun dcctl upgrade after source restoration"), run(ctx, true))
	}
	err = run(ctx, false)
	switch st.pause.record.Phase {
	case "preparing", "stopping", "stopped":
		if err != nil {
			// Re-read the durable phase even on a lost migration write reply.
			// reconcile refuses restore if the server committed that write.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*pauseWait)
			defer cancel()
			return errors.Join(err, run(cleanup, true))
		}
	}
	return err
}

type pauseTarget struct {
	Settings string
	Replicas map[string]int64
}

func planPauseTarget(ctx context.Context, st *State) error {
	ch, err := loadEmbeddedChart()
	if err != nil {
		return err
	}
	vals := authoringValues(st)
	paths := [][]string{{"replicas"}, {"frontend", "replicas"}}
	for _, area := range slices.Sorted(maps.Keys(asMap(vals["functionalAreas"]))) {
		paths = append(paths, []string{"functionalAreas", area, "replicas"})
	}
	for _, path := range paths {
		if n, ok := asCount(valueAt2(vals, path...)); ok && n == 0 {
			return fmt.Errorf("the v2 pause cannot use an explicit zero at %s", strings.Join(path, "."))
		}
	}
	counts, err := renderedPauseReplicas(ctx, ch, vals)
	if err != nil {
		return err
	}
	st.pauseTarget.Replicas = counts
	need, err := upgradeLoginNeed(st)
	if err != nil {
		return err
	}
	// Pin tuning and login sizing. The existing Secret steps settle runtime credentials.
	// functionalAreas names the Sparkplug and LwM2M settings, without their credentials, but looks
	// the same whether they were withdrawn or not given. Pin that too: a retry that withdraws
	// them can skip Helm and delete a Secret the deployed release still names.
	raw, err := json.Marshal([]any{effectiveSize(st), effectiveOverlay(st), st.SkipInfrastructure,
		vals["profile"], vals["enabledFunctionalAreas"], vals["frontend"], vals["functionalAreas"],
		need.Instance, need.Areas, need.shares,
		st.SparkplugSourcesGiven, st.Lwm2mIdentitiesGiven, st.MqttDeviceUplinks})
	if err != nil {
		return err
	}
	st.pauseTarget.Settings = fmt.Sprintf("%x", sha256.Sum256(raw))
	return nil
}

func renderedPauseReplicas(ctx context.Context, ch *chart.Chart, vals map[string]any) (map[string]int64, error) {
	manifest, err := renderChartClientSide(ctx, ch, vals)
	if err != nil {
		return nil, err
	}
	objs, err := apply.Decode([]byte(manifest))
	if err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	for _, obj := range objs {
		switch obj.GetKind() {
		case "CronJob":
			return nil, fmt.Errorf("the v2 pause cannot verify target CronJob %s", obj.GetName())
		case "Deployment":
			n, _, err := unstructured.NestedInt64(obj.Object, "spec", "replicas")
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("target Deployment %s must render a positive replica count", obj.GetName())
			}
			counts[obj.GetName()] = n
		}
	}
	return counts, nil
}

func (p pauseTarget) check(live []pauseWorkload, verifyCounts bool) error {
	missing := maps.Clone(p.Replicas)
	for _, w := range live {
		name := w.obj.GetName()
		n, ok := p.Replicas[name]
		if !ok || w.field != "replicas" {
			return fmt.Errorf("workload %s is absent from the v2 target render", w.key())
		}
		if verifyCounts && (w.value != n || w.obj.GetDeletionTimestamp() != nil) {
			return fmt.Errorf("target Deployment %s has not reached its pinned replica count %d", name, n)
		}
		delete(missing, name)
	}
	if verifyCounts && len(missing) > 0 {
		return fmt.Errorf("missing target Deployments: %s", strings.Join(slices.Sorted(maps.Keys(missing)), ", "))
	}
	return nil
}

func (p v2Pause) proveStop(ctx context.Context, r pauseRecord) error {
	st := p.upgrade
	if err := p.waitPausePods(ctx, InstanceNamespace(st.Instance), r.Workloads, true); err != nil {
		return err
	}
	db, err := pauseStores(p, ctx, st.Instance, st.KubeContext)
	if err != nil {
		return err
	}
	return db.prove(ctx, st.Instance, r)
}

func (p v2Pause) advance(ctx context.Context, r *pauseRecord, save func(string) error) error {
	st := p.upgrade
	if r.Workloads == nil || r.Servers[0] == "" || r.Servers[1] == "" {
		return fmt.Errorf("incomplete v2 stop snapshot")
	}
	if r.Phase == "stopped" {
		if err := p.proveStop(ctx, *r); err != nil {
			return err
		}
		if err := save("migration-started"); err != nil {
			return err
		}
		st.pause.record = *r
	}
	if r.Phase == "migration-started" {
		if err := p.migrate(ctx, r, save); err != nil {
			return err
		}
		if err := save("finalizing"); err != nil {
			return err
		}
	}
	ns := InstanceNamespace(st.Instance)
	live, err := p.workloads(ctx, ns)
	if err != nil {
		return err
	}
	if r.Phase != "finalizing" {
		return fmt.Errorf("unexpected phase %q before resuming schedules", r.Phase)
	}
	if err := st.pauseTarget.check(live, true); err != nil {
		return err
	}
	if err := p.restorePauseJobs(ctx, st.Instance, st.KubeContext, *r); err != nil {
		return err
	}
	if err := stillHoldsTheCluster(ctx, st, "trimming the instance's database login"); err != nil {
		return err
	}
	if err := resizeUpgradeLogin(ctx, st, loginResizeShrink); err != nil {
		return err
	}
	if err := waitForGatewayCertificate(ctx, p.dynamic, st); err != nil {
		return err
	}
	if !overlayEnvelopesOn(st.ValuesOverlay) {
		if err := settleEnvelopeMarks(ctx, p.dynamic, st); err != nil {
			return err
		}
	}
	if err := recordRunEnded(ctx, p.dynamic, "upgrade", st.Instance, st, st.Claim, nil); err != nil {
		return err
	}
	st.pause.readyStamped = true
	return save("done")
}

// targetStarted reports whether an earlier submit brought up the v2 target. It
// refuses if anything enabled or running is not the target's image: a source
// writer that came back must not run beside the migration.
func (p v2Pause) targetStarted(ctx context.Context, ns string) (bool, error) {
	manifest, err := StampedReleaseManifest()
	if err != nil {
		return false, err
	}
	target := []v2ReleaseImages{releaseInventory(manifest)}
	deployments, err := p.kube.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{LabelSelector: areaLabel})
	if err != nil {
		return false, err
	}
	started := false
	for _, d := range deployments.Items {
		if d.Spec.Replicas != nil && *d.Spec.Replicas == 0 {
			continue
		}
		area := d.Labels[areaLabel]
		if !target[0].matchesSpec(area, areaContainer(d.Spec.Template.Spec.Containers, area).Image) {
			return false, fmt.Errorf("Deployment %s was enabled during the v2 pause without the target image. Scale it to zero and rerun the same dcctl upgrade", d.Name)
		}
		started = true
	}
	pods, err := p.kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: areaLabel})
	if err != nil {
		return false, err
	}
	platforms := map[string]string{}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if fenceTerminalPod(pod) {
			continue
		}
		area := pod.Labels[areaLabel]
		digest := observeFencePod(pod, area, "", area).ImageDigest
		unstarted := pod.Status.Phase == corev1.PodPending && digest == ""
		if err := checkV2PodImage(ctx, p.kube, pod, area, digest, unstarted, target, platforms); err != nil {
			return false, fmt.Errorf("Pod %s in area %q %w during the v2 pause. Stop it and rerun the same dcctl upgrade", pod.Name, area, err)
		}
		started = true
	}
	return started, nil
}

func (p v2Pause) migrate(ctx context.Context, r *pauseRecord, save func(string) error) error {
	st := p.upgrade
	cfg, err := helmActionConfigFor(st.KubeContext)
	if err != nil {
		return err
	}
	last, err := cfg.Releases.Last(helmReleaseNameFor(st.Instance))
	if err != nil {
		return err
	}
	first := strconv.Itoa(last.Version) == st.pause.entry.Data["helmRevision"]
	if !first && (last.Chart == nil || last.Chart.Metadata == nil ||
		last.Chart.Metadata.AppVersion != st.ImageVersion || last.Chart.Metadata.Annotations[chartReleaseManifest] != DefaultReleaseManifest) {
		return fmt.Errorf("unexpected Helm revision %d during v2 pause", last.Version)
	}
	if last.Info == nil || last.Info.Status.IsPending() {
		return fmt.Errorf("unsettled Helm revision %d during v2 pause", last.Version)
	}
	ns := InstanceNamespace(st.Instance)
	if !first && last.Info.Status == release.StatusDeployed {
		live, err := p.workloads(ctx, ns)
		if err != nil {
			return err
		}
		st.pause.replay = st.pauseTarget.check(live, true) == nil
	}
	st.pause.beforeSubmit = func(ctx context.Context) error {
		if r.SubmitStarted {
			started, err := p.targetStarted(ctx, ns)
			if err != nil || started {
				return err
			}
			// The earlier run may have died before Helm wrote anything, so its stop proof is stale.
		}
		// The proof is taken again under the login lock, right before anything changes.
		stopped := func(ctx context.Context) error { return p.proveStop(ctx, *r) }
		if err := stopped(ctx); err != nil {
			return err
		}
		if err := settleSchemaOwners(ctx, st, st.Install.Outputs.Rdb, stopped); err != nil {
			return err
		}
		if r.SubmitStarted {
			return nil
		}
		r.SubmitStarted = true
		return save("migration-started")
	}
	if err := runStreamed("Upgrading the instance's services", "helm upgrade", func() error {
		return pauseHelm(ctx, st)
	}); err != nil {
		return err
	}
	if err := waitForAreasStep(ctx, p.kube, InstanceNamespace(st.Instance), "waiting for the services",
		areaReadyTimeout, areaReadyPollInterval); err != nil {
		return err
	}
	live, err := p.workloads(ctx, InstanceNamespace(st.Instance))
	if err != nil {
		return err
	}
	if err := st.pauseTarget.check(live, true); err != nil {
		return err
	}
	target, err := StampedReleaseManifest()
	if err != nil {
		return err
	}
	areas, err := functionalarea.ResolveProfileAreas(st.Profile, st.EnableAreas)
	if err != nil {
		return err
	}
	return checkV2Pods(ctx, p.kube, st.Instance, areas, true, []v2ReleaseImages{releaseInventory(target)})
}
