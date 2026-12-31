// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/client-go/kubernetes"
)

// liveAveragesValue lets profiles with an average over a time window be published.
const liveAveragesValue = "liveAveragesPreview.enabled"

// firstLiveAveragesRelease is the first release whose services all carry, compute and store
// these averages. An older pod drops them without a trace.
const firstLiveAveragesRelease = "v2.2.0"

// liveAveragesOn is whether this run's values turn the switch on.
func liveAveragesOn(st *State) bool {
	on, _ := lookupPath(effectiveOverlay(st), strings.Split(liveAveragesValue, "."))
	return on == true
}

// precheckLiveAverages refuses an upgrade that carries the switch on while a pod older than
// firstLiveAveragesRelease runs. It is asked before anything is written.
//
// 🔴 THE PODS ARE JUDGED, NOT THE DECLARATION, for the reason skippedminor.go gives: after a
// rollout that stopped half-way the declaration names a version some pods do not run. That also
// makes the upgrade TO v2.2 the wrong one to turn it on in: new device-management pods would
// accept a publish while old pods still read the stream.
//
// It is asked on every upgrade that carries the switch, not only the one that turns it on, so a
// recorded switch cannot arrive ahead of the pods. Versions that cannot be read refuse. When no
// pod runs a release tag (a local build), there is no order to judge and the switch is accepted.
func precheckLiveAverages(ctx context.Context, typed kubernetes.Interface, st *State) error {
	if !liveAveragesOn(st) {
		return nil
	}
	const undo = "Upgrade with it off first (leave it out of --values), then turn it on in an upgrade of its own. " +
		"Nothing has been changed"
	oldest, err := completedVersion(ctx, typed, st.Instance)
	if err != nil {
		return fmt.Errorf("%s is on, and the versions instance %q runs could not be read (%w), so it cannot be shown "+
			"that every pod runs %s or later. %s", liveAveragesValue, st.Instance, err, firstLiveAveragesRelease, undo)
	}
	first, _ := releaseCore(firstLiveAveragesRelease)
	if have, ok := releaseCore(oldest); ok && compareCore(have, first) < 0 {
		return fmt.Errorf("%s needs every pod of instance %q at %s or later, and one still runs %s. %s",
			liveAveragesValue, st.Instance, firstLiveAveragesRelease, oldest, undo)
	}
	return nil
}
