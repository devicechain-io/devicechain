// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package contract

import (
	"encoding/json"
	"errors"
	"time"
)

// The request carries frozen profiles. Keep room for GraphQL string escaping.
const MaxEdgeRequestBytes = 1 << 20

type EdgeRequest struct {
	Pairs    []EdgePair
	Profiles map[string]EdgeProfile
}

const EdgeSemanticsV1 = 1

type EdgeDefinition struct {
	Semantics           int
	Tenant              string
	Device              string
	ProfileVersionToken string
	RuleToken           string
	RuleJSON            string
	Lateness            time.Duration
}

type EdgeAssessment struct {
	EdgePair
	Reason string
}

// EdgeSelection preserves request order and multiplicity. Definitions are available
// only for a complete, accepted selection. Reason covers the selection as a whole.
type EdgeSelection struct {
	Pairs       []EdgeAssessment
	Reason      string
	Definitions []EdgeDefinition
}

type EdgeAnswer struct {
	Tenant string
	EdgeSelection
}

// Both services use Go JSON in a GraphQL string. Require the exact encoding
// to reject duplicate, missing and unknown fields, including nested flags.
func DecodeEdge[T EdgeRequest | EdgeAnswer](text string) (T, error) {
	var zero, v T
	if len(text) <= MaxEdgeRequestBytes && json.Unmarshal([]byte(text), &v) == nil {
		if raw, err := json.Marshal(v); err == nil && string(raw) == text {
			return v, nil
		}
	}
	return zero, errors.New("invalid local alarm compiler document")
}
