// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

type FleetManagerSpec struct {
	// Namespace identifies the namespace of the fleet manager's own deployment.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="namespace is immutable"
	Namespace string `json:"namespace"`
}

// FleetManager is the Preview record for the fleet manager on its own cluster.
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'cluster'",message="FleetManager must be named cluster"
type FleetManager struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              FleetManagerSpec `json:"spec"`
}

// +kubebuilder:object:root=true
type FleetManagerList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []FleetManager `json:"items"`
}

func init() { SchemeBuilder.Register(&FleetManager{}, &FleetManagerList{}) }
