// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"
)

// ExecutionState is what device-management holds once the terms were offered.
type ExecutionState struct{ State, TermsDigest string }

// ExecutionPermit is one open permit in device-management: a person let this approval act.
type ExecutionPermit struct {
	ID, Token, ApprovalDigest string
	ApprovalRound             int32
}

// ExecutionOffer is the terms of one finished review.
type ExecutionOffer struct {
	IntentID                        int64
	Token                           string
	Version                         int32
	Epoch                           int64
	CompilerBuild, Spec, SpecDigest string
	ApprovalDigest                  string
	ApprovalRound                   int32
	ExpiresAt                       time.Time
	Members                         []byte
	Reviewers                       []PromotionReviewer
}

// Executor is device-management's side of an acting intent. 🔴 This area holds no authority over a
// device: it offers terms a person must start there, and confirms there that an approval still stands.
type Executor interface {
	Permits(ctx context.Context) ([]ExecutionPermit, error)
	OfferExecution(ctx context.Context, o ExecutionOffer) (*ExecutionState, error)
	// RunWave confirms the permit, or closes it when stop says why its approval no longer stands. It
	// answers why no bulk change was made, or empty when one was.
	RunWave(ctx context.Context, permit, stop string) (string, error)
	// WithdrawPermits closes the permits together. Without an error, none of them acts again.
	WithdrawPermits(ctx context.Context, permits []string) error
}
