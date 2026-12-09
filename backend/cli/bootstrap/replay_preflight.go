// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// The replay preflight judges what is RUNNING, not what was applied. Failed-event replay
// may only be activated once every process that writes events, mutates the device registry
// or publishes live readings runs an approved build that has advertised the replay protocol —
// a property of Pods, their owning ReplicaSets and their container incarnations, which no
// Deployment spec can show: an updated template sits in front of an old running Pod, a Pod
// that never became ready, and a Pod held terminating by a finalizer alike. So the preflight
// reads the live inventory the rollout fence reads (listFencePods) and refuses on each of
// them. It applies nothing and activates nothing: activation stays refused
// (readingquota.RequireReplayActivation) until the later slice that seals the event
// identity watermark under the instance operation lease. Its production caller is
// runReplayPreflight (replay_preflight_run.go).

// replayWriterAreas write events or mutate the device registry, the two sides of the event
// identity cutover. They are required whatever the profile, so their absence is a blocker.
// The list is the rollout fence's, the same one a replay protocol manifest must cover.
var replayWriterAreas = rolloutfence.ReplayWriterAreas()

// replayLivePublisherAreas publish live readings against the shared reading budget; each one
// the instance enables is required.
var replayLivePublisherAreas = rolloutfence.ReplayLivePublisherAreas()

// ReplayPreflightReason is a machine reason for a replay preflight blocker. The protocol
// evidence reasons are the rollout fence's own (rolloutfence.Reason).
type ReplayPreflightReason string

const (
	ReplayWorkloadMissing      ReplayPreflightReason = "WORKLOAD_MISSING"
	ReplayRolloutIncomplete    ReplayPreflightReason = "ROLLOUT_INCOMPLETE"
	ReplayNoCurrentRevision    ReplayPreflightReason = "NO_CURRENT_REPLICASET"
	ReplayPodNotCurrent        ReplayPreflightReason = "POD_NOT_CURRENT_REVISION"
	ReplayPodNotReady          ReplayPreflightReason = "POD_NOT_READY"
	ReplayPodTerminating       ReplayPreflightReason = "POD_TERMINATING"
	ReplayUnapprovedImage      ReplayPreflightReason = "UNAPPROVED_IMAGE"
	ReplayNoServingProcess     ReplayPreflightReason = "NO_SERVING_PROCESS"
	replayEvidenceReasonPrefix                       = "EVIDENCE_"
)

// ReplayPreflightBlocker names the workload and, where there is one, the exact Pod and
// container incarnation that blocks activation.
type ReplayPreflightBlocker struct {
	Area string `json:"area"`
	// Probe names the authenticated probe that blocks, for a probe blocker.
	Probe       string                `json:"probe,omitempty"`
	Pod         string                `json:"pod,omitempty"`
	PodUID      string                `json:"podUid,omitempty"`
	Incarnation string                `json:"incarnation,omitempty"`
	Reason      ReplayPreflightReason `json:"reason"`
	Detail      string                `json:"detail"`
}

// ReplayRolloutPlan is the rollout activation would REQUEST. The preflight reports it and
// applies nothing.
type ReplayRolloutPlan struct {
	// Recreate lists the areas whose Deployments activation would roll with strategy Recreate.
	Recreate []string `json:"recreate"`
	Reason   string   `json:"reason"`
}

type ReplayPreflightReport struct {
	Instance string                   `json:"instance"`
	Required []string                 `json:"required"`
	Blockers []ReplayPreflightBlocker `json:"blockers"`
	Rollout  ReplayRolloutPlan        `json:"rollout"`
}

// replayPreflightInput is what the preflight judges the live inventory against.
type replayPreflightInput struct {
	Instance string
	// Areas are the instance's enabled functional areas.
	Areas []string
	// Approved maps an area and a running image digest to the protocol level compiled into
	// that release image — the rollout fence's release manifest.
	Approved rolloutfence.Manifest
	// Levels is the replay protocol level each required area must advertise.
	Levels map[string]int64
	// Evidence is the fence ledger's process evidence, read at AsOfMillis on the database
	// clock; Lifetime is the instance's heartbeat lifetime. AsOfMillis must come from the same
	// database clock as the ledger read that returned Evidence, never the local wall clock:
	// Ledger.Inspect returns it as Inspection.AsOfMillis.
	Evidence   []rolloutfence.Evidence
	AsOfMillis int64
	Lifetime   time.Duration
	// WatermarkSealed says the event identity watermark is already committed.
	WatermarkSealed bool
	// CheckHeld, when set, confirms the instance operation lease after the inventory is read.
	CheckHeld func(context.Context) error
}

// replayRequiredAreas is both writer areas and every enabled live publisher.
func replayRequiredAreas(enabled []string) []string {
	required := slices.Clone(replayWriterAreas)
	for _, area := range replayLivePublisherAreas {
		if slices.Contains(enabled, area) {
			required = append(required, area)
		}
	}
	slices.Sort(required)
	return required
}

// replayRolloutPlan: with no committed watermark, the first activation must drain every legacy
// event writer before a replacement derives a key, so it requests Recreate for event-management
// alone. Once sealed, upgrades and off/on toggles roll normally.
func replayRolloutPlan(sealed bool) ReplayRolloutPlan {
	if sealed {
		return ReplayRolloutPlan{Recreate: []string{}, Reason: "the event identity watermark is sealed; no rollout is required"}
	}
	return ReplayRolloutPlan{
		Recreate: []string{"event-management"},
		Reason:   "no event identity watermark is committed: the first activation drains every legacy event writer before sealing one",
	}
}

func replayPreflight(ctx context.Context, kube kubernetes.Interface, in replayPreflightInput) (ReplayPreflightReport, error) {
	required := replayRequiredAreas(in.Areas)
	report := ReplayPreflightReport{
		Instance: in.Instance, Required: required, Blockers: []ReplayPreflightBlocker{},
		Rollout: replayRolloutPlan(in.WatermarkSealed),
	}
	block := func(b ReplayPreflightBlocker) { report.Blockers = append(report.Blockers, b) }
	ns := InstanceNamespace(in.Instance)

	current := make(map[string]types.UID, len(required))
	for _, area := range required {
		d, err := kube.AppsV1().Deployments(ns).Get(ctx, area, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			block(ReplayPreflightBlocker{Area: area, Reason: ReplayWorkloadMissing, Detail: fmt.Sprintf("Deployment %s/%s does not exist", ns, area)})
			continue
		}
		if err != nil {
			return ReplayPreflightReport{}, fmt.Errorf("reading Deployment %s/%s: %w", ns, area, err)
		}
		if !deploymentRolledOut(d) {
			block(ReplayPreflightBlocker{Area: area, Reason: ReplayRolloutIncomplete, Detail: describeRollout(d)})
		}
		set, err := currentReplicaSet(ctx, kube, d)
		if err != nil {
			return ReplayPreflightReport{}, err
		}
		if set == "" {
			block(ReplayPreflightBlocker{Area: area, Reason: ReplayNoCurrentRevision,
				Detail: fmt.Sprintf("no ReplicaSet of Deployment %s carries its current pod template", area)})
			continue
		}
		current[area] = set
	}

	pods, err := listFencePods(ctx, kube, in.Instance, required)
	if err != nil {
		return ReplayPreflightReport{}, err
	}
	// Evidence the live inventory does not account for is a process that may still hold a
	// writer's credentials: a Pod force-deleted from a lost node, an earlier incarnation of a
	// restarted container. verifyFenceDepartures confirms each by name, as a raise does, and
	// DepartureBlockers applies the raise's departure rule to the result.
	var evidence []rolloutfence.Evidence
	for _, e := range in.Evidence {
		if slices.Contains(required, e.Area) {
			evidence = append(evidence, e)
		}
	}
	departed, err := verifyFenceDepartures(ctx, kube, in.Instance, pods, evidence)
	if err != nil {
		return ReplayPreflightReport{}, err
	}
	observed := make([]rolloutfence.Process, 0, len(pods)+len(departed))
	names := make(map[fenceProcessKey]string, len(pods)+len(departed)+len(evidence))
	for _, p := range slices.Concat(pods, departed) {
		observed = append(observed, p.Process)
		names[fenceProcessKey{p.Area, p.PodUID, p.Incarnation}] = p.name
	}
	for _, e := range evidence {
		if k := (fenceProcessKey{e.Area, e.PodUID, e.Incarnation}); names[k] == "" {
			names[k] = e.PodName
		}
	}
	for _, b := range rolloutfence.DepartureBlockers(observed, evidence, in.AsOfMillis, in.Lifetime) {
		block(ReplayPreflightBlocker{Area: b.Area, Pod: names[fenceProcessKey{b.Area, b.PodUID, b.Incarnation}],
			PodUID: b.PodUID, Incarnation: b.Incarnation,
			Reason: ReplayPreflightReason(replayEvidenceReasonPrefix + string(b.Reason)), Detail: b.Reason.Message()})
	}
	if in.CheckHeld != nil {
		if err := in.CheckHeld(ctx); err != nil {
			return ReplayPreflightReport{}, err
		}
	}
	byProcess := make(map[fenceProcessKey]*rolloutfence.Evidence, len(evidence))
	for i := range evidence {
		e := &evidence[i]
		byProcess[fenceProcessKey{e.Area, e.PodUID, e.Incarnation}] = e
	}
	serving := make(map[string]bool, len(required))
	for _, p := range pods {
		pod := func(reason ReplayPreflightReason, detail string) {
			block(ReplayPreflightBlocker{Area: p.Area, Pod: p.name, PodUID: p.PodUID, Incarnation: p.Incarnation, Reason: reason, Detail: detail})
		}
		clean := true
		fail := func(reason ReplayPreflightReason, detail string) { clean = false; pod(reason, detail) }
		if p.State == rolloutfence.Terminating {
			fail(ReplayPodTerminating, "the Pod is terminating and may still be writing")
		}
		if want := current[p.Area]; want == "" || p.replicaSetUID != want {
			fail(ReplayPodNotCurrent, fmt.Sprintf("the Pod is not owned by the current ReplicaSet of Deployment %s (owner %q)", p.Area, p.replicaSet))
		}
		if p.State != rolloutfence.Running || !p.ready {
			fail(ReplayPodNotReady, "the Pod's application container is not running and ready")
		}
		if p.ImageDigest == "" {
			fail(ReplayUnapprovedImage, "the running container reports no image digest")
		} else if _, ok := in.Approved[p.Area][p.ImageDigest]; !ok {
			fail(ReplayUnapprovedImage, fmt.Sprintf("running image %s is not an approved build of %s", p.ImageDigest, p.Area))
		}
		if reason := rolloutfence.AssessEvidence(p.Process, byProcess[fenceProcessKey{p.Area, p.PodUID, p.Incarnation}],
			in.AsOfMillis, in.Lifetime, in.Levels[p.Area]); reason != "" {
			fail(ReplayPreflightReason(replayEvidenceReasonPrefix+string(reason)), reason.Message())
		}
		if clean {
			serving[p.Area] = true
		}
	}
	for _, area := range required {
		if _, rolled := current[area]; rolled && !serving[area] {
			block(ReplayPreflightBlocker{Area: area, Reason: ReplayNoServingProcess, Detail: "no Pod of the current revision passes every check"})
		}
	}
	sortReplayBlockers(report.Blockers)
	return report, nil
}

// currentReplicaSet returns the UID of the ReplicaSet the Deployment controls whose pod
// template is the Deployment's current one — the rule the Deployment controller itself uses
// to find its new ReplicaSet (templates equal apart from the pod-template-hash label).
// Ownership is by controller UID, so a ReplicaSet merely named like the Deployment's does not count.
func currentReplicaSet(ctx context.Context, kube kubernetes.Interface, d *appsv1.Deployment) (types.UID, error) {
	sets, err := kube.AppsV1().ReplicaSets(d.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("listing ReplicaSets in %s: %w", d.Namespace, err)
	}
	for _, rs := range rolloutReplicaSetsByDeployment(sets.Items)[d.UID] {
		if rs.UID != "" && fenceWorkloadController(rs, "Deployment") != nil && templatesEqualIgnoringHash(&rs.Spec.Template, &d.Spec.Template) {
			return rs.UID, nil
		}
	}
	return "", nil
}

func templatesEqualIgnoringHash(a, b *corev1.PodTemplateSpec) bool {
	a, b = a.DeepCopy(), b.DeepCopy()
	delete(a.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
	delete(b.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
	return apiequality.Semantic.DeepEqual(a, b)
}

func describeRollout(d *appsv1.Deployment) string {
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	s := d.Status
	return fmt.Sprintf("generation %d observed %d; %d/%d updated, %d total, %d available",
		d.Generation, s.ObservedGeneration, s.UpdatedReplicas, desired, s.Replicas, s.AvailableReplicas)
}
