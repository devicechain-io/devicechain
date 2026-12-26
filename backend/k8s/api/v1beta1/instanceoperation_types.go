// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package v1beta1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// +kubebuilder:validation:Enum=Install;Bootstrap;Upgrade;Teardown;AreaChange
type OperationAction string

const (
	ActionInstall   OperationAction = "Install"
	ActionBootstrap OperationAction = "Bootstrap"
	ActionUpgrade   OperationAction = "Upgrade"
	ActionTeardown  OperationAction = "Teardown"
	// ActionAreaChange enables or disables functional areas of a deployed instance
	// (spec.areaChange), at the release it already runs.
	ActionAreaChange OperationAction = "AreaChange"
)

// +kubebuilder:validation:Enum=Pending;Refused;Running;Succeeded;Failed
type OperationPhase string

const (
	OperationPending   OperationPhase = "Pending"
	OperationRefused   OperationPhase = "Refused"
	OperationRunning   OperationPhase = "Running"
	OperationSucceeded OperationPhase = "Succeeded"
	OperationFailed    OperationPhase = "Failed"
)

// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="operation spec is immutable"
// +kubebuilder:validation:XValidation:rule="!has(self.bootstrap) || self.action == 'Bootstrap'",message="bootstrap is for a Bootstrap request only"
// +kubebuilder:validation:XValidation:rule="!has(self.bootstrap) || self.protocolVersion >= 2",message="bootstrap requires protocolVersion 2 or later"
// +kubebuilder:validation:XValidation:rule="!has(self.bootstrapDigest) || has(self.bootstrap)",message="bootstrapDigest names the digest of spec.bootstrap, so it needs one"
// +kubebuilder:validation:XValidation:rule="!has(self.release) || self.protocolVersion >= 2",message="release requires protocolVersion 2 or later: an executor of protocol 1 would decide the request without the release allowlist"
// +kubebuilder:validation:XValidation:rule="self.action == 'Install' ? (!has(self.instance) && !has(self.instanceUID)) : has(self.instance)",message="instance is required except for cluster-level Install, which forbids instance and instanceUID"
// +kubebuilder:validation:XValidation:rule="self.action in ['Bootstrap', 'Install'] || (has(self.instanceUID) && size(self.instanceUID) > 0)",message="instanceUID is required except for Bootstrap and Install"
// +kubebuilder:validation:XValidation:rule="has(self.areaChange) == (self.action == 'AreaChange')",message="areaChange is for an AreaChange request, which needs one"
// +kubebuilder:validation:XValidation:rule="!has(self.areaChange) || self.protocolVersion >= 2",message="areaChange requires protocolVersion 2 or later"
type InstanceOperationSpec struct {
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +optional
	Instance string `json:"instance,omitempty"`
	// +kubebuilder:validation:MaxLength=36
	InstanceUID string `json:"instanceUID,omitempty"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=36
	EnrollmentUID string          `json:"enrollmentUID"`
	Action        OperationAction `json:"action"`
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`
	ImageVersion string `json:"imageVersion,omitempty"`
	// Release is the DeviceChain release a Bootstrap or Upgrade deploys. The executor refuses
	// either action unless the release is approved on the enrollment (ReleaseNotAllowed), and
	// refuses an imageVersion that names another release.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`
	Release string `json:"release,omitempty"`
	// +kubebuilder:validation:Minimum=1
	ProtocolVersion int32 `json:"protocolVersion"`
	// Bootstrap is the closed set of choices a Bootstrap request makes. A Bootstrap without it is
	// refused (BootstrapInputInvalid): the executor never fills in a choice the request did not
	// make. Nothing in it is free-form.
	// +optional
	Bootstrap *BootstrapInput `json:"bootstrap,omitempty"`
	// BootstrapDigest is the digest the requester computed over spec.bootstrap
	// (BootstrapInput.Digest). When set, the executor refuses a request whose block it computes
	// another digest for (BootstrapDigestMismatch). It echoes its own in status.inputDigest either
	// way.
	// +optional
	// +kubebuilder:validation:MaxLength=71
	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	BootstrapDigest string `json:"bootstrapDigest,omitempty"`
	// AreaChange is what an AreaChange request enables or disables. Preview.
	// +optional
	AreaChange *AreaChangeInput `json:"areaChange,omitempty"`
}

// AreaChangeInput names the functional areas an AreaChange request enables, or the one it
// disables. One request does one or the other. An area is checked against the catalogue at
// decision time, not here.
// +kubebuilder:validation:XValidation:rule="(has(self.enable) && size(self.enable) > 0) != has(self.disable)",message="an area change enables areas or disables one, and not both"
type AreaChangeInput struct {
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	Enable []AreaName `json:"enable,omitempty"`
	// +optional
	Disable AreaName `json:"disable,omitempty"`
}

// BootstrapInput is what a Bootstrap request chooses: the profile, the size preset and the areas
// deployed on top of the profile, each from a closed vocabulary. The extra areas are checked at
// decision time against the functional areas the executor's release knows, not here, so a
// definition from one release never decides what another release's areas are.
type BootstrapInput struct {
	// +kubebuilder:validation:Enum=default;full;telemetry;ingest-only
	Profile string `json:"profile"`
	// +kubebuilder:validation:Enum=base;compact;perf-12k;perf-16k;perf-20k
	Size string `json:"size"`
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	ExtraAreas []AreaName `json:"extraAreas,omitempty"`
}

// AreaName names one functional area.
// +kubebuilder:validation:MaxLength=63
// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
type AreaName string

// The parent rule protects removal; this rule protects edits while status exists.
// Conditions may change independently of the terminal verdict so their observation
// and transition timestamps can be maintained without rewriting the decision.
// +kubebuilder:validation:XValidation:rule="has(self.phase)",message="status requires phase"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.phase) || !(oldSelf.phase in ['Refused', 'Succeeded', 'Failed']) || (self.phase == oldSelf.phase && has(self.reason) == has(oldSelf.reason) && (!has(oldSelf.reason) || self.reason == oldSelf.reason) && has(self.message) == has(oldSelf.message) && (!has(oldSelf.message) || self.message == oldSelf.message) && has(self.decidedAt) == has(oldSelf.decidedAt) && (!has(oldSelf.decidedAt) || self.decidedAt == oldSelf.decidedAt) && has(self.inputDigest) == has(oldSelf.inputDigest) && (!has(oldSelf.inputDigest) || self.inputDigest == oldSelf.inputDigest))",message="terminal verdict is immutable"
type InstanceOperationStatus struct {
	// +kubebuilder:validation:Required
	Phase OperationPhase `json:"phase"`
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[A-Z][A-Za-z0-9]*$`
	Reason string `json:"reason,omitempty"`
	// +kubebuilder:validation:MaxLength=32768
	Message                 string       `json:"message,omitempty"`
	DecidedAt               *metav1.Time `json:"decidedAt,omitempty"`
	ObservedGeneration      int64        `json:"observedGeneration,omitempty"`
	ExecutorProtocolVersion int32        `json:"executorProtocolVersion,omitempty"`
	// InputDigest is the digest the executor computed over spec.bootstrap
	// (BootstrapInput.Digest), recorded when it decides a Bootstrap whose block it accepted.
	// +optional
	// +kubebuilder:validation:MaxLength=71
	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	InputDigest string `json:"inputDigest,omitempty"`
	// Runner is the worker that took the request (dcctl executor run), StartedAt when it did,
	// Step what it was last doing and ReportedAt when it last said so. A Running request whose
	// ReportedAt is old has an unknown outcome until a runner settles it.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Runner string `json:"runner,omitempty"`
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Step string `json:"step,omitempty"`
	// +optional
	ReportedAt *metav1.Time `json:"reportedAt,omitempty"`
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +patchStrategy=merge
	// +patchMergeKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`
}

const OperationConditionDecided = "Decided"

// OperationReasonAccepted is the reason of a Pending request the executor admitted: a runner may
// take it (compare-and-set to Running).
const OperationReasonAccepted = "Accepted"

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=dcop
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Instance",type=string,JSONPath=`.spec.instance`
// +kubebuilder:printcolumn:name="Action",type=string,JSONPath=`.spec.action`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.status) || !has(oldSelf.status.phase) || !(oldSelf.status.phase in ['Refused', 'Succeeded', 'Failed']) || (has(self.status) && has(self.status.phase))",message="terminal status cannot be removed"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.status) || !has(oldSelf.status.inputDigest) || (has(self.status) && has(self.status.inputDigest) && self.status.inputDigest == oldSelf.status.inputDigest)",message="status.inputDigest is immutable once recorded"
// A transition rule: it refuses recording a digest on a request without a block, and leaves one
// that an earlier definition admitted to the immutability rule above rather than trap its request.
// +kubebuilder:validation:XValidation:rule="!has(self.status) || !has(self.status.inputDigest) || has(self.spec.bootstrap) || (has(oldSelf.status) && has(oldSelf.status.inputDigest))",message="status.inputDigest is the digest of spec.bootstrap, so it needs one"

// InstanceOperation is one request to the enrolled executor (install, bootstrap, upgrade,
// teardown or area change of an instance) and, in status, the executor's decision on it. The input digest rules
// are checked on the whole object rather than on status, so replacing or removing status cannot
// drop a recorded digest, and a digest is never recorded on a request that has no Bootstrap block.
type InstanceOperation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              InstanceOperationSpec   `json:"spec"`
	Status            InstanceOperationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type InstanceOperationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []InstanceOperation `json:"items"`
}

func init() { SchemeBuilder.Register(&InstanceOperation{}, &InstanceOperationList{}) }
