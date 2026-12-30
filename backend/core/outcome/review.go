// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcome

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/ledger"
)

type Endpoint struct {
	At     time.Time
	Digest string
}

type Trial struct {
	First, Last                       Endpoint
	CoveredMinutes, LongestGapMinutes int
	Actions, Reasons                  map[string]int
	DecisionsDigest                   string
}

// Review freezes one publication and one trial. Epoch is the tenant incarnation.
// Head and Since distinguish restarts even if the same setting is restored.
type Review struct {
	Binding
	Spec   document
	Report Trial
	rule   Spec
}

type Binding struct {
	Format, Tenant, Token, Publisher, CompilerBuild string
	Version, RequiredApprovals                      int32
	PolicyGeneration                                int64
	Epoch, Since                                    time.Time
	Head                                            Position
	Incarnation, Generation                         uint64
	SpecDigest                                      string
	Baseline                                        Facts
}

func (r Review) Freeze(s Spec) ([]byte, string, error) {
	r.Format, r.Spec, r.SpecDigest = "outcome-review/1", s.Parameters(), s.Digest()
	raw, err := ledger.Canonical(r)
	if err != nil {
		return nil, "", err
	}
	digest, err := ledger.Digest(r)
	return raw, digest, err
}

// ParseReview requires the exact canonical bytes. Rebuilding from the typed
// projection also rejects duplicates, missing zeros and unknown nested fields.
func ParseReview(raw []byte, digest string) (Review, error) {
	var r Review
	if err := json.Unmarshal(raw, &r); err != nil {
		return Review{}, err
	}
	doc, err := ledger.Canonical(r.Spec)
	if err != nil {
		return Review{}, err
	}
	s, err := Parse(doc, r.Spec.Profile)
	if err != nil {
		return Review{}, err
	}
	wire, want, err := r.Freeze(s)
	if err != nil || !bytes.Equal(raw, wire) || digest != want {
		return Review{}, errors.New("invalid outcome review")
	}
	r.rule = s
	return r, nil
}

// Target builds the same stream request at Start and on every confirmation.
func (r Review) Target() (Target, error) {
	doc, err := json.Marshal(r.Spec)
	return Target{Token: r.Token, Version: int64(r.Version), Spec: string(doc), Incarnation: r.Incarnation, Generation: r.Generation}, err
}

// Rule is valid only on a review returned by ParseReview.
func (r Review) Rule() Spec { return r.rule }

func ReviewFloor() int {
	return approval.RequiredFloor(approval.Terms{Kind: approval.KindIntentStanding, Scope: approval.Scope{Count: 1, MaxDevices: 1}})
}

type Reviewer struct{ Principal, Incarnation, Session string }

// Each frozen digest identifies exactly one approval round.
type Offer struct {
	Review, ReviewDigest string
	ExpiresAt            time.Time
	Reviewers            []Reviewer
}

func (o Offer) TermsDigest() (string, error) {
	return ledger.Digest([]any{"outcome-offer/1", o.ReviewDigest, o.ExpiresAt.UTC(), o.Reviewers})
}
