// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/intent"
)

// ErrSeamUnserved marks a seam call that reached a device-management which does not serve the
// query: a pod of an earlier release, during a rolling upgrade. It is no answer, and unlike
// SEAM_BUSY it is not worth an immediate retry: the next attempt may land on the same pod.
var ErrSeamUnserved = errors.New("the observation seam query is not served")

// ErrSeamPageTooLarge marks a page that outgrew the transport's response cap even at one row.
// The walk cannot continue past that row, so the observation has no answer.
var ErrSeamPageTooLarge = errors.New("an observation page of one row exceeds the response cap")

// MaxSeamPageRows is the most rows one configurationKeyState page may ask for, as
// device-management bounds it.
const MaxSeamPageRows = 1000

// MaxSeamPreviewTokens is the most device tokens one preview may carry, as device-management's
// planner bounds a request.
const MaxSeamPreviewTokens = 10000

// PageAnswer is one configurationKeyState page, already checked: every row is well formed, the
// rows ascend strictly from the cursor that was sent, and Next is where the walk continues.
//
// 🔴 IT CARRIES NO REASON. A rejection is its code and nothing else: device-management's reason
// is free text, and free text from another service is never stored on a plan or a status.
type PageAnswer struct {
	// Rejected is true when the target cannot be observed; Code then says why and there are no rows.
	Rejected bool
	// Code is one of the seam's target codes when Rejected, and empty otherwise.
	Code string
	// ResolvedVersion is the group version observed: the target's own, when not rejected.
	ResolvedVersion int64
	// Rows are the page's rows, strictly ascending by device id.
	Rows []intent.Row
	// Next is the cursor of the next page, and zero when the walk is done.
	Next int64
	// Limit is the page size that was answered: the one asked for, or a smaller one the client
	// halved down to because the larger page outgrew the response cap. A walk continues with it.
	Limit int
}

// RefusalCount is how many lines a preview refused for one code.
type RefusalCount struct {
	Code  string
	Count int64
}

// PreviewAnswer is previewIntentBulkChange's answer: what device-management's planner would do
// with these devices and this change. Nothing was written to produce it. It carries the refusals
// as counts by code, never the refused tokens.
type PreviewAnswer struct {
	AdmittedCount  int64
	RefusedCount   int64
	RefusalCounts  []RefusalCount
	RequestDigest  string
	PlanDigest     string
	ContractDigest string
}

// StandingAnswer is bulkChangeGranteeStanding's answer.
//
// 🔴 THREE VALUES, AND A FOURTH OUTCOME THAT IS NOT AN ANSWER. Qualifies is true or false when
// device-management answered, and nil when it answered that it could not tell: an ANSWERED
// unknown, which is recorded as unknown. A call that failed (transport, a refusal, an unreadable
// answer) returns an error and no StandingAnswer at all: nothing was learned, and whatever was
// last recorded stands. The two are never folded into one another.
type StandingAnswer struct {
	Qualifies *bool
}

// ReadinessAnswer is intentBulkChangeReadiness's answer. Ready is true or false when answered and
// nil when device-management answered that the facts could not be read. A nil is never read as
// either; a failed call returns an error instead.
type ReadinessAnswer struct {
	Ready *bool
}

// Observer is the part of device-management's observation seam an evaluation reads, beside the
// two calls publish makes (Seam). The real client is package seamclient's.
type Observer interface {
	// Page asks for one page of rows after the cursor (zero starts the walk), of at most limit
	// rows (1 to MaxSeamPageRows).
	Page(ctx context.Context, target Target, key string, after int64, limit int) (PageAnswer, error)
	// Preview asks what a config.set bulk change of value on key would plan for the devices.
	// An empty device list is refused here and never sent: "nothing to create" is the caller's
	// fact to record.
	Preview(ctx context.Context, key string, value intent.Value, deviceTokens []string) (PreviewAnswer, error)
	// Standing asks whether principal could run a bulk change now.
	Standing(ctx context.Context, principal string) (StandingAnswer, error)
	// Readiness asks whether a config.set bulk change could start in the tenant now.
	Readiness(ctx context.Context) (ReadinessAnswer, error)
}
