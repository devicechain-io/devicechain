// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	dc "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

var (
	areaNamePattern       = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	imageTagPattern       = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
	imageReferencePattern = regexp.MustCompile(`^[a-z0-9]+(?:[._-]+[a-z0-9]+)*(?::[0-9]+)?(?:/[a-z0-9]+(?:[._-]+[a-z0-9]+)*)*(?::[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127})?(?:@sha256:[a-f0-9]{64}|@sha512:[a-f0-9]{128})?$`)
	credentialTextPattern = regexp.MustCompile(`(?i)(password|passwd|secret|token|bearer|root[._-]?key|private[._-]?key|[a-z0-9_-]{32})`)
)

// safeStatusValue validates the shape of a public identifier and drops values
// resembling credentials, including unpadded root keys. A validated image digest
// is content addressing and is excluded from the opaque string check.
func safeStatusValue(value string, shape *regexp.Regexp) string {
	if !shape.MatchString(value) || credentialTextPattern.MatchString(strings.SplitN(value, "@", 2)[0]) {
		return ""
	}
	return value
}

// observedPodVersions follows controller references by UID to the Deployments
// we observed. A label alone cannot make a stray Pod count toward a rollout.
// Only a running main container supplies a tag. Deployment availability remains
// the source of readiness across startup and minReadySeconds.
func observedPodVersions(deployments []appsv1.Deployment, sets []appsv1.ReplicaSet, pods []corev1.Pod) map[string][]string {
	areas := make(map[types.UID]string, len(deployments))
	for i := range deployments {
		d := &deployments[i]
		if d.UID != "" {
			areas[d.UID] = d.Labels[areaLabel]
		}
	}
	owners := make(map[types.UID]string, len(sets))
	for i := range sets {
		rs := &sets[i]
		if owner := metav1.GetControllerOf(rs); owner != nil && owner.Kind == "Deployment" && owner.APIVersion == appsv1.SchemeGroupVersion.String() {
			owners[rs.UID] = areas[owner.UID]
		}
	}
	versions := make(map[string][]string, len(areas))
	for i := range pods {
		pod := &pods[i]
		owner := metav1.GetControllerOf(pod)
		if owner == nil || owner.Kind != "ReplicaSet" || owner.APIVersion != appsv1.SchemeGroupVersion.String() ||
			pod.Status.Phase != corev1.PodRunning || len(pod.Spec.Containers) == 0 {
			continue
		}
		area := owners[owner.UID]
		if area == "" {
			continue
		}
		for _, container := range pod.Status.ContainerStatuses {
			if container.Name == pod.Spec.Containers[0].Name && container.State.Running != nil {
				tag := imageTag(safeStatusValue(container.Image, imageReferencePattern))
				versions[area] = append(versions[area], tag)
				break
			}
		}
	}
	return versions
}

const (
	upgradeActive    = "InProgress"
	upgradeSucceeded = "Succeeded"
	upgradeFailed    = "Failed"
)

// observedUpgrade needs a rendered target and evidence of a different running
// version. Previous pod-based status also covers rollouts completed between reads.
func observedUpgrade(instance *dc.Instance, version *dc.ObservedVersion, workloads []dc.AreaStatus, rollout verdict, now time.Time) (*dc.ObservedUpgrade, verdict) {
	record := instance.Status.LastUpgrade.DeepCopy()
	if record != nil && (safeStatusValue(record.From, imageTagPattern) == "" || safeStatusValue(record.To, imageTagPattern) == "") {
		record = nil
	}

	target, uniform := renderedUpgradeTarget(workloads, version.Requested)
	at := metav1.NewTime(now.UTC().Truncate(time.Second))
	if target != "" && (record == nil || !sameVersion(record.To, target)) {
		if from := previousRunningVersion(instance.Status.Version, version, target, uniform); from != "" {
			record = &dc.ObservedUpgrade{From: from, To: target, StartedAt: &at, Result: upgradeActive}
		}
	}
	if record == nil {
		return nil, verdict{metav1.ConditionFalse, dc.ReasonNoUpgradeObserved, "no version upgrade has been observed"}
	}
	if record.Result == upgradeActive {
		switch {
		case sameVersion(record.To, version.Running) &&
			(rollout.Status == metav1.ConditionTrue || rollout.Reason == dc.ReasonVersionMismatch):
			record.Result, record.CompletedAt = upgradeSucceeded, &at
		case rollout.Reason == dc.ReasonProgressDeadlineExceeded ||
			(uniform && sameVersion(record.From, target) && sameVersion(record.From, version.Running)):
			record.Result, record.CompletedAt = upgradeFailed, &at
		}
	}
	switch record.Result {
	case upgradeActive:
		return record, verdict{metav1.ConditionTrue, dc.ReasonUpgradeObserved, "a version upgrade is in progress"}
	case upgradeSucceeded:
		return record, verdict{metav1.ConditionFalse, dc.ReasonUpgradeSucceeded, "the last observed upgrade completed"}
	case upgradeFailed:
		return record, verdict{metav1.ConditionFalse, dc.ReasonUpgradeFailed, "the last observed upgrade failed"}
	default:
		return nil, verdict{metav1.ConditionFalse, dc.ReasonNoUpgradeObserved, "no version upgrade has been observed"}
	}
}

// A uniform rendered change can be observed even if the Instance declaration
// has yet to catch up. With mixed templates, the requested tag can identify the
// target, but a previous uniform running version is needed to establish a change.
func renderedUpgradeTarget(workloads []dc.AreaStatus, requested string) (string, bool) {
	first := ""
	uniform, requestedRendered := true, false
	for _, area := range workloads {
		if area.DesiredReplicas == 0 {
			continue
		}
		tag := imageTag(area.Image)
		requestedRendered = requestedRendered || (tag != "" && sameVersion(tag, requested))
		if first == "" {
			first = tag
		}
		uniform = uniform && tag != "" && sameVersion(first, tag)
	}
	if uniform && first != "" {
		return first, true
	}
	if requestedRendered {
		return requested, false
	}
	return "", false
}

func previousRunningVersion(previous, current *dc.ObservedVersion, target string, uniform bool) string {
	if previous != nil && len(previous.RunningVersions) > 0 && previous.Running != dc.VersionMixed {
		tag := safeStatusValue(previous.Running, imageTagPattern)
		if tag != "" && !sameVersion(tag, target) {
			return tag
		}
		if tag != "" {
			return ""
		}
	}
	if !uniform {
		return ""
	}
	from := ""
	for _, tag := range current.RunningVersions {
		if sameVersion(tag, target) {
			continue
		}
		if from != "" && !sameVersion(from, tag) {
			return ""
		}
		from = tag
	}
	return from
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
