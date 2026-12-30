// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// The operations, as the op label.
const (
	OpDigest    = "digest"
	OpIntersect = "intersect"
	OpPage      = "page"
	OpPreview   = "preview"
	OpStanding  = "standing"
	OpReadiness = "readiness"
	OpCounts    = "counts"
	OpOutcomes  = "outcomes"
	OpPermits   = "permits"
	OpOffer     = "offer"
	OpWave      = "wave"
	OpWithdraw  = "withdraw"
)

// The outcomes of one call, as the result label. A 200 is not "ok" by itself: an answer missing
// a field is malformed, and a GraphQL error is one of the refusals.
const (
	// ResultOK: an answer that is not a rejection.
	ResultOK = "ok"
	// ResultRejected: a decided answer that the target cannot be observed.
	ResultRejected = "rejected"
	// ResultBusy and ResultTimeout: the seam's own refusals, SEAM_BUSY and SEAM_TIMEOUT.
	ResultBusy    = "busy"
	ResultTimeout = "timeout"
	// ResultUnserved: device-management does not serve the query (an earlier release).
	ResultUnserved = "unserved"
	// ResultRefused: any other GraphQL error (FORBIDDEN, a bad argument).
	ResultRefused = "refused"
	// ResultUnavailable: device-management could not be reached or could not serve (transport, 5xx, 429).
	ResultUnavailable = "unavailable"
	// ResultOversize: the answer outgrew the transport's response cap. A page is asked again at
	// half the size, and each such attempt is one call.
	ResultOversize = "oversize"
	// ResultMalformed: an answer this build cannot read.
	ResultMalformed = "malformed"
	// ResultDeadline: the caller's deadline ended the call.
	ResultDeadline = "deadline"
	// ResultError: caller cancellation or anything else.
	ResultError = "error"
)

// Ops and Results are the label vocabularies, fixed: no tenant, token, query text or message is
// ever a label.
var (
	Ops     = []string{OpDigest, OpIntersect, OpPage, OpPreview, OpStanding, OpReadiness, OpCounts, OpOutcomes, OpPermits, OpOffer, OpWave, OpWithdraw}
	Results = []string{ResultOK, ResultRejected, ResultBusy, ResultTimeout, ResultUnserved, ResultRefused,
		ResultUnavailable, ResultOversize, ResultMalformed, ResultDeadline, ResultError}
)

// calls counts ATTEMPTS: every query sent, each retry of a busy one included. It is not a count of
// publishes or evaluations, decided or committed. Failed service-token mints send no query and are not counted.
//
// The exported name is devicechain_automation_intent_seam_calls_total. It is spelled in its three
// parts, as core.Microservice spells every other series of the area, because
// hack/check-dashboards.sh resolves a series an alert names to the Go literal of its last part.
var calls = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "devicechain", Subsystem: "automation", Name: "intent_seam_calls_total",
	Help: "Calls the automation area made to device-management's intent observation seam, by operation and outcome. Each retry is a call.",
}, []string{"op", "result"})

func init() {
	for _, op := range Ops {
		for _, r := range Results {
			calls.WithLabelValues(op, r).Add(0)
		}
	}
}

func observe(op, result string) { calls.WithLabelValues(op, result).Inc() }
