// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"k8s.io/client-go/kubernetes"
)

// With the census on, a new command-delivery pod does not start until user-management has
// verified the node it runs on. The node's UID is in a TokenReview from this release on.
const censusKubeMajor, censusKubeMinor = 1, 30

// precheckPublisherCensus refuses the census on a cluster that cannot support it, before
// anything is written. Found later, it would be a rollout whose new command-delivery pods
// exit at startup one after another.
func precheckPublisherCensus(_ context.Context, st *State) error {
	if !publisherCensusOn(st) {
		return nil
	}
	_, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		return fmt.Errorf("connecting to the cluster to check its version for claimReadinessCensus.enabled: %w", err)
	}
	return precheckPublisherCensusWith(typed, st)
}

// precheckPublisherCensusWith is precheckPublisherCensus against a given client.
func precheckPublisherCensusWith(typed kubernetes.Interface, st *State) error {
	if !publisherCensusOn(st) {
		return nil
	}
	v, err := typed.Discovery().ServerVersion()
	if err != nil {
		return fmt.Errorf("reading the Kubernetes version for claimReadinessCensus.enabled: %w", err)
	}
	// Managed clusters report a minor version such as "29+".
	major, majorErr := strconv.Atoi(v.Major)
	minor, minorErr := strconv.Atoi(strings.TrimRight(v.Minor, "+"))
	if majorErr != nil || minorErr != nil || major < censusKubeMajor || (major == censusKubeMajor && minor < censusKubeMinor) {
		return fmt.Errorf("claimReadinessCensus.enabled is true, and it needs Kubernetes %d.%d or newer: this cluster reports %q. "+
			"New command-delivery pods could not start here, so nothing has been changed. "+
			"Set claimReadinessCensus.enabled to false with --values, or upgrade the cluster first",
			censusKubeMajor, censusKubeMinor, v.GitVersion)
	}
	return nil
}

func publisherCensusOn(st *State) bool {
	enabled, _ := lookupPath(authoringValues(st), splitPath("claimReadinessCensus.enabled"))
	return enabled == true
}
