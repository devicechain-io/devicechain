// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
)

const fleetOTAAdmissionKey = "fleetOTAAdmission"
const fleetOTAPodProtocol = "devicechain.io/fleet-ota-protocol"
const fleetOTAPrepared = "prepared"
const fleetOTAOpen = "open"

var fleetOTARolloutAreas = []string{"device-management", "user-management", "update-management"}

func fleetOTAStamp(vals map[string]interface{}) string {
	stamp, _ := asMap(asMap(vals["instance"])["areaMintCredentialStamps"])[auth.FleetOTACaller].(string)
	return stamp
}

func submitFleetOTARelease(ctx context.Context, kube kubernetes.Interface, st *State, previous, vals map[string]interface{}, submit releaseSubmitter) error {
	inst := asMap(vals["instance"])
	// The chart can be submitted with an older image tag. Only stamp images
	// built from this source or selected from the release that shipped it.
	if fleetOTAStamp(vals) == "" || !st.BuildImages && st.ImageVersion != DefaultImageVersion {
		delete(inst, fleetOTAAdmissionKey)
		return submit(ctx, vals)
	}
	incompatible := func(ctx context.Context) ([]string, error) {
		return unmarkedAreaPods(ctx, kube, InstanceNamespace(st.Instance), func(area string) bool {
			return slices.Contains(fleetOTARolloutAreas, area)
		}, fleetOTAPodProtocol, "4")
	}
	// A completed release can carry admission forward. Still census live pods
	// when retrying, since release history alone cannot prove they drained.
	inst[fleetOTAAdmissionKey] = fleetOTAPrepared
	if st.pause != nil && !st.DryRun {
		// Crossing the pause: this submit runs inside its "migration-started" phase, before schedules
		// are restored and before "done" is recorded. Only prepare here. Admission opens after the
		// pause has recorded done, in the same run and under the same claim; a run that dies
		// first leaves "prepared", which the next ordinary upgrade opens.
		if err := submit(ctx, vals); err != nil {
			return err
		}
		st.openFleetOTA = func(ctx context.Context) error {
			return openFleetOTAAdmission(ctx, kube, st, vals, submit, incompatible)
		}
		return nil
	}
	if asMap(previous["instance"])[fleetOTAAdmissionKey] == fleetOTAOpen {
		pods, err := incompatible(ctx)
		if err != nil {
			return err
		}
		if len(pods) == 0 {
			inst[fleetOTAAdmissionKey] = fleetOTAOpen
		}
	}
	if err := submit(ctx, vals); err != nil || inst[fleetOTAAdmissionKey] == fleetOTAOpen {
		return err
	}
	return openFleetOTAAdmission(ctx, kube, st, vals, submit, incompatible)
}

// finishFleetOTAAfterPause opens admission after a pause crossing that completed. A failed pause
// opens nothing.
func finishFleetOTAAfterPause(ctx context.Context, st *State, pauseErr error) error {
	open := st.openFleetOTA
	st.openFleetOTA = nil
	if pauseErr != nil || open == nil {
		return pauseErr
	}
	return open(ctx)
}

// openFleetOTAAdmission waits for the prepared release's workloads to be ready and for every
// incompatible pod to be gone, then submits the same values with admission open.
func openFleetOTAAdmission(ctx context.Context, kube kubernetes.Interface, st *State, vals map[string]interface{},
	submit releaseSubmitter, incompatible func(context.Context) ([]string, error)) error {
	inst := asMap(vals["instance"])
	deadline := time.Now().Add(helmTimeout)
	if err := awaitCredentialRollouts(ctx, kube, st, fleetOTARolloutAreas, "OTA rollout compatibility", deadline); err != nil {
		return err
	}
	// Deployment counters can stop counting a terminating Pod before its
	// reader and erasure worker have actually stopped.
	drain, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var remaining []string
	if err := wait.PollUntilContextCancel(drain, areaMintRolloutPoll, true, func(ctx context.Context) (bool, error) {
		var err error
		remaining, err = incompatible(ctx)
		return len(remaining) == 0, err
	}); err != nil {
		return fmt.Errorf("waiting for OTA-incompatible pods %v to stop: %w", remaining, err)
	}
	if err := stillHoldsTheCluster(ctx, st, "opening OTA rollout admission"); err != nil {
		return err
	}
	inst[fleetOTAAdmissionKey] = fleetOTAOpen
	return submit(ctx, vals)
}
