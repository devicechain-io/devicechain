// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dc "github.com/devicechain-io/dc-k8s/api/v1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-k8s/imageindex"
)

var (
	areaNamePattern       = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	imageTagPattern       = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
	imageReferencePattern = regexp.MustCompile(`^[a-z0-9]+(?:[._-]+[a-z0-9]+)*(?::[0-9]+)?(?:/[a-z0-9]+(?:[._-]+[a-z0-9]+)*)*(?::[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127})?(?:@sha256:[a-f0-9]{64}|@sha512:[a-f0-9]{128})?$`)
	imageDigestPattern    = regexp.MustCompile(`^(?:sha256:[a-f0-9]{64}|sha512:[a-f0-9]{128})$`)
	releaseTagPattern     = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(?:alpha|beta|rc)\.[0-9]+)?$`)
)

// publicReleaseTagPattern is the shape of a DeviceChain release tag: three
// numeric components of at most three digits each, with an optional
// pre-release counter. It is deliberately narrower than releaseTagPattern.
// A tag of this shape carries no free text, so it is safe to name in a
// condition message, and it needs no list kept in step with each release
// (an operator would otherwise describe every newer release generically).
var publicReleaseTagPattern = regexp.MustCompile(`^v?(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})(?:-(?:alpha|beta|rc)\.(0|[1-9][0-9]{0,2}))?$`)

// publicReleaseTag reports whether a tag may be named verbatim in a
// condition message. Anything else gets generic wording; structured status
// still carries the exact tag.
func publicReleaseTag(tag string) bool {
	return publicReleaseTagPattern.MatchString(tag)
}

func validValue(value string, shape *regexp.Regexp) string {
	if shape.MatchString(value) {
		return value
	}
	return ""
}

func publicArea(name string) string {
	if functionalarea.Known(functionalarea.FunctionalArea(name)) {
		return name
	}
	return "an unrecognized area"
}

// mainContainerName comes from the Deployment. Prefer the chart's container name
// when present, including when an admission webhook inserts a sidecar.
func mainContainerName(d *appsv1.Deployment) string {
	containers := d.Spec.Template.Spec.Containers
	area := d.Labels[areaLabel]
	for _, c := range containers {
		if c.Name == area {
			return c.Name
		}
	}
	if len(containers) > 0 {
		return containers[0].Name
	}
	return ""
}

// observedPodVersions follows controller references by UID. A label alone
// cannot make a stray Pod count toward a rollout.
//
// platformOf names a node's os/arch ("" when it cannot be read): a platform child of a
// pinned index counts only on a node of that platform.
func observedPodVersions(deployments []appsv1.Deployment, sets []appsv1.ReplicaSet, pods []corev1.Pod,
	platformOf func(node string) string) map[string][]string {
	type workload struct {
		area, container string
	}
	areas := make(map[types.UID]workload, len(deployments))
	for i := range deployments {
		d := &deployments[i]
		if d.UID != "" {
			areas[d.UID] = workload{d.Labels[areaLabel], mainContainerName(d)}
		}
	}
	owners := make(map[types.UID]workload, len(sets))
	for i := range sets {
		rs := &sets[i]
		if owner := appsController(rs, "Deployment"); rs.UID != "" && owner != nil {
			owners[rs.UID] = areas[owner.UID]
		}
	}
	versions := make(map[string][]string, len(areas))
	for i := range pods {
		pod := &pods[i]
		owner := appsController(pod, "ReplicaSet")
		if owner == nil {
			continue
		}
		w := owners[owner.UID]
		if w.area != "" && w.container != "" {
			if tag, running := runningContainers(pod, platformOf(pod.Spec.NodeName))[w.container]; running {
				versions[w.area] = append(versions[w.area], tag)
			}
		}
	}
	return versions
}

func appsController(obj metav1.Object, kind string) *metav1.OwnerReference {
	owner := metav1.GetControllerOf(obj)
	if owner != nil && owner.Kind == kind && owner.APIVersion == appsv1.SchemeGroupVersion.String() {
		return owner
	}
	return nil
}

// imageIndexAnnotation carries the image index dcctl pinned, base64-encoded.
const imageIndexAnnotation = "devicechain.io/image-index"

func runningContainers(pod *corev1.Pod, platform string) map[string]string {
	var versions map[string]string
	if pod.Status.Phase != corev1.PodRunning {
		return nil
	}
	for _, c := range pod.Status.ContainerStatuses {
		if c.State.Running == nil {
			continue
		}
		if versions == nil {
			versions = make(map[string]string)
		}
		var declared string
		for _, spec := range pod.Spec.Containers {
			if spec.Name == c.Name {
				declared = spec.Image
				break
			}
		}
		versions[c.Name] = runningTag(declared, c.Image, c.ImageID, pod.Annotations[imageIndexAnnotation], platform)
	}
	return versions
}

// runningTag names the release a container runs. A Pod that carries the image index
// dcctl pinned (the devicechain.io/image-index annotation) is judged strictly: its
// ImageID must be the index digest, or the child those verified bytes list for the node's
// own os/arch. Without an ImageID there is no runtime evidence, so nothing is claimed.
// Every other Pod -- tag-only, or pinned by a renderer that records no index -- is
// judged exactly as before the annotation existed.
func runningTag(declared, image, imageID, index, platform string) string {
	if index == "" || !strings.Contains(declared, "@") {
		return legacyRunningTag(declared, image, imageID)
	}
	declared = validValue(declared, imageReferencePattern)
	tag := imageTag(declared)
	if tag == "" {
		return ""
	}
	wantRepo, wantDigest := imageIdentity(declared)

	// Image only echoes what was requested, so it is never evidence here.
	if imageID == "" {
		return ""
	}
	repo, digest := imageIdentity(strings.TrimPrefix(imageID, "containerd://"))
	if digest == "" || (repo != "" && repo != wantRepo) {
		return ""
	}
	if digest == wantDigest {
		return tag
	}
	// Each Pod carries its own revision's index. Never trust a child list
	// without hashing the original bytes against this Pod's immutable pin.
	if platform == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(index)
	if err != nil {
		return ""
	}
	children, err := imageindex.ValidateRelease(raw, wantDigest)
	if err != nil {
		return ""
	}
	for _, child := range children {
		if child.Digest == digest && osArch(child.Platform) == platform {
			return tag
		}
	}
	return ""
}

// osArch drops a platform's variant: the release index lists one child per os/arch.
func osArch(platform string) string {
	parts := strings.SplitN(platform, "/", 3)
	if len(parts) < 2 {
		return platform
	}
	return parts[0] + "/" + parts[1]
}

// legacyRunningTag is the observation every Pod without an index record still gets.
func legacyRunningTag(declared, image, imageID string) string {
	if !imageDigestPattern.MatchString(image) {
		if tag := imageTag(validValue(image, imageReferencePattern)); tag != "" {
			return tag
		}
	}
	if declared == "" {
		return ""
	}
	return tagFromRuntimeDigest(declared, image, imageID)
}

func tagFromRuntimeDigest(declared string, observed ...string) string {
	tag := imageTag(validValue(declared, imageReferencePattern))
	if tag == "" {
		return ""
	}
	wantRepo, wantDigest := imageIdentity(declared)
	for _, ref := range observed {
		repo, digest := imageIdentity(ref)
		if imageDigestPattern.MatchString(digest) &&
			(repo == wantRepo || (repo == "" && wantDigest != "")) &&
			(wantDigest == "" || wantDigest == digest) {
			return tag
		}
	}
	return ""
}

// imageIdentity normalizes the Docker Hub aliases used by container runtimes.
func imageIdentity(ref string) (repo, digest string) {
	ref = strings.TrimPrefix(ref, "docker-pullable://")
	if imageDigestPattern.MatchString(ref) {
		return "", ref
	}
	repo, digest, _ = strings.Cut(validValue(ref, imageReferencePattern), "@")
	if colon := strings.LastIndex(repo, ":"); colon > strings.LastIndex(repo, "/") {
		repo = repo[:colon]
	}
	first, rest, found := strings.Cut(repo, "/")
	switch {
	case repo == "":
	case !found:
		repo = "docker.io/library/" + repo
	case first == "index.docker.io":
		repo = "docker.io/" + rest
	case !strings.ContainsAny(first, ".:") && first != "localhost":
		repo = "docker.io/" + repo
	}
	if path, ok := strings.CutPrefix(repo, "docker.io/"); ok && !strings.Contains(path, "/") {
		repo = "docker.io/library/" + path
	}
	return repo, digest
}

func sameRunningContainers(reader client.Reader, before, after *corev1.Pod) bool {
	// No node read in a watch predicate, so a pinned Pod's platform child and a foreign
	// digest both read as no version here. Comparing versions alone would drop a change
	// between them; the raw evidence is compared instead, and the reconcile reads the node.
	old, current := runningEvidence(before), runningEvidence(after)
	if maps.Equal(old, current) {
		return true
	}
	name := podMainContainer(reader, after)
	if name == "" {
		return false // Queue the change when the cached owner chain is incomplete.
	}
	beforeTag, beforeRunning := old[name]
	afterTag, afterRunning := current[name]
	return beforeTag == afterTag && beforeRunning == afterRunning
}

// runningEvidence is what the watch predicate compares for each running container:
// the version it reads without a node platform and, for a Pod judged against a pinned
// image index, the ImageID and the index record that verdict turns on. A change of
// running image between a valid platform child and a foreign digest therefore still
// queues a reconcile, even though neither reads as a version without the node.
func runningEvidence(pod *corev1.Pod) map[string]string {
	versions := runningContainers(pod, "")
	index := pod.Annotations[imageIndexAnnotation]
	if index == "" {
		return versions
	}
	for _, c := range pod.Status.ContainerStatuses {
		if v, ok := versions[c.Name]; ok {
			versions[c.Name] = v + "\x00" + c.ImageID + "\x00" + index
		}
	}
	return versions
}

// podMainContainer follows the watch cache's owner chain. A missing or replaced
// owner leaves the predicate unable to rule out a main-container change.
func podMainContainer(reader client.Reader, pod *corev1.Pod) string {
	rsOwner := appsController(pod, "ReplicaSet")
	if rsOwner == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var rs appsv1.ReplicaSet
	if err := reader.Get(ctx, client.ObjectKey{Namespace: pod.Namespace, Name: rsOwner.Name}, &rs); err != nil || rs.UID != rsOwner.UID {
		return ""
	}
	owner := appsController(&rs, "Deployment")
	if owner == nil {
		return ""
	}
	var d appsv1.Deployment
	if err := reader.Get(ctx, client.ObjectKey{Namespace: pod.Namespace, Name: owner.Name}, &d); err != nil || d.UID != owner.UID {
		return ""
	}
	return mainContainerName(&d)
}

const (
	upgradeActive    = "InProgress"
	upgradeSucceeded = "Succeeded"
	upgradeFailed    = "Failed"

	deploymentRevisionAnnotation = "deployment.kubernetes.io/revision"
)

func observedRevision(d *appsv1.Deployment) dc.DeploymentRevision {
	revision, err := strconv.ParseInt(d.Annotations[deploymentRevisionAnnotation], 10, 64)
	if err != nil || revision < 0 {
		revision = 0
	}
	return dc.DeploymentRevision{UID: string(d.UID), Generation: d.Generation, Revision: revision}
}

// observedUpgrade records transitions of participating Deployments. Evaluate an
// active attempt against its original targets before looking for a new attempt.
func observedUpgrade(instance *dc.Instance, workloads []dc.AreaStatus, byName map[string]*appsv1.Deployment, podVersions map[string][]string, missing []string, now time.Time) (*dc.ObservedUpgrade, verdict) {
	record := instance.Status.LastUpgrade.DeepCopy()
	previous := make(map[string]dc.AreaStatus, len(instance.Status.Areas))
	for _, a := range instance.Status.Areas {
		previous[a.Name] = a
	}
	at := metav1.NewTime(now.UTC().Truncate(time.Second))
	active := record != nil && record.Result == upgradeActive
	if active && len(record.Participants) == 0 {
		restoreParticipants(record, workloads, previous)
	}
	if active && observeParticipants(record, byName) {
		record.Result, record.CompletedAt = upgradeFailed, &at
		// Consider replacements before the current generations reach status.areas.
		active = false
	}

	var candidates []dc.UpgradeParticipant
	for _, a := range workloads {
		if a.Deployment == nil || a.DesiredReplicas == 0 {
			continue
		}
		if p := participantFor(record, a.Name); active && p != nil {
			continue
		}
		target := imageTag(a.Image)
		if target == "" {
			continue
		}
		source := upgradeSource(record, previous[a.Name], a, podVersions[a.Name], target)
		if source != "" {
			candidates = append(candidates, dc.UpgradeParticipant{
				Name: a.Name, From: source, To: target, Deployment: *a.Deployment,
			})
		}
	}
	if len(candidates) > 0 {
		if !active {
			record = &dc.ObservedUpgrade{StartedAt: &at, Result: upgradeActive}
		}
		record.Participants = append(record.Participants, candidates...)
		slices.SortFunc(record.Participants, func(a, b dc.UpgradeParticipant) int { return strings.Compare(a.Name, b.Name) })
		record.From, record.To = summarizeParticipants(record.Participants)
	}
	if record == nil {
		return nil, upgradeVerdict("")
	}
	if record.Result == upgradeActive {
		switch {
		case len(candidates) > 0 && observeParticipants(record, byName):
			record.Result, record.CompletedAt = upgradeFailed, &at
		case len(missing) == 0 && upgradeConverged(record, byName, podVersions):
			record.Result, record.CompletedAt = upgradeSucceeded, &at
		}
	}
	return record, upgradeVerdict(record.Result)
}

// restoreParticipants adopts the per-area template recorded by older operators.
// If a target was never observed for an area, there is no revision to adopt.
func restoreParticipants(record *dc.ObservedUpgrade, workloads []dc.AreaStatus, previous map[string]dc.AreaStatus) {
	if validValue(record.From, imageTagPattern) == "" || validValue(record.To, imageTagPattern) == "" {
		return
	}
	for _, a := range workloads {
		if a.Deployment == nil || a.DesiredReplicas == 0 {
			continue
		}
		prior := previous[a.Name]
		if sameVersion(imageTag(prior.Image), record.To) || (prior.Image == "" && sameVersion(imageTag(a.Image), record.To)) {
			record.Participants = append(record.Participants, dc.UpgradeParticipant{
				Name: a.Name, From: record.From, To: record.To, Deployment: *a.Deployment,
			})
		}
	}
}

func participantFor(record *dc.ObservedUpgrade, name string) *dc.UpgradeParticipant {
	if record != nil {
		for i := range record.Participants {
			if record.Participants[i].Name == name {
				return &record.Participants[i]
			}
		}
	}
	return nil
}

func upgradeSource(record *dc.ObservedUpgrade, prior, area dc.AreaStatus, tags []string, target string) string {
	p := participantFor(record, area.Name)
	if p != nil && record.Result == upgradeFailed {
		if sameVersion(p.From, target) {
			return "" // old target Pods can outlive the rollback
		}
		if sameVersion(p.To, target) {
			revision := area.Deployment
			if revision.UID != p.Deployment.UID ||
				(revision.Generation > p.Deployment.Generation && revision.Revision > p.Deployment.Revision) ||
				(prior.Deployment != nil && prior.Deployment.UID == revision.UID &&
					prior.Deployment.Generation < revision.Generation && sameVersion(imageTag(prior.Image), p.From)) {
				return p.From
			}
			return ""
		}
	}
	if prior.Deployment != nil {
		if prior.Deployment.UID == area.Deployment.UID && prior.Deployment.Generation >= area.Deployment.Generation {
			return ""
		}
		if prior.RunningVersion != "" && prior.RunningVersion != dc.VersionMixed && !sameVersion(prior.RunningVersion, target) &&
			!sameVersion(imageTag(prior.Image), target) {
			return prior.RunningVersion
		}
	}
	if sameVersion(imageTag(prior.Image), target) {
		return ""
	}
	// During a supersede, the previous target can still run alongside older Pods.
	if p != nil && record.Result == upgradeFailed && slices.ContainsFunc(tags, func(tag string) bool { return sameVersion(tag, p.To) }) {
		return p.To
	}
	// An operator starting mid-rollout can learn the source from the old Pods.
	source := ""
	for _, tag := range tags {
		if tag == "" || sameVersion(tag, target) {
			continue
		}
		if source != "" && !sameVersion(source, tag) {
			return ""
		}
		source = tag
	}
	return source
}

func summarizeParticipants(participants []dc.UpgradeParticipant) (string, string) {
	from, to := participants[0].From, participants[0].To
	for _, p := range participants[1:] {
		if !sameVersion(from, p.From) {
			from = dc.VersionMixed
		}
		if !sameVersion(to, p.To) {
			to = dc.VersionMixed
		}
	}
	return from, to
}

func observeParticipants(record *dc.ObservedUpgrade, byName map[string]*appsv1.Deployment) bool {
	stopped := false
	for i := range record.Participants {
		p := &record.Participants[i]
		d := byName[p.Name]
		if d == nil {
			continue
		}
		if !sameVersion(imageTag(mainImage(d)), p.To) {
			stopped = true
			continue
		}
		// A revision first seen at its deadline still belongs to this attempt.
		p.Deployment = observedRevision(d)
		stopped = stopped || deploymentStalled(d)
	}
	return stopped
}

func upgradeConverged(record *dc.ObservedUpgrade, byName map[string]*appsv1.Deployment, podVersions map[string][]string) bool {
	if len(record.Participants) == 0 {
		return false
	}
	for _, p := range record.Participants {
		d := byName[p.Name]
		if d == nil || string(d.UID) != p.Deployment.UID {
			return false
		}
		wanted := desiredReplicas(d)
		tags := podVersions[p.Name]
		if !deploymentUpdated(d, wanted) || d.Status.AvailableReplicas != wanted || len(tags) < int(wanted) {
			return false
		}
		if wanted == 0 && len(tags) != 0 {
			return false
		}
		for _, tag := range tags {
			if !sameVersion(tag, p.To) {
				return false
			}
		}
	}
	return true
}

func upgradeVerdict(result string) verdict {
	switch result {
	case upgradeActive:
		return verdict{metav1.ConditionTrue, dc.ReasonUpgradeObserved, "a version upgrade is in progress"}
	case upgradeSucceeded:
		return verdict{metav1.ConditionFalse, dc.ReasonUpgradeSucceeded, "the last observed upgrade completed"}
	case upgradeFailed:
		return verdict{metav1.ConditionFalse, dc.ReasonUpgradeFailed, "the last observed upgrade failed"}
	default:
		return verdict{metav1.ConditionFalse, dc.ReasonNoUpgradeObserved, "no version upgrade has been observed"}
	}
}

func progressingVerdict(rollout, upgrading verdict) verdict {
	switch {
	case rollout.Reason == dc.ReasonProgressDeadlineExceeded:
		return verdict{metav1.ConditionFalse, rollout.Reason, rollout.Message}
	case rollout.Reason == dc.ReasonRolloutInProgress:
		return verdict{metav1.ConditionTrue, rollout.Reason, rollout.Message}
	case upgrading.Status == metav1.ConditionTrue:
		return verdict{metav1.ConditionTrue, dc.ReasonRolloutInProgress, upgrading.Message}
	default:
		return verdict{metav1.ConditionFalse, dc.ReasonRolloutIdle, "no workload rollout is progressing"}
	}
}

func degradedVerdict(available, rollout, cert verdict, missing []string) verdict {
	switch {
	case rollout.Reason == dc.ReasonProgressDeadlineExceeded:
		return verdict{metav1.ConditionTrue, rollout.Reason, rollout.Message}
	case len(missing) > 0:
		return verdict{metav1.ConditionTrue, dc.ReasonAreaMissing, fmt.Sprintf("enabled areas without a Deployment: %s", named(missing))}
	case available.Status == metav1.ConditionFalse:
		return verdict{metav1.ConditionTrue, available.Reason, available.Message}
	case cert.Status == metav1.ConditionFalse:
		return verdict{metav1.ConditionTrue, cert.Reason, cert.Message}
	default:
		return verdict{metav1.ConditionFalse, dc.ReasonNoDegradationObserved, "no workload or broker certificate degradation observed"}
	}
}

// nodePlatforms reads each node's os/arch once per pass. A node that cannot be read
// answers "", which counts no platform child on it: the rollout waits, it does not pass.
// Nodes are not watched, so a node's recovery sends no event: unread records that a
// scheduled node could not be read this pass, and the caller schedules its own next look.
type nodePlatforms struct {
	ctx    context.Context
	reader client.Reader
	seen   map[string]string
	unread bool
}

func newNodePlatforms(ctx context.Context, reader client.Reader) *nodePlatforms {
	return &nodePlatforms{ctx: ctx, reader: reader, seen: map[string]string{}}
}

func (n *nodePlatforms) of(name string) string {
	if name == "" {
		return ""
	}
	if platform, ok := n.seen[name]; ok {
		return platform
	}
	var node corev1.Node
	platform := ""
	if err := n.reader.Get(n.ctx, client.ObjectKey{Name: name}, &node); err == nil {
		info := node.Status.NodeInfo
		if info.OperatingSystem != "" && info.Architecture != "" {
			platform = info.OperatingSystem + "/" + info.Architecture
		}
	}
	if platform == "" {
		n.unread = true
	}
	n.seen[name] = platform
	return platform
}
