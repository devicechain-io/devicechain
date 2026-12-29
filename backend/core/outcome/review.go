// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcome

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"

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
	return r, nil
}
