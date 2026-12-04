// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/client-go/kubernetes"
)

// FirstFailedReplayRelease is the first release whose pods carry failed-event replay.
const FirstFailedReplayRelease = "1.12.0"

// failedReplayRunningProbe reads the oldest release any area pod runs; a seam for tests.
var failedReplayRunningProbe = completedVersion

// failedReplaySwitchOn is whether values switch failed-event replay on, read the way the
// services read the document: every key on the path case-insensitively.
func failedReplaySwitchOn(values map[string]interface{}) bool {
	node := interface{}(values)
	for _, key := range []string{"instance", "config", "infrastructure", "messaging", "failedEventReplay"} {
		m, ok := node.(map[string]interface{})
		if !ok {
			return false
		}
		node = nil
		for k, v := range m {
			if strings.EqualFold(k, key) {
				node = v
				if k == key {
					break
				}
			}
		}
	}
	on, _ := node.(bool)
	return on
}

// checkFailedReplayEnable refuses to switch failed-event replay on while a pod of a release older
// than FirstFailedReplayRelease still runs. Those pods do not fence device lifecycle changes or
// track event sources, and during a roll from that release they keep running until the rollout
// ends, so replay switched on in the same upgrade could act on what they wrote. It is switched on
// once the instance runs the release everywhere, in an upgrade of its own.
//
// FAIL CLOSED, but only when it matters: with the switch off nothing is asked; with it on, a
// running version that cannot be read refuses. A version that is not a release tag (a local
// build) names no position in the release order, and is not judged.
func checkFailedReplayEnable(ctx context.Context, on bool, running func(context.Context) (string, error)) error {
	if !on {
		return nil
	}
	fix := "Upgrade with infrastructure.messaging.failedEventReplay off, let every pod roll, then switch it on with " +
		"another `dcctl upgrade`. Nothing has been changed"
	from, err := running(ctx)
	if err != nil {
		return fmt.Errorf("switching failed-event replay on is refused: the release the instance's pods run could not be "+
			"read (%v), so it cannot be shown that none is older than v%s. %s", err, FirstFailedReplayRelease, fix)
	}
	c, ok := releaseCore(from)
	if !ok {
		return nil
	}
	cut, _ := releaseCore(FirstFailedReplayRelease)
	if compareCore(c, cut) < 0 {
		return fmt.Errorf("switching failed-event replay on is refused: pods of %s still run, and a release older than "+
			"v%s cannot honour replay. %s", from, FirstFailedReplayRelease, fix)
	}
	return nil
}

// precheckFailedReplayEnable is checkFailedReplayEnable for an upgrade run, asked before anything
// is written.
func precheckFailedReplayEnable(ctx context.Context, typed kubernetes.Interface, st *State) error {
	err := checkFailedReplayEnable(ctx, failedReplaySwitchOn(authoringValues(st)), func(ctx context.Context) (string, error) {
		return failedReplayRunningProbe(ctx, typed, st.Instance)
	})
	if err != nil {
		return fmt.Errorf("upgrading instance %q: %w", st.Instance, err)
	}
	return nil
}
