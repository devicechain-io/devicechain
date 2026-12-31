// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/streams"
	"k8s.io/client-go/kubernetes"
)

// liveAveragesValue lets profiles with an average over a time window be published.
const liveAveragesValue = "liveAveragesPreview.enabled"

// firstLiveAveragesRelease is the first release whose services all carry, compute and store
// these averages. An older pod drops them without a trace.
const firstLiveAveragesRelease = "v2.2.0"

// liveAveragesStream carries the averages from event-processing to the services that store and
// show them. liveAveragesStreamCap is the most it reserves on a broker server. It is a hot stream:
// at the partition limit, about 1,200 averages a second of an estimated 600 bytes, 1 GiB holds
// about 25 minutes, so a restart of event-management leaves no hole in a chart.
const (
	liveAveragesStream    = "calculated-averages"
	liveAveragesStreamCap = 1 << 30
)

// liveAveragesOn is whether this run's values turn the switch on.
func liveAveragesOn(st *State) bool {
	on, _ := lookupPath(effectiveOverlay(st), strings.Split(liveAveragesValue, "."))
	return on == true
}

// liveAveragesReservation is what the stream reserves on one broker server: nothing while the
// switch is off, because no release creates the stream yet. Once one does, a stream that exists
// must be counted with the switch off too: averages already published keep running.
//
// 🔴 THIS IS THE PLACE OF THE OPTIONAL STREAM. The services do not declare it yet. Once it is in
// the streams table, tied to this switch, jetStreamReservation counts it and this answers zero;
// the function and its refusal can then go.
func liveAveragesReservation(st *State, n *config.NatsConfiguration) int64 {
	if !liveAveragesOn(st) || slices.Contains(streams.Suffixes(), liveAveragesStream) {
		return 0
	}
	return min(liveAveragesStreamCap, n.StreamMaxBytes)
}

func liveAveragesNoRoom(need, ceiling int64, source string) error {
	return fmt.Errorf("%s is on, and its stream reserves %d MiB more than the other streams. This instance's broker holds at "+
		"most %d MiB (%s), which has no room for it. Nothing has been changed. Leave the setting off, or grow the instance's "+
		"JetStream volume first (see the upgrade guide)", liveAveragesValue, need>>20, ceiling>>20, source)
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
