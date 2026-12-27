// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
)

// Refusal codes. Each rides GraphQL extensions.code, and every structured fact a caller needs is
// a field of Error and so of Extensions, never only in the message.
const (
	// CodeNotInState: the operation is not allowed from the intent's lifecycle.
	CodeNotInState = "NOT_IN_STATE"
	// CodeInvalidSpec: the intent's own draft does not parse or validate in this build.
	CodeInvalidSpec = "INVALID_SPEC"
	// CodeConflict: the intent changed under the request, another publish in the tenant holds
	// the admission slot, or the lock could not be had. Retryable after a re-read.
	CodeConflict = "CONFLICT"
	// CodeTargetRejected: device-management decided the intent's own target cannot be observed;
	// TargetCode carries its reason code.
	CodeTargetRejected = "TARGET_REJECTED"
	// CodeCeilingExceeded: the target has more members than the spec's ceiling.maxDevices.
	CodeCeilingExceeded = "CEILING_EXCEEDED"
	// CodeKeyUndeclared: no member's profile declares the key.
	CodeKeyUndeclared = "KEY_UNDECLARED"
	// CodeDeclaredTypeMismatch: members declare the key, but none with the intended value's type.
	CodeDeclaredTypeMismatch = "DECLARED_TYPE_MISMATCH"
	// CodeOverlappingIntent: another live intent on the same subject shares a device with this
	// target; OtherIntentToken names it and OverlapCount carries the size when known.
	CodeOverlappingIntent = "OVERLAPPING_INTENT"
	// CodeCandidateTargetRejected: whether this target overlaps another live intent's could not
	// be decided, because device-management rejected one of the two targets; OtherIntentToken
	// names the intent and TargetCode the reason. Not retryable: the other intent, or its group,
	// must change first (ruling D5-a).
	CodeCandidateTargetRejected = "CANDIDATE_TARGET_REJECTED"
	// CodeStoredSpecInvalid: another intent's stored published spec fails this build's
	// Validate, so it can be neither compared nor counted; OtherIntentToken names it. It is never
	// skipped: skipping it could publish an overlap, or under-count a quota.
	CodeStoredSpecInvalid = "STORED_SPEC_INVALID"
	// CodeDependencyUnavailable: device-management gave no usable answer (an error, a timeout,
	// SEAM_BUSY after the retry, an inconsistent or missing answer, no seam at all) or the
	// publish deadline passed. Nothing was decided and nothing is written.
	CodeDependencyUnavailable = "DEPENDENCY_UNAVAILABLE"
	// CodeQuotaExceeded: a tenant budget would be exceeded; Quota names it.
	CodeQuotaExceeded = "QUOTA_EXCEEDED"
)

// Quota names, on a QUOTA_EXCEEDED refusal.
const (
	QuotaIntents         = "intentsPerTenant"
	QuotaObservedDevices = "observedDevicesPerTenant"
)

// Error is a publish-core refusal with a stable code, in the shape of device-management's
// FleetOperationError: the code and every structured field go in Extensions.
type Error struct {
	Code    string
	Message string
	// TargetCode is the device-management reason on TARGET_REJECTED and
	// CANDIDATE_TARGET_REJECTED: one of the six seam target codes.
	TargetCode string
	// OtherIntentToken names the other intent on OVERLAPPING_INTENT, CANDIDATE_TARGET_REJECTED
	// and STORED_SPEC_INVALID.
	OtherIntentToken string
	// OverlapCount is known only when positive on OVERLAPPING_INTENT. Capped
	// means "at least"; nil means the older seam did not provide a usable size.
	OverlapCount       *int64
	OverlapCountCapped bool
	// SeamCode is the seam's own refusal code (SEAM_BUSY, SEAM_TIMEOUT) on a
	// DEPENDENCY_UNAVAILABLE that came from one.
	SeamCode string
	// MaxDevices is set on CEILING_EXCEEDED, and MemberCount too when the seam counted the
	// members (it does not count past its own limit, so a TARGET_TOO_LARGE has none).
	MemberCount *int64
	MaxDevices  int64
	// Quota names the budget on QUOTA_EXCEEDED.
	Quota string
	// StepUpRequired marks a refusal that a fresh second factor of the caller's own answers, so a
	// client can ask for one. The other refusals under the same code are not helped by it.
	StepUpRequired bool
}

func (e *Error) Error() string { return e.Message }

// Extensions is the GraphQL extensions map: code, plus every field that is set.
func (e *Error) Extensions() map[string]any {
	ext := map[string]any{"code": e.Code}
	if e.TargetCode != "" {
		ext["targetCode"] = e.TargetCode
	}
	if e.OtherIntentToken != "" {
		ext["otherIntentToken"] = e.OtherIntentToken
	}
	if e.Code == CodeOverlappingIntent {
		ext["overlapSize"] = e.overlapSize()
		if e.OverlapCount != nil && *e.OverlapCount > 0 {
			ext["overlapCount"] = *e.OverlapCount
			ext["overlapCountCapped"] = e.OverlapCountCapped
		}
	}
	if e.SeamCode != "" {
		ext["seamCode"] = e.SeamCode
	}
	if e.Code == CodeCeilingExceeded {
		ext["maxDevices"] = e.MaxDevices
		if e.MemberCount != nil {
			ext["memberCount"] = *e.MemberCount
		}
	}
	if e.StepUpRequired {
		ext["stepUpRequired"] = true
	}
	if e.Quota != "" {
		ext["quota"] = e.Quota
	}
	return ext
}

func (e *Error) overlapSize() string {
	if e.OverlapCount == nil || *e.OverlapCount <= 0 {
		return "unknown"
	}
	if e.OverlapCountCapped {
		return fmt.Sprintf("at least %d", *e.OverlapCount)
	}
	return fmt.Sprint(*e.OverlapCount)
}

func refuse(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// CodeOf returns err's refusal code, or "" when err is not an *Error.
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
