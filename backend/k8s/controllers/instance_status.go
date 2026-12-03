// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
)

// The labels the chart stamps on every functional-area Deployment
// (devicechain.areaLabels): the instance id, and the area the Deployment serves.
const (
	areaLabel     = "devicechain.io/functional-area"
	instanceLabel = corev1beta1.InstanceNamespaceLabel

	// maxNamed bounds how many areas a condition message names, so a message stays
	// short on an instance with every area down.
	maxNamed = 5

	// certWarnWindow is how close to expiry the broker's certificate is reported as
	// expiring soon. It equals what dcctl upgrade renews inside (natsLeafRenewBefore) and
	// the chart's BrokerCertificateExpiringSoon alert uses the same 30 days, but the two
	// are not simultaneous: the alert holds for an hour and reads the certificate the
	// broker is serving, this reads the date dcctl published.
	certWarnWindow = 30 * 24 * time.Hour

	// certRecheck bounds how long the operator goes without looking at a published
	// expiry again. The boundaries are scheduled exactly (see certificateVerdict); this
	// is the backstop, so a missed timer or a stepped clock is corrected within the hour.
	certRecheck = time.Hour
)

// instanceForWorkload requires the instance label and namespace to agree.
func instanceForWorkload(obj client.Object) string {
	id := obj.GetLabels()[instanceLabel]
	if id == "" || validValue(obj.GetLabels()[areaLabel], areaNamePattern) == "" ||
		obj.GetNamespace() != corev1beta1.InstanceNamespace(id) {
		return ""
	}
	return id
}

// computeStatus derives the whole observed status from the instance and the
// Deployments found for it. It is a pure function of its arguments: no clock is
// read here (SetStatusCondition stamps transition times only when a condition's
// status actually changes), so the same inputs always give the same status and
// the reconciler can skip the write when nothing moved.
//
// now is a parameter for the same reason: time passing is an input like any other, and
// it is what flips BrokerCertificateValid with no event to announce it.
func computeStatus(instance *corev1beta1.Instance, deployments []appsv1.Deployment, podVersions map[string][]string, now time.Time) corev1beta1.InstanceStatus {
	catalog, _ := functionalarea.ResolveEnabled(string(functionalarea.ProfileFull), nil)
	profile, profileErr := functionalarea.ResolveEnabled(instance.Spec.Profile, nil)
	enabled := make(map[functionalarea.FunctionalArea]bool, len(profile)+len(instance.Spec.ExtraFunctionalAreas))
	for _, area := range profile {
		enabled[area] = true
	}
	for _, area := range instance.Spec.ExtraFunctionalAreas {
		enabled[functionalarea.FunctionalArea(strings.TrimSpace(area))] = true
	}

	areas := make([]corev1beta1.AreaStatus, 0, len(catalog))
	workloads := make([]corev1beta1.AreaStatus, 0, len(deployments))
	byName := make(map[string]*appsv1.Deployment, len(deployments))
	for i := range deployments {
		d := &deployments[i]
		name := validValue(d.Labels[areaLabel], areaNamePattern)
		if name == "" || byName[name] != nil {
			continue
		}
		byName[name] = d
		desired := desiredReplicas(d)
		present, ready := true, desired > 0 && d.Status.ReadyReplicas >= desired
		row := corev1beta1.AreaStatus{
			Name:              name,
			Present:           &present,
			Ready:             &ready,
			DesiredReplicas:   desired,
			ReadyReplicas:     d.Status.ReadyReplicas,
			AvailableReplicas: d.Status.AvailableReplicas,
			UpdatedReplicas:   d.Status.UpdatedReplicas,
			Image:             mainImage(d),
		}
		if area := functionalarea.FunctionalArea(name); functionalarea.Known(area) {
			if profileErr == nil || enabled[area] {
				isEnabled := enabled[area]
				row.Enabled = &isEnabled
			}
			if d.UID != "" {
				revision := observedRevision(d)
				row.Deployment = &revision
			}
			row.RunningVersion, _ = runningVersion([]corev1beta1.AreaStatus{row}, podVersions)
			areas = append(areas, row)
		}
		workloads = append(workloads, row)
	}
	var missing []string
	for _, area := range catalog {
		name := string(area)
		if byName[name] != nil {
			continue
		}
		isEnabled, absent := enabled[area], false
		row := corev1beta1.AreaStatus{Name: name, Present: &absent, Ready: &absent}
		if profileErr == nil || isEnabled {
			row.Enabled = &isEnabled
		}
		if isEnabled {
			missing = append(missing, name)
		}
		areas = append(areas, row)
	}
	sort.Strings(missing)
	sort.Slice(areas, func(i, j int) bool { return areas[i].Name < areas[j].Name })
	sort.Slice(workloads, func(i, j int) bool { return workloads[i].Name < workloads[j].Name })

	running, versions := runningVersion(workloads, podVersions)
	requested := validValue(instance.Spec.ImageVersion, imageTagPattern)
	status := corev1beta1.InstanceStatus{
		ObservedGeneration: instance.Generation,
		// Conditions start from what is already recorded so that SetStatusCondition keeps
		// lastTransitionTime when a condition's STATUS has not moved.
		Conditions: append([]metav1.Condition(nil), instance.Status.Conditions...),
		Areas:      areas,
		Version:    &corev1beta1.ObservedVersion{Requested: requested, Running: running, RunningVersions: versions},
	}

	available := workloadsAvailable(workloads, missing)
	rollout := rolloutComplete(instance.Spec.ImageVersion, running, versions, workloads, byName, podVersions, missing)
	cert, _ := certificateVerdict(instance, now)
	ready := summarize(available, rollout, cert)
	// Never folded into ready: see ConditionAlertsRouted.
	alerts := alertRoutingVerdict(instance)
	upgrade, upgrading := observedUpgrade(instance, workloads, byName, podVersions, missing, now)
	status.LastUpgrade = upgrade
	progress := progressingVerdict(rollout, upgrading)
	degraded := degradedVerdict(available, rollout, cert, missing)

	for _, c := range []metav1.Condition{
		{Type: corev1beta1.ConditionReady, Status: ready.Status, Reason: ready.Reason, Message: ready.Message},
		{Type: corev1beta1.ConditionWorkloadsAvailable, Status: available.Status, Reason: available.Reason, Message: available.Message},
		{Type: corev1beta1.ConditionRolloutComplete, Status: rollout.Status, Reason: rollout.Reason, Message: rollout.Message},
		{Type: corev1beta1.ConditionBrokerCertificateValid, Status: cert.Status, Reason: cert.Reason, Message: cert.Message},
		{Type: corev1beta1.ConditionAlertsRouted, Status: alerts.Status, Reason: alerts.Reason, Message: alerts.Message},
		{Type: corev1beta1.ConditionProgressing, Status: progress.Status, Reason: progress.Reason, Message: progress.Message},
		{Type: corev1beta1.ConditionDegraded, Status: degraded.Status, Reason: degraded.Reason, Message: degraded.Message},
		{Type: corev1beta1.ConditionUpgradeInProgress, Status: upgrading.Status, Reason: upgrading.Reason, Message: upgrading.Message},
	} {
		c.ObservedGeneration = instance.Generation
		c.LastTransitionTime = metav1.NewTime(now.UTC().Truncate(time.Second))
		meta.SetStatusCondition(&status.Conditions, c)
	}
	return status
}

func desiredReplicas(d *appsv1.Deployment) int32 {
	if d.Spec.Replicas == nil {
		return 1 // the API server's default
	}
	return *d.Spec.Replicas
}

func mainImage(d *appsv1.Deployment) string {
	name := mainContainerName(d)
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Name == name {
			return validValue(c.Image, imageReferencePattern)
		}
	}
	return ""
}

// imageTag extracts the tag from an image reference, or "" for one that has none
// (untagged, or pinned by digest alone, which names no version).
func imageTag(image string) string {
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i] // a tag beside a digest is still the tag; digest alone leaves ""
	}
	slash := strings.LastIndex(image, "/")
	colon := strings.LastIndex(image, ":")
	if colon < 0 || colon < slash {
		return ""
	}
	return validValue(image[colon+1:], imageTagPattern)
}

// runningVersion is the single tag every area wanting pods runs, VersionMixed when
// they differ, and "" when it cannot be derived. Areas scaled to zero run nothing
// and say nothing about the version.
func runningVersion(areas []corev1beta1.AreaStatus, podVersions map[string][]string) (string, []string) {
	var tags []string
	unknown := false
	for _, a := range areas {
		if a.DesiredReplicas == 0 {
			continue
		}
		observed := podVersions[a.Name]
		if len(observed) == 0 || slices.Contains(observed, "") {
			unknown = true
		}
		for _, tag := range observed {
			if tag != "" {
				tags = append(tags, tag)
			}
		}
	}
	slices.Sort(tags)
	tags = slices.Compact(tags)
	if len(tags) > 1 {
		return corev1beta1.VersionMixed, tags
	}
	if unknown || len(tags) == 0 {
		return "", tags
	}
	return tags[0], tags
}

// differing names the areas whose tag differs from the requested one. Only
// catalogued release identifiers can be included verbatim in condition messages.
func differing(requested string, areas []corev1beta1.AreaStatus, podVersions map[string][]string) string {
	var out []string
	for _, a := range areas {
		if a.DesiredReplicas == 0 {
			continue
		}
		var tags []string
		custom := false
		for _, tag := range podVersions[a.Name] {
			if tag != "" && !sameVersion(requested, tag) {
				if publicReleaseTag(tag) {
					tags = append(tags, tag)
				} else {
					custom = true
				}
			}
		}
		slices.Sort(tags)
		tags = slices.Compact(tags)
		if custom {
			out = append(out, publicArea(a.Name)+" runs a different image tag")
		} else if len(tags) > 0 {
			out = append(out, fmt.Sprintf("%s runs %q", publicArea(a.Name), named(tags)))
		}
	}
	if len(out) == 0 {
		return "the workloads run a different image tag"
	}
	return named(out)
}

func named(names []string) string {
	if len(names) > maxNamed {
		return strings.Join(names[:maxNamed], ", ") + fmt.Sprintf(" and %d more", len(names)-maxNamed)
	}
	return strings.Join(names, ", ")
}

type verdict struct {
	Status  metav1.ConditionStatus
	Reason  string
	Message string
}

func noWorkloads() verdict {
	return verdict{metav1.ConditionFalse, corev1beta1.ReasonNoWorkloads,
		"no functional-area Deployments found in the instance namespace: they have not been rendered yet, or were removed"}
}

func missingAreas(missing []string) verdict {
	return verdict{metav1.ConditionFalse, corev1beta1.ReasonAreaMissing,
		fmt.Sprintf("enabled areas without a Deployment: %s", named(missing))}
}

// workloadsAvailable is True when all enabled areas exist and every area that
// wants pods has all of them available. An entirely scaled-down instance serves nothing.
func workloadsAvailable(areas []corev1beta1.AreaStatus, missing []string) verdict {
	if len(areas) == 0 {
		return noWorkloads()
	}
	var none, short []string
	wanting := 0
	for _, a := range areas {
		if a.DesiredReplicas == 0 {
			continue
		}
		wanting++
		avail := a.AvailableReplicas
		switch {
		case avail == 0:
			none = append(none, publicArea(a.Name))
		case avail < a.DesiredReplicas:
			short = append(short, fmt.Sprintf("%s (%d/%d)", publicArea(a.Name), avail, a.DesiredReplicas))
		}
	}
	switch {
	case len(missing) > 0:
		return missingAreas(missing)
	case wanting == 0:
		return verdict{metav1.ConditionFalse, corev1beta1.ReasonNoWorkloads,
			"every functional area is scaled to zero replicas"}
	case len(none) > 0:
		return verdict{metav1.ConditionFalse, corev1beta1.ReasonAreaUnavailable,
			fmt.Sprintf("no pod available for: %s", named(none))}
	case len(short) > 0:
		return verdict{metav1.ConditionFalse, corev1beta1.ReasonAreaDegraded,
			fmt.Sprintf("fewer pods available than wanted: %s", named(short))}
	}
	return verdict{metav1.ConditionTrue, corev1beta1.ReasonAllAreasAvailable,
		fmt.Sprintf("%d areas have every wanted pod available", wanting)}
}

func deploymentUpdated(d *appsv1.Deployment, wanted int32) bool {
	return d.Status.ObservedGeneration >= d.Generation &&
		d.Status.UpdatedReplicas == wanted && d.Status.Replicas == wanted
}

func deploymentStalled(d *appsv1.Deployment) bool {
	return d.Status.ObservedGeneration >= d.Generation && slices.ContainsFunc(d.Status.Conditions, func(c appsv1.DeploymentCondition) bool {
		return c.Type == appsv1.DeploymentProgressing && c.Status == corev1.ConditionFalse
	})
}

func deploymentPreviouslyCompleted(d *appsv1.Deployment) bool {
	return d.Status.ObservedGeneration >= d.Generation && slices.ContainsFunc(d.Status.Conditions, func(c appsv1.DeploymentCondition) bool {
		return c.Type == appsv1.DeploymentProgressing && c.Status == corev1.ConditionTrue && c.Reason == "NewReplicaSetAvailable"
	})
}

// rolloutComplete: True when every Deployment has been observed at its current
// generation and holds exactly its wanted replicas, all updated, and the running
// version is the requested one.
//
// 🔴 IT IS NOT "available >= desired". During a rolling update old pods count as
// available, so that test reads true with the new template not yet running. The
// test is generation observed AND updated == desired AND total == updated.
func rolloutComplete(requested, running string, runningTags []string, areas []corev1beta1.AreaStatus, byName map[string]*appsv1.Deployment, podVersions map[string][]string, missing []string) verdict {
	if len(areas) == 0 {
		return noWorkloads()
	}
	var stalled, pending, unavailable []string
	for _, a := range areas {
		d := byName[a.Name]
		name := publicArea(a.Name)
		switch {
		case deploymentStalled(d):
			stalled = append(stalled, name)
		case deploymentUpdated(d, a.DesiredReplicas) && a.AvailableReplicas == a.DesiredReplicas:
		case deploymentPreviouslyCompleted(d):
			unavailable = append(unavailable, name)
		default:
			pending = append(pending, name)
		}
	}
	switch {
	case len(stalled) > 0:
		return verdict{metav1.ConditionFalse, corev1beta1.ReasonProgressDeadlineExceeded,
			fmt.Sprintf("rollout has stopped progressing for: %s", named(stalled))}
	case len(pending) > 0:
		return verdict{metav1.ConditionFalse, corev1beta1.ReasonRolloutInProgress,
			fmt.Sprintf("not yet converged on the current template: %s", named(pending))}
	case len(missing) > 0:
		return missingAreas(missing)
	case len(unavailable) > 0:
		return verdict{metav1.ConditionFalse, corev1beta1.ReasonAreaUnavailable,
			fmt.Sprintf("availability fell after rollout for: %s", named(unavailable))}
	case running == "":
		return verdict{metav1.ConditionUnknown, corev1beta1.ReasonVersionUnknown,
			"the running version cannot be derived from the workloads' images"}
	case requested != "" && (len(runningTags) != 1 || !sameVersion(requested, runningTags[0])):
		request := "the requested image tag"
		if publicReleaseTag(requested) {
			request = fmt.Sprintf("the requested version %q", requested)
		}
		return verdict{metav1.ConditionFalse, corev1beta1.ReasonVersionMismatch,
			fmt.Sprintf("%s differs from the running version: %s", request, differing(requested, areas, podVersions))}
	}
	message := "all areas converged on their current image tags"
	if publicReleaseTag(running) {
		message = fmt.Sprintf("all areas converged on %s", running)
	}
	return verdict{metav1.ConditionTrue, corev1beta1.ReasonRolloutComplete, message}
}

// sameVersion tolerates a leading "v" on release identifiers.
func sameVersion(a, b string) bool {
	return a == b || (releaseTagPattern.MatchString(a) && releaseTagPattern.MatchString(b) &&
		strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v"))
}

// certificateVerdict reads the expiry dcctl published for the broker's certificate and
// its authority and says what it means at now, plus when that answer next changes
// (zero when nothing is published, so nothing needs a timer).
//
// 🔴 THE EXPIRY IS READ FROM AN ANNOTATION BECAUSE THE OPERATOR HAS NO ACCESS TO
// SECRETS, and a date is not a secret. What the operator contributes is the comparison
// with ITS clock, which is why this is evaluated on a timer rather than on events: no
// object changes when a certificate crosses a boundary.
//
// Unknown is returned for "nothing published" and for "published but unreadable", never
// a plausible Valid: an instance last touched by an older dcctl must not read as
// verified. When both leaf and authority are published the worse of the two is reported.
func certificateVerdict(instance *corev1beta1.Instance, now time.Time) (verdict, time.Duration) {
	// leaf is re-issued by dcctl upgrade; the authority never is, so the remedy differs.
	type subject struct {
		what, annotation, remedy string
	}
	subjects := []subject{
		{"broker certificate", corev1beta1.AnnotationBrokerCertificateNotAfter,
			"run dcctl upgrade to renew it (an instance that does not keep its authority cannot be renewed in place and has to be rebuilt)"},
		{"broker certificate authority", corev1beta1.AnnotationBrokerCANotAfter,
			"renewal never re-issues the authority, so the instance has to be rebuilt"},
	}
	var (
		expired, soon, unreadable []string
		next                      time.Duration
		published                 int
		earliest                  time.Time
	)
	schedule := func(d time.Duration) {
		if d > 0 && (next == 0 || d < next) {
			next = d
		}
	}
	// Both subjects are judged before anything is returned, so a definite False on one
	// is never hidden by an unreadable value on the other.
	for _, sub := range subjects {
		raw, ok := instance.Annotations[sub.annotation]
		if !ok {
			continue
		}
		notAfter, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			unreadable = append(unreadable, fmt.Sprintf("annotation %s must be an RFC 3339 time. Run dcctl upgrade to publish it again",
				sub.annotation))
			continue
		}
		published++
		notAfter = notAfter.UTC()
		if earliest.IsZero() || notAfter.Before(earliest) {
			earliest = notAfter
		}
		switch remaining := notAfter.Sub(now); {
		case remaining <= 0:
			expired = append(expired, fmt.Sprintf("the %s expired at %s: %s", sub.what, notAfter.Format(time.RFC3339), sub.remedy))
		case remaining <= certWarnWindow:
			soon = append(soon, fmt.Sprintf("the %s expires at %s: %s", sub.what, notAfter.Format(time.RFC3339), sub.remedy))
			schedule(remaining + time.Second)
		default:
			schedule(remaining - certWarnWindow + time.Second)
		}
	}
	switch {
	case len(expired) > 0:
		return verdict{metav1.ConditionFalse, corev1beta1.ReasonCertificateExpired,
			"the broker refuses TLS connections until this is fixed; " + strings.Join(expired, "; ")}, certRecheck
	case len(soon) > 0:
		return verdict{metav1.ConditionTrue, corev1beta1.ReasonCertificateExpiringSoon,
			strings.Join(soon, "; ")}, capRecheck(next)
	case len(unreadable) > 0:
		return verdict{metav1.ConditionUnknown, corev1beta1.ReasonCertificateUnreadable,
			strings.Join(unreadable, "; ")}, capRecheck(next)
	case published == 0:
		return verdict{metav1.ConditionUnknown, corev1beta1.ReasonCertificateNotPublished,
			"no broker certificate expiry has been published for this instance; dcctl upgrade publishes it"}, 0
	}
	return verdict{metav1.ConditionTrue, corev1beta1.ReasonCertificateValid,
		fmt.Sprintf("the broker certificate is valid until %s", earliest.Format(time.RFC3339))}, capRecheck(next)
}

// capRecheck is d bounded by certRecheck: a published expiry is looked at again within
// the bound whatever the next boundary is.
func capRecheck(d time.Duration) time.Duration {
	if d <= 0 || d > certRecheck {
		return certRecheck
	}
	return d
}

// summarize folds the conditions into Ready: True only when workloads are available
// and the rollout is complete, else the first one that is not, with its reason. The
// certificate counts only when it is definitely False (expired): expiring soon and
// unknown do not make an otherwise serving instance unready.
func summarize(available, rollout, cert verdict) verdict {
	for _, v := range []verdict{available, rollout} {
		if v.Status != metav1.ConditionTrue {
			return v
		}
	}
	if cert.Status == metav1.ConditionFalse {
		return cert
	}
	return verdict{metav1.ConditionTrue, corev1beta1.ReasonReady,
		"every area is available and the rollout is complete"}
}

// CacheOptions restricts the workload informers to instance-labelled objects.
func CacheOptions() cache.Options {
	return cache.Options{ByObject: map[client.Object]cache.ByObject{
		&appsv1.Deployment{}: {Label: InstanceDeploymentSelector()},
		&appsv1.ReplicaSet{}: {Label: InstanceDeploymentSelector()},
		&corev1.Pod{}:        {Label: InstanceDeploymentSelector()},
	}}
}

// InstanceDeploymentSelector selects the Deployments the operator cares about:
// those carrying the instance label. The manager's cache is restricted to it so
// the operator does not hold every Deployment in the cluster in memory.
func InstanceDeploymentSelector() labels.Selector {
	req, err := labels.NewRequirement(instanceLabel, selection.Exists, nil)
	if err != nil {
		panic(err) // a constant key and operator: cannot fail
	}
	return labels.NewSelector().Add(*req)
}
