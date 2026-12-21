// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Cleanup outcomes of TryAdvisoryLockSession that could not confirm the lock was released.
const (
	// The unlock statement failed or ran out of time: release is left to the session's end.
	advisoryCleanupError = "error"
	// The unlock answered false: the session no longer held the lock it took.
	advisoryCleanupNotHeld = "not_held"
)

// advisorySessionCleanupFailures counts session-lock cleanups that could not confirm the release.
// The callback's result is reported as it was, so a pass whose work succeeded still counts as a
// completed pass; this counter is what shows that its lock was left to the session's end. The
// label carries no lock name, tenant or key.
var advisorySessionCleanupFailures = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: core.METRICS_NAMESPACE, Subsystem: "rdb", Name: "advisory_session_cleanup_failures_total",
	Help: "Advisory session-lock cleanups that could not confirm the lock was released, by reason " +
		"(error: the unlock failed or timed out; not_held: the session no longer held the lock). " +
		"The connection is discarded and the lock is released when its session ends.",
}, []string{"reason"})

func init() {
	for _, reason := range []string{advisoryCleanupError, advisoryCleanupNotHeld} {
		advisorySessionCleanupFailures.WithLabelValues(reason)
	}
}
