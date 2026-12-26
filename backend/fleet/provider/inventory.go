// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package provider serves the observe-only Preview fleet Instance API.
package provider

import (
	"errors"
	"net/url"
	"time"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	ErrNotFound     = errors.New("instance or cluster not found")
	ErrStaleBinding = errors.New("instance or enrollment observation is stale")
)

type Binding struct {
	ClusterID     string `json:"clusterId"`
	EnrollmentUID string `json:"enrollmentUid"`
	InstanceName  string `json:"instanceName"`
	InstanceUID   string `json:"instanceUid"`
}

type InventoryRecord struct {
	ID, Project, ClusterProject      string
	Binding                          Binding
	CurrentEnrollmentUID             string
	EnrollmentVerified, Connected    bool
	Adopted, PendingLaunch, Deleting bool
	Generation                       int64
	ObservedAt                       time.Time
	Spec                             dcv1.InstanceSpec
	Status                           dcv1.InstanceStatus
	// Populated only by the requester's joined read.
	managementDigest, approvalID string
	unfinished                   bool // see unfinishedRun
}

type Instance struct {
	ID                    string                 `json:"id"`
	Binding               Binding                `json:"binding"`
	Mode                  string                 `json:"mode"`
	DesiredGeneration     int64                  `json:"desiredGeneration"`
	Ready                 metav1.ConditionStatus `json:"ready"`
	Stale                 bool                   `json:"stale"`
	Connected             bool                   `json:"connected"`
	Spec                  *dcv1.InstanceSpec     `json:"spec,omitempty"`
	Status                *dcv1.InstanceStatus   `json:"status,omitempty"`
	ObservedAt            *time.Time             `json:"observedAt,omitempty"`
	ObservationAgeSeconds *int64                 `json:"observationAgeSeconds,omitempty"`
}

func (r InventoryRecord) belongsTo(project string) bool {
	return project != "" && r.Project == project && r.ClusterProject == project
}

func (r InventoryRecord) current(now time.Time, maxAge time.Duration) bool {
	return r.Connected && r.EnrollmentVerified && r.CurrentEnrollmentUID != "" &&
		r.Binding.EnrollmentUID == r.CurrentEnrollmentUID && !r.ObservedAt.IsZero() &&
		!r.ObservedAt.After(now) && now.Sub(r.ObservedAt) <= maxAge
}

func inventoryFor(project string, record InventoryRecord, now time.Time, maxAge time.Duration) (Instance, error) {
	if !record.belongsTo(project) {
		return Instance{}, ErrNotFound
	}
	out := Instance{
		ID: record.ID, Binding: record.Binding, Mode: "discovered",
		DesiredGeneration: record.Generation, Ready: metav1.ConditionUnknown,
		Connected: record.Connected, Stale: record.Deleting || !record.current(now, maxAge),
	}
	if record.PendingLaunch {
		out.Mode = "pendingLaunch"
		return out, nil
	}
	if record.Adopted {
		out.Mode = "observeOnly"
	}
	if !record.ObservedAt.IsZero() {
		observedAt := record.ObservedAt.UTC()
		age := int64(max(0, now.Sub(observedAt)) / time.Second)
		out.ObservedAt = &observedAt
		out.ObservationAgeSeconds = &age
		out.Spec = publicSpec(record.Spec)
		out.Status = record.Status.DeepCopy()
	}
	if !out.Stale {
		out.Ready = currentReady(record.Status, record.Generation)
	}
	return out, nil
}

func publicSpec(spec dcv1.InstanceSpec) *dcv1.InstanceSpec {
	out := spec.DeepCopy()
	if out.ObjectStore != nil && out.ObjectStore.S3 != nil && out.ObjectStore.S3.Endpoint != "" {
		s3 := out.ObjectStore.S3
		endpoint, err := url.Parse(s3.Endpoint)
		if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Hostname() == "" ||
			endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
			s3.Endpoint = ""
		}
	}
	return out
}

func currentReady(status dcv1.InstanceStatus, generation int64) metav1.ConditionStatus {
	if generation <= 0 || status.ObservedGeneration != generation {
		return metav1.ConditionUnknown
	}
	ready := meta.FindStatusCondition(status.Conditions, dcv1.ConditionReady)
	if ready == nil || ready.ObservedGeneration != generation {
		return metav1.ConditionUnknown
	}
	switch ready.Status {
	case metav1.ConditionTrue:
		if ready.Reason == dcv1.ReasonReady {
			return metav1.ConditionTrue
		}
	case metav1.ConditionFalse:
		switch ready.Reason {
		case dcv1.ReasonNoWorkloads, dcv1.ReasonAreaMissing, dcv1.ReasonAreaUnavailable,
			dcv1.ReasonAreaDegraded, dcv1.ReasonRolloutInProgress, dcv1.ReasonProgressDeadlineExceeded,
			dcv1.ReasonVersionMismatch, dcv1.ReasonCertificateExpired:
			return metav1.ConditionFalse
		}
	}
	return metav1.ConditionUnknown
}

func checkAdoption(project string, requested Binding, record InventoryRecord, now time.Time, maxAge time.Duration) error {
	if !record.belongsTo(project) {
		return ErrNotFound
	}
	if requested != record.Binding || !record.current(now, maxAge) || record.PendingLaunch ||
		record.Deleting || record.Generation <= 0 {
		return ErrStaleBinding
	}
	return nil
}
