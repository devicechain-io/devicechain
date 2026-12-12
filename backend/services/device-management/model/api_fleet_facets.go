// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"strings"

	"gorm.io/gorm"
)

// FleetFacetsSetIntent sets one declared SHARED device facet. The expected type
// seals the interpretation of the value into the contract before any target is read.
type FleetFacetsSetIntent struct {
	Key       string `json:"key"`
	ValueType string `json:"valueType"`
	Value     string `json:"value"`
}

const (
	FleetLineFacetUndeclared  = "FACET_UNDECLARED"
	FleetLineFacetNotWritable = "FACET_NOT_WRITABLE"
	FleetLineFacetTypeChanged = "FACET_TYPE_CHANGED"
	FleetLineFacetUnchanged   = "FACET_UNCHANGED"
)

func normalizeFleetFacetsSet(in FleetFacetsSetIntent) (FleetFacetsSetIntent, error) {
	in.Key = strings.TrimSpace(in.Key)
	if in.Key == "" || len(in.Key) > MaxAttributeKeyBytes {
		return in, fleetErr(FleetCodeInvalidRequest, "facetsSet.key must be 1-%d bytes", MaxAttributeKeyBytes)
	}
	if !AttributeValueType(in.ValueType).Valid() {
		return in, fleetErr(FleetCodeInvalidRequest, "facetsSet.valueType %q is not a value type", in.ValueType)
	}
	if err := checkBytes("facet value", in.Value, MaxAttributeValueBytes); err != nil {
		return in, fleetErr(FleetCodeInvalidRequest, "%s", err)
	}
	value, err := normalizeFacetValue(in.ValueType, in.Value)
	if err != nil {
		return in, fleetErr(FleetCodeInvalidRequest, "%s", err)
	}
	if err := checkBytes("facet value", value, MaxAttributeValueBytes); err != nil {
		return in, fleetErr(FleetCodeInvalidRequest, "%s", err)
	}
	in.Value = value
	return in, nil
}

func fleetFacetsIntentFrom(raw string) (FleetFacetsSetIntent, error) {
	var intent FleetFacetsSetIntent
	if err := json.Unmarshal([]byte(raw), &intent); err != nil {
		return intent, err
	}
	return normalizeFleetFacetsSet(intent)
}

// Posting calls this under the same declaration lock as the facet import.
func fleetFacetDeclarationOn(tx *gorm.DB, intent FleetFacetsSetIntent) (*fleetDecision, error) {
	facet, err := writableFacetOn(tx, "device", intent.Key)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return &fleetDecision{FleetPostingRefused, FleetLineFacetUndeclared, "the facet is not declared for devices"}, nil
	case errors.Is(err, errFacetNotWritable):
		return &fleetDecision{FleetPostingRefused, FleetLineFacetNotWritable, err.Error()}, nil
	case err != nil:
		return nil, err
	case facet.ValueType != intent.ValueType:
		return &fleetDecision{FleetPostingRefused, FleetLineFacetTypeChanged, "the declared facet type differs from the approved intent"}, nil
	default:
		return nil, nil
	}
}
