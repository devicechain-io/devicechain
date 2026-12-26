// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/intent"
)

// implicitDigestBound is the v1.12 observation bound when the request omits observationBound.
const implicitDigestBound = 10_000

// The target codes device-management's observation seam answers a rejected target with. A
// rejection is a decided answer about the target, not a failure. Any other code is a seam this
// build does not understand, and is treated as no answer.
const (
	TargetGroupNotFound         = "GROUP_NOT_FOUND"
	TargetGroupNotADeviceGroup  = "GROUP_NOT_A_DEVICE_GROUP"
	TargetGroupNotVersioned     = "GROUP_NOT_VERSIONED"
	TargetGroupVersionNotFound  = "GROUP_VERSION_NOT_FOUND"
	TargetProfileVersionMissing = "PROFILE_VERSION_MISSING"
	TargetTooLarge              = "TARGET_TOO_LARGE"
)

// KnownTargetCode reports whether code is one of the six seam target codes.
func KnownTargetCode(code string) bool {
	switch code {
	case TargetGroupNotFound, TargetGroupNotADeviceGroup, TargetGroupNotVersioned,
		TargetGroupVersionNotFound, TargetProfileVersionMissing, TargetTooLarge:
		return true
	}
	return false
}

// The seam's refusal codes: no answer was produced and none may be inferred.
const (
	SeamBusy    = "SEAM_BUSY"
	SeamTimeout = "SEAM_TIMEOUT"
)

// SeamError is a refusal the seam returned with a code on extensions.code. A seam client returns
// it (wrapped or not) for SEAM_BUSY and SEAM_TIMEOUT; any other failure is a plain error.
type SeamError struct {
	Code    string
	Message string
}

func (e *SeamError) Error() string { return fmt.Sprintf("observation seam: %s: %s", e.Code, e.Message) }

func seamCode(err error) string {
	var se *SeamError
	if errors.As(err, &se) {
		return se.Code
	}
	return ""
}

// Target is one published version of a dynamic device group, as the seam addresses it.
type Target struct {
	GroupToken string
	Version    int64
}

// Declaration is how many members declare the key with one value type; a nil DeclaredValueType
// counts the members that do not declare it.
type Declaration struct {
	DeclaredValueType *string
	Count             int64
}

// DigestAnswer is configurationKeyStateDigest's answer. Code, Reason and Digest are nil exactly
// when the served field is null.
type DigestAnswer struct {
	Rejected        bool
	Code            *string
	Reason          *string
	ResolvedVersion int64
	MemberCount     int64
	Digest          *string
	Declarations    []Declaration
	PresentCount    int64
	OversizeCount   int64
	// OversizeDigest is what DigestOversize adds.
	OversizeDigest *string
}

// IntersectAnswer is groupTargetsIntersect's answer. Intersects is nil when the served field is
// null, which it is when Rejected is true. The optional count and cap flag are
// both nil on an older seam; a missing size is unknown, never zero.
type IntersectAnswer struct {
	Rejected           bool
	Code               *string
	Reason             *string
	Intersects         *bool
	OverlapCount       *int64
	OverlapCountCapped *bool
}

// Seam is the part of device-management's observation seam publish uses. The real client is
// package seamclient's; a nil Seam (no usable credential at startup) refuses DEPENDENCY_UNAVAILABLE.
type Seam interface {
	Digest(ctx context.Context, target Target, key string) (DigestAnswer, error)
	Intersect(ctx context.Context, a, b Target) (IntersectAnswer, error)
}

type boundedDigester interface {
	DigestBounded(ctx context.Context, target Target, key string, bound int64) (DigestAnswer, error)
}

func digestAtBound(ctx context.Context, seam Seam, target Target, key string, bound int64) (DigestAnswer, error) {
	if bound == implicitDigestBound {
		return seam.Digest(ctx, target, key)
	}
	bounded, ok := seam.(boundedDigester)
	if !ok {
		return DigestAnswer{}, ErrSeamUnserved
	}
	return bounded.DigestBounded(ctx, target, key, bound)
}

type oversizeDigester interface {
	DigestOversize(ctx context.Context, target Target, key string, bound int64) (DigestAnswer, error)
}

// oversizeDigest is the digest of the values that state, the target's digest, reports by length
// alone. Only a proposal asks: its approval covers the values themselves. It is read again under the
// bound state was read with, and refused when that second answer is not about the same state.
func (api *Api) oversizeDigest(ctx context.Context, s intent.Spec, state string, bound int64) (string, error) {
	seam, ok := api.Seam.(oversizeDigester)
	if !ok {
		return "", unavailable(ctx, "the large values", ErrSeamUnserved)
	}
	a, err := callSeam(ctx, api.Rulings.SeamBusyRetries, func() (DigestAnswer, error) {
		return seam.DigestOversize(ctx, Target{s.Target.GroupToken, s.Target.GroupVersion}, s.Point.ConfigKey, bound)
	})
	if err == nil && (a.Rejected || a.Digest == nil || *a.Digest != state || a.OversizeDigest == nil) {
		err = errors.New("the devices or their values changed while they were read")
	}
	if err != nil {
		return "", unavailable(ctx, "the large values", err)
	}
	return *a.OversizeDigest, nil
}

// callSeam runs one seam call, retrying it while it answers SEAM_BUSY, at most busyRetries more
// times, and never once ctx is done (ruling D5-c). The retry is immediate: the seam has already
// waited its own BusyWait for a slot before answering SEAM_BUSY, so that wait is the backoff,
// and this core reads no clock. SEAM_TIMEOUT and every other error are not retried.
//
// Every seam call goes through here, so the deadline is checked here, twice per attempt: before
// the call, so no call (first or retry) starts once ctx is done; and after it, so an answer of
// any kind that arrives once ctx is done is discarded and ctx's error returned. The deadline
// bounds the decision, not only the calls: a late answer can neither publish nor refuse.
func callSeam[T any](ctx context.Context, busyRetries int, call func() (T, error)) (T, error) {
	var zero T
	for attempt := 0; ; attempt++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return zero, ctxErr
		}
		v, err := call()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return zero, ctxErr
		}
		if err == nil || seamCode(err) != SeamBusy || attempt >= busyRetries {
			return v, err
		}
	}
}

// unavailable maps a seam failure, or a done context, to DEPENDENCY_UNAVAILABLE.
func unavailable(ctx context.Context, what string, err error) *Error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return refuse(CodeDependencyUnavailable, "the deadline passed during %s: %v", what, ctxErr)
	}
	e := refuse(CodeDependencyUnavailable, "device-management gave no answer to %s: %v", what, err)
	e.SeamCode = seamCode(err)
	return e
}
