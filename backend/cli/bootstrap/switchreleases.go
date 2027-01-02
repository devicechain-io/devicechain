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

// parquetExportValue starts the Parquet export of stored readings.
const parquetExportValue = "functionalAreas.event-management.parquetExport.enabled"

type switchRelease struct {
	path, first string
}

var switchReleases = []switchRelease{
	// Every event-management pod must know the export before one of them starts it.
	{parquetExportValue, "v2.3.0"},
	// Older pods drop time-window averages without a trace.
	{liveAveragesValue, "v2.2.0"},
	{"alarmOwnersPreview.enabled", "v2.3.0"}, // both device-management and user-management
	// Every ai-inference pod must know the assistant before one of them answers.
	{"consoleAssistantPreview.enabled", "v2.3.0"},
	// Older user-management and device-management pods neither issue nor check a proposal.
	{"consoleAssistantProposalsPreview.enabled", "v2.3.0"},
}

// precheckSwitchReleases requires every pod to support each enabled switch before any write.
//
// 🔴 THE PODS ARE JUDGED, NOT THE DECLARATION, for the reason skippedminor.go gives: after a
// rollout that stopped half-way the declaration names a version some pods do not run. That also
// makes the upgrade TO v2.2 the wrong one to turn it on in: new device-management pods would
// accept a publish while old pods still read the stream.
//
// It is asked on every upgrade that carries the switch, not only the one that turns it on, so a
// recorded switch cannot arrive ahead of the pods. Versions that cannot be read refuse. When no
// pod runs a release tag (a local build), there is no order to judge and the switch is accepted.
func precheckSwitchReleases(ctx context.Context, typed kubernetes.Interface, st *State) error {
	values := effectiveOverlay(st)
	var enabled []switchRelease
	for _, sw := range switchReleases {
		if on, _ := lookupPath(values, strings.Split(sw.path, ".")); on == true {
			enabled = append(enabled, sw)
		}
	}
	// Not a chart value: --mqtt-websocket is recorded on the Instance. An older device-management
	// pod, one that is still draining included, answers a WebSocket sign-in with a grant the broker refuses.
	if mqttWebSocketEnabled(st) {
		enabled = append(enabled, switchRelease{"--mqtt-websocket", "v2.3.0"})
	}
	if len(enabled) == 0 {
		return nil
	}

	oldest, err := completedVersion(ctx, typed, st.Instance)
	have, tagged := releaseCore(oldest)
	var refused []string
	for _, sw := range enabled {
		first, _ := releaseCore(sw.first)
		if err != nil || (tagged && compareCore(have, first) < 0) {
			refused = append(refused, fmt.Sprintf("%s needs every pod at %s or later", sw.path, sw.first))
		}
	}
	if len(refused) == 0 {
		return nil
	}

	const undo = "Upgrade with the listed switches off first (leave them out of --values; for a flag, set it to =false), then turn them on in a separate upgrade. " +
		"Nothing has been changed"
	needs := strings.Join(refused, "; ")
	if err != nil {
		return fmt.Errorf("%s. The versions instance %q runs could not be read (%w). %s", needs, st.Instance, err, undo)
	}
	return fmt.Errorf("%s, and one still runs %s on instance %q. %s", needs, oldest, st.Instance, undo)
}
