// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package v1alpha1 contains the Preview FleetManager API.
// +kubebuilder:object:generate=true
// +groupName=core.devicechain.io
package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	GroupVersion  = schema.GroupVersion{Group: "core.devicechain.io", Version: "v1alpha1"}
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}
	AddToScheme   = SchemeBuilder.AddToScheme
)
