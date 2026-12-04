// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"os"
)

// EnvFailedEventReplay is the chart's own statement of the failed-event replay switch, rendered
// identically into every area that acts on replay (event-management and device-management).
const EnvFailedEventReplay = "DC_FAILED_EVENT_REPLAY"

// FailedEventReplaySwitch is whether this pod may run failed-event replay.
//
// The switch lives in the instance document (infrastructure.messaging.failedEventReplay), but the
// two areas that act on it mount different entries of the configuration Secret, and under an
// operator-supplied Secret the chart learns the switch from a value of its own. Any of those can
// be edited alone. So the chart also states the switch in EnvFailedEventReplay, from one value,
// into both areas, and replay runs only where the document and that statement agree: a
// disagreement turns replay OFF with the reason returned, and never stops the service. With no
// statement at all (a process the chart did not start) the document alone decides.
func FailedEventReplaySwitch(document bool) (bool, error) {
	stated, ok := os.LookupEnv(EnvFailedEventReplay)
	if !ok {
		return document, nil
	}
	var chart bool
	switch stated {
	case "true":
		chart = true
	case "false":
	default:
		return false, fmt.Errorf("%s must be true or false, got %q; failed-event replay stays off", EnvFailedEventReplay, stated)
	}
	if chart != document {
		return false, fmt.Errorf("failed-event replay is %s in the mounted instance configuration but %s in the chart's "+
			"failedEventReplayEnabled setting; replay stays off until they agree. Under instance.existingSecret, set "+
			"failedEventReplayEnabled to match infrastructure.messaging.failedEventReplay in BOTH the instance and "+
			"instance-runtime entries", onOff(document), onOff(chart))
	}
	return document, nil
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
