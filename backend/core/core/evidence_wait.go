// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import "context"

// EvidenceWaitHeader is the request header by which command-delivery says that a control-admission
// evidence read belongs to a command being ENQUEUED or SENT, whose caller has a deadline to spend and may let the
// reader queue briefly for a free slot. The cached dispatch refresh, the readiness probe and the floor relay never
// send it. It is a header, not a GraphQL argument, so a pod that predates it ignores it (and keeps its
// immediate refusal), and a pod that has it still serves a caller that does not send it exactly as before.
const EvidenceWaitHeader = "X-DC-Evidence-Wait"

// EvidenceWaitEnqueue is the one value the header carries.
const EvidenceWaitEnqueue = "enqueue"

type evidenceWaitKey struct{}

// WithEvidenceWait marks ctx as the evidence read of one enqueue or send, which may wait for a slot.
func WithEvidenceWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, evidenceWaitKey{}, true)
}

// EvidenceWaitFromContext reports whether the read may wait for a slot.
func EvidenceWaitFromContext(ctx context.Context) bool {
	waits, _ := ctx.Value(evidenceWaitKey{}).(bool)
	return waits
}
