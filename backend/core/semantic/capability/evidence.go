// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capability

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

const (
	SelectorVersionV1 = 1
	ResolverVersionV1 = 1
	evidenceFormatV1  = "devicechain.semantic-target/v1"
)

// Descriptor is the normalized target after resolving the Area and capability
// in the tenant's semantic context.
type Descriptor struct {
	AreaID             int64      `json:"areaId"`
	AreaToken          string     `json:"areaToken"`
	TopologyGeneration int64      `json:"topologyGeneration"`
	FacetCEL           string     `json:"facetCel"`
	Capability         *Selection `json:"capability"`
}

// Selection records the expanded capability and the vocabulary that validated
// it. The member binding can have its own historically recorded provenance.
type Selection struct {
	IRI         string `json:"iri"`
	Role        Role   `json:"role"`
	PackID      string `json:"packId"`
	PackVersion string `json:"packVersion"`
}

type Member struct {
	Incarnation      int64    `json:"incarnation"`
	Token            string   `json:"token"`
	ProfileVersionID int64    `json:"profileVersionId"` // Zero when an Area-only member has no profile version.
	Binding          *Binding `json:"binding"`
}

// Binding is the concrete endpoint on the member's exact profile version, for
// the IRI and role recorded in the descriptor. Unit is empty for a unitless point.
type Binding struct {
	Key         string `json:"key"`
	ValueType   string `json:"valueType"`
	Unit        string `json:"unit"`
	PackID      string `json:"packId"`
	PackVersion string `json:"packVersion"`
}

type evidenceV1 struct {
	Format          string     `json:"format"`
	SelectorVersion int        `json:"selectorVersion"`
	ResolverVersion int        `json:"resolverVersion"`
	Target          Descriptor `json:"target"`
	Count           int        `json:"count"`
	Members         []Member   `json:"members"`
}

// CanonicalEvidenceV1 encodes the descriptor and members as compact UTF-8 JSON
// in the declared field order with encoding/json's standard string escaping.
// Members must be in strictly ascending incarnation order. Optional records
// are explicit nulls and an empty cohort is []. Request ID and capture time
// are snapshot metadata outside the digest input.
func CanonicalEvidenceV1(target Descriptor, members []Member) ([]byte, error) {
	if target.AreaID <= 0 || target.AreaToken == "" || target.TopologyGeneration < 0 {
		return nil, fmt.Errorf("invalid semantic target Area identity or generation")
	}
	selection := target.Capability
	if selection != nil && (selection.IRI == "" || !selection.Role.Valid() || selection.PackID == "" || selection.PackVersion == "") {
		return nil, fmt.Errorf("%w: incomplete capability selection", VocabularyUnavailable)
	}
	var previous int64
	for _, member := range members {
		if member.Incarnation <= previous || member.Token == "" || member.ProfileVersionID < 0 {
			return nil, fmt.Errorf("invalid or out-of-order member incarnation %d", member.Incarnation)
		}
		previous = member.Incarnation

		binding := member.Binding
		if selection == nil && binding != nil {
			return nil, fmt.Errorf("%w: unexpected binding for Area-only member %d", ProfileBindingInvalid, member.Incarnation)
		}
		if selection != nil && (member.ProfileVersionID == 0 || binding == nil || binding.Key == "" ||
			binding.ValueType == "" || binding.PackID == "" || binding.PackVersion == "") {
			return nil, fmt.Errorf("%w: missing profile version or binding for member %d", ProfileBindingInvalid, member.Incarnation)
		}
	}
	if members == nil {
		members = []Member{}
	}
	return json.Marshal(evidenceV1{
		Format:          evidenceFormatV1,
		SelectorVersion: SelectorVersionV1,
		ResolverVersion: ResolverVersionV1,
		Target:          target,
		Count:           len(members),
		Members:         members,
	})
}

// EvidenceDigestV1 hashes precisely the v1 canonical bytes.
func EvidenceDigestV1(target Descriptor, members []Member) (string, error) {
	data, err := CanonicalEvidenceV1(target, members)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data)), nil
}
