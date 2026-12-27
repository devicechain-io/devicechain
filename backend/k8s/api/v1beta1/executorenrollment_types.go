// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package v1beta1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// ExecutorProtocolVersion is the executor protocol this build's executor speaks and its dcctl
// enrolls at. 2 added the release allowlist (spec.approvedReleases here, spec.release on an
// InstanceOperation) and the Bootstrap block (spec.bootstrap and spec.bootstrapDigest on an
// InstanceOperation, status.inputDigest beside its verdict).
const ExecutorProtocolVersion int32 = 2

// ApprovedRelease is one DeviceChain release the enrollment's owner approved for the executor to
// deploy: the release, the digest of its Helm chart and the digest of every image it published,
// as the release manifest a released dcctl carries names them (dcctl executor releases allow).
// The executor refuses a Bootstrap or Upgrade whose release is not approved here
// (ReleaseNotAllowed), and deploys by these digests, never by tag.
type ApprovedRelease struct {
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`
	Release string `json:"release"`
	// +kubebuilder:validation:MaxLength=71
	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	ChartDigest string `json:"chartDigest"`
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +listType=map
	// +listMapKey=name
	Images []ApprovedImage `json:"images"`
}

// ApprovedImage is one image of an approved release, by the name the release published it under.
type ApprovedImage struct {
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
	// +kubebuilder:validation:MaxLength=71
	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	Digest string `json:"digest"`
}

// The lease a runner (dcctl executor run) holds in the executor's namespace while it is ready to
// execute accepted requests, and the annotation that names the DeviceChain release it deploys.
const (
	ExecutorRunnerLease             = "dc-executor-runner"
	ExecutorRunnerReleaseAnnotation = "core.devicechain.io/runner-release"
)

// ManagedInstance is the owner's approval that a provider may change one instance: the instance by
// name and UID, and the digest of the adoption plan it was approved under (dcctl executor manage).
// A request for an instance that is not listed is refused (NotManaged). The requester role cannot
// write the enrollment, so a provider can never add one. Preview.
type ManagedInstance struct {
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=36
	InstanceUID string `json:"instanceUID"`
	// +kubebuilder:validation:MaxLength=71
	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	PlanDigest string `json:"planDigest"`
	// ApprovalID identifies this approval. A provider uses it once: approving again after a
	// withdrawal is a new approval.
	// +kubebuilder:validation:MaxLength=36
	// +kubebuilder:validation:Pattern=`^[a-f0-9-]{36}$`
	ApprovalID string      `json:"approvalID"`
	ApprovedAt metav1.Time `json:"approvedAt"`
}

// The approved-release list is append-only, including removal of the whole field: an approval is
// never edited or withdrawn in place. Starting over is unenroll, then enroll.
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.approvedReleases) || (has(self.approvedReleases) && oldSelf.approvedReleases.all(o, self.approvedReleases.exists(n, n == o)))",message="approvedReleases is append-only: an approved release cannot be edited or removed; unenroll and enroll again to start over"
//
// An approval needs protocol 2, the first that reads approvals: an executor of protocol 1 would
// decide requests without them. The protocol never goes down, so an enrollment that carries
// approvals cannot be handed back to such an executor either (a previous release's enroll is
// refused, as is an edit); starting over is unenroll, then enroll.
// +kubebuilder:validation:XValidation:rule="!has(self.approvedReleases) || self.protocolVersion >= 2",message="approvedReleases needs protocolVersion 2 or later"
// +kubebuilder:validation:XValidation:rule="self.protocolVersion >= oldSelf.protocolVersion",message="protocolVersion cannot decrease; unenroll and enroll again to start over"
// +kubebuilder:validation:XValidation:rule="!has(self.managedInstances) || self.protocolVersion >= 2",message="managedInstances needs protocolVersion 2 or later"
type ExecutorEnrollmentSpec struct {
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="owner is immutable"
	Owner string `json:"owner"`
	// +kubebuilder:validation:Pattern=`^[^@\s]+@sha256:[a-f0-9]{64}$`
	// +kubebuilder:validation:MaxLength=512
	ExecutorImage string `json:"executorImage"`
	// +kubebuilder:validation:Enum=OwnerOffline
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="escrowDelivery is immutable"
	EscrowDelivery string `json:"escrowDelivery"`
	// +kubebuilder:validation:Minimum=1
	ProtocolVersion int32 `json:"protocolVersion"`
	// +optional
	// +kubebuilder:validation:MaxItems=32
	// +listType=map
	// +listMapKey=release
	ApprovedReleases []ApprovedRelease `json:"approvedReleases,omitempty"`
	// ManagedInstances are the instances the owner lets a provider change. Unlike an approved
	// release, an entry can be withdrawn (dcctl executor unmanage). Preview.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	// +listType=map
	// +listMapKey=name
	ManagedInstances []ManagedInstance `json:"managedInstances,omitempty"`
}

// ManagementOf returns the owner's approval to change this instance, or nil. The UID is part of
// the match: a recreated instance of the same name is another instance and needs its own.
func (s ExecutorEnrollmentSpec) ManagementOf(name, uid string) *ManagedInstance {
	for i := range s.ManagedInstances {
		if m := &s.ManagedInstances[i]; uid != "" && m.Name == name && m.InstanceUID == uid {
			return m
		}
	}
	return nil
}

type ExecutorCapability struct {
	ProtocolVersion int32 `json:"protocolVersion"`
	// +listType=set
	ExecutableActions []OperationAction `json:"executableActions"`
}

type ExecutorEnrollmentStatus struct {
	ObservedGeneration int64               `json:"observedGeneration,omitempty"`
	Capability         *ExecutorCapability `json:"capability,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions      []metav1.Condition `json:"conditions,omitempty"`
	ObservedImage   string             `json:"observedImage,omitempty"`
	ObservedImageID string             `json:"observedImageID,omitempty"`
}

const (
	ExecutorConditionReady            = "Ready"
	ExecutorReasonEnrolled            = "Enrolled"
	ExecutorReasonImageMismatch       = "ImageMismatch"
	ExecutorReasonNotObserved         = "NotObserved"
	ExecutorReasonProtocolUnsupported = "ProtocolUnsupported"
)

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=dce
// +kubebuilder:subresource:status
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'cluster'",message="enrollment must be named cluster"
type ExecutorEnrollment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ExecutorEnrollmentSpec   `json:"spec"`
	Status            ExecutorEnrollmentStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type ExecutorEnrollmentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ExecutorEnrollment `json:"items"`
}

func init() { SchemeBuilder.Register(&ExecutorEnrollment{}, &ExecutorEnrollmentList{}) }
