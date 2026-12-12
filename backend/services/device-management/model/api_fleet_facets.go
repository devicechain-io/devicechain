// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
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
	if in.Key != strings.TrimSpace(in.Key) {
		return in, fleetErr(FleetCodeInvalidRequest, "facetsSet.key must not have leading or trailing whitespace")
	}
	if strings.ContainsRune(in.Value, 0) {
		return in, fleetErr(FleetCodeInvalidRequest, "facet value must not contain NUL")
	}
	normalized, err := canonicalFleetFacetsSet(in)
	if err != nil {
		return in, err
	}
	switch AttributeValueType(in.ValueType) {
	case AttributeValueLong:
		// The shared normalizer has a float fallback for integral spellings such as
		// 3.0. Compare exactly before sealing its result into a bulk-change contract.
		if !fleetLongMatches(in.Value, normalized.Value) {
			return in, fleetErr(FleetCodeInvalidRequest, "facet LONG value cannot be normalized without changing its value; use an exact signed 64-bit integer")
		}
	case AttributeValueJson:
		// A subset of targets may carry this facet in their configuration. Validate
		// their numeric range at admission and preserve the original attribute text.
		if _, err := canonicalConfigurationValue(in.ValueType, in.ValueType, normalized.Value); err != nil {
			return in, fleetErr(FleetCodeInvalidRequest, "facet JSON numbers must fit in finite double precision")
		}
	}
	return normalized, nil
}

func fleetLongMatches(raw, canonical string) bool {
	if _, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return true
	}
	exact, ok := new(big.Rat).SetString(raw)
	return ok && exact.IsInt() && exact.Num().String() == canonical
}

// canonicalFleetFacetsSet also reads operations sealed before the admission checks above.
func canonicalFleetFacetsSet(in FleetFacetsSetIntent) (FleetFacetsSetIntent, error) {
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
	return canonicalFleetFacetsSet(intent)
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
