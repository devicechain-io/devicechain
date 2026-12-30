// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package aiwire is the error contract between ai-inference and the services that call
// it: the GraphQL extensions.code values ai-inference sets on the refusals a caller has
// to tell apart, and the error type that carries them. It lives in core, beside neither
// side, so the code the server sets and the code the client matches are one constant —
// the shape governance.UnknownTenantError already uses.
//
// A caller classifies on svcclient.GraphQLError.Codes, never on message text: the text
// is free to be reworded, the code is not.
package aiwire

const (
	// CodeTimedOut — the provider was reached but did not answer inside ai-inference's
	// configured inference timeout. Retryable; nothing is misconfigured.
	CodeTimedOut = "INFERENCE_TIMED_OUT"
	// CodeRateLimited — the tenant is over its inference rate ceiling. Retryable by
	// waiting.
	CodeRateLimited = "INFERENCE_RATE_LIMITED"
	// CodeNotAllowed — the tenant has not opted in to external AI, or has no model. An
	// administrator changes that. A refusal WITHOUT a code never means this: it is a fault.
	CodeNotAllowed = "INFERENCE_NOT_ALLOWED"
	// CodeMisconfigured — the provider's key is missing, or the provider refused the key, the
	// model or the request. Trying again does not help; an operator corrects it.
	CodeMisconfigured = "INFERENCE_MISCONFIGURED"
	// CodeCutOff — the answer reached the output limit. The same request would be cut off again.
	CodeCutOff = "INFERENCE_CUT_OFF"
	// CodeRefused — the model declined to answer the request.
	CodeRefused = "INFERENCE_REFUSED"
)

// The most one solution-drafting call may send and get back. A token is at least one byte, so the
// prompt bound is also a bound on input tokens. The output holds a model's thinking as well as its
// answer, which alone is under 2048 tokens.
const (
	SolutionPromptBytes  = 4096
	SolutionOutputTokens = 8192
)

// Error is an ai-inference refusal served with an extensions.code. Declared as a
// pointer-identity sentinel (var ErrX = aiwire.New(...)), so errors.Is matches it
// through any wrapping on the server side.
type Error struct {
	msg  string
	code string
}

// New builds a coded refusal.
func New(code, msg string) *Error { return &Error{msg: msg, code: code} }

func (e *Error) Error() string { return e.msg }

// Code is the extensions.code this refusal is served with.
func (e *Error) Code() string { return e.code }

// Extensions is read by the GraphQL server and served as the error's extensions.
func (e *Error) Extensions() map[string]any { return map[string]any{"code": e.code} }
