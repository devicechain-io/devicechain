// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import "context"

type buildRefusalKey struct{}

// WithBuildRefusal marks the context a message builder returns alongside ok=false: the event was
// not built AND the evidence of that could not be recorded. ok=false alone is a terminal drop that
// the source settles nil (the ACK TRAP rule); with this mark the source must NOT settle it, so the
// message stays unacked and is redelivered rather than lost without a trace.
//
// err should wrap ErrDeadLetterUnavailable, so a final-delivery settler leaves the message unacked
// instead of re-attempting the failed-decode route that has just failed.
func WithBuildRefusal(err error) context.Context {
	return context.WithValue(context.Background(), buildRefusalKey{}, err)
}

// BuildRefusal is the settlement a source gives a message whose builder returned ok=false: nil for
// a terminal drop whose evidence is recorded (or that needs none), the error WithBuildRefusal was
// given when the evidence could not be recorded. A nil context is a plain terminal drop.
func BuildRefusal(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	err, _ := ctx.Value(buildRefusalKey{}).(error)
	return err
}
