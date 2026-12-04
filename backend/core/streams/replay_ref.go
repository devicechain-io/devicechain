// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package streams

import "time"

// StreamMaxAge bounds how long messages are retained in a JetStream stream.
const StreamMaxAge = 7 * 24 * time.Hour

// ReplaySourceMaxResidence covers the original delivery and every possible split
// retry before the resolved stream and its persistence retries have drained. It lives
// here, not in messaging, so packages that must never reach the broker can use it.
const ReplaySourceMaxResidence = (ConsumerMaxDeliver + 2) * StreamMaxAge

// ReplayArchiveRef names one archived failed event. It is a plain value so the
// resolver's request types can carry it without importing the broker client.
type ReplayArchiveRef struct {
	Sequence     uint64
	TimeNanos    int64
	Digest       [32]byte
	Mode         string
	ExpiresNanos int64
}
