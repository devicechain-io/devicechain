// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import "fmt"

const (
	// BackoffInitialSeconds is the delay after the first dependency failure in a row.
	BackoffInitialSeconds = 30
	// BackoffMaxSeconds is the longest delay a run of dependency failures reaches.
	BackoffMaxSeconds = 600
)

// BackoffSeconds is the delay before the next evaluation after a dependency failure, given the
// number of dependency failures in a row that preceded this one (the stored backoff step, 0 after
// a good evaluation): 30 s, doubling each time, held at 600 s. Step 0 is 30, step 4 is 480, and
// step 5 and every step after it are 600.
//
// It is the backoff alone; the caller still applies the duty cycle, so a slow failing evaluation
// is due no sooner than ten times its wall time. A negative step cannot come from a correct
// counter and is an error, never a delay.
func BackoffSeconds(step int32) (int64, error) {
	if step < 0 {
		return 0, fmt.Errorf("backoff: step %d is negative", step)
	}
	delay := int64(BackoffInitialSeconds)
	for i := int32(0); i < step && delay < BackoffMaxSeconds; i++ {
		delay *= 2
	}
	return min(delay, BackoffMaxSeconds), nil
}
