// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package v1beta1

const (
	// ConditionBackupReady reports generation-bound proof of a usable recovery point.
	ConditionBackupReady = "BackupReady"
	// ConditionRootKeyEscrowed reports generation-bound proof of matching escrow.
	ConditionRootKeyEscrowed = "RootKeyEscrowed"
	// ConditionRecoveryReady reports whether the configured recovery evidence is current.
	ConditionRecoveryReady = "RecoveryReady"
)

// RecoverySpec records public policy identifiers for an Instance.
type RecoverySpec struct {
	// BackupPolicyRef identifies a versioned backup policy.
	BackupPolicyRef *RecoveryPolicyReference `json:"backupPolicyRef,omitempty"`
	// EscrowPolicyRef identifies a versioned root-key escrow policy.
	EscrowPolicyRef *RecoveryPolicyReference `json:"escrowPolicyRef,omitempty"`
}

// RecoveryPolicyReference identifies an immutable revision in a policy catalog.
type RecoveryPolicyReference struct {
	// Name identifies the policy in its catalog.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
	// Version identifies the policy revision.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`
	Version string `json:"version"`
}
