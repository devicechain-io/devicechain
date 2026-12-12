// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-microservice/rdb"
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
	FleetLineFacetInvalid     = "FACET_VALUE_INVALID"
)

func validateFleetFacetInput(in *FleetFacetsSetIntent, canonical FleetFacetsSetIntent) error {
	if in.Key != strings.TrimSpace(in.Key) {
		return fleetErr(FleetCodeInvalidRequest, "facetsSet.key must not have leading or trailing whitespace")
	}
	if strings.ContainsRune(in.Key, 0) {
		return fleetErr(FleetCodeInvalidRequest, "facet key must not contain NUL")
	}
	if strings.ContainsRune(in.Value, 0) {
		return fleetErr(FleetCodeInvalidRequest, "facet value must not contain NUL")
	}
	// The shared normalizer has a float fallback for integral spellings such as 3.0.
	if AttributeValueType(in.ValueType) == AttributeValueLong && !fleetLongMatches(in.Value, canonical.Value) {
		return fleetErr(FleetCodeInvalidRequest, "facet LONG value cannot be normalized without changing its value; use an exact signed 64-bit integer")
	}
	return nil
}

func fleetLongMatches(raw, canonical string) bool {
	if _, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return true
	}
	if canonical == "0" {
		// The shared normalizer has already checked the syntax. Inspect the
		// significand so exact zero works even with an unrepresentable exponent,
		// while underflow of a nonzero value still fails.
		significand := strings.TrimLeft(raw, "+-")
		exponents := "eE"
		if strings.HasPrefix(significand, "0x") || strings.HasPrefix(significand, "0X") {
			significand = significand[2:]
			exponents = "pP"
		}
		if i := strings.IndexAny(significand, exponents); i >= 0 {
			significand = significand[:i]
		}
		return strings.Trim(significand, "0._") == ""
	}
	exact, ok := new(big.Rat).SetString(raw)
	return ok && exact.IsInt() && exact.Num().String() == canonical
}

// canonicalFleetFacetsSet keeps the original request digest and stored-intent semantics.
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

// previewFleetFacetConfiguration checks the proposed write against each resolved
// device's active configuration and leaves attribute-only values as stored text.
//
// 🔴 IT READS IN BATCHES, NOT PER DEVICE. A bulk change may name up to the target ceiling of
// devices, and a per-device preview costs a declaration walk (device, type, profile, version)
// and a document read each: tens of thousands of sequential queries inside one request's
// deadline. The declaration depends only on the device type, so it is resolved once per type;
// a device whose declaration does not carry the key is attribute-only and needs nothing more;
// the others' SHARED attributes are read a chunk of devices at a time. The verdict for each
// device is the one previewConfigurationAttribute gives, and the first refused line in plan
// order is the one reported.
func previewFleetFacetConfiguration(db *gorm.DB, intent FleetFacetsSetIntent, lines []FleetPlanLine) error {
	if !configurationScopeEligible("device", string(AttributeScopeShared)) {
		return nil
	}
	var ids []uint
	for _, line := range lines {
		if line.TargetId != nil {
			ids = append(ids, *line.TargetId)
		}
	}
	typeOf := make(map[uint]uint, len(ids))
	for start := 0; start < len(ids); start += rdb.MaxLookupKeys {
		var devs []Device
		if err := db.Select("id", "device_type_id").Where("id IN ?", ids[start:min(start+rdb.MaxLookupKeys, len(ids))]).
			Find(&devs).Error; err != nil {
			return err
		}
		for _, d := range devs {
			typeOf[d.ID] = d.DeviceTypeId
		}
	}
	declarations := map[uint][]ConfigurationKey{}
	var configured []uint
	for _, id := range ids {
		typeId, ok := typeOf[id]
		if !ok {
			// Resolved by the plan in this request; gone now. Posting reports it per line.
			continue
		}
		declared, seen := declarations[typeId]
		if !seen {
			var err error
			if declared, _, err = activeConfigurationDeclarationOfType(db, typeId); err != nil {
				return err
			}
			declarations[typeId] = declared
		}
		if slices.ContainsFunc(declared, func(k ConfigurationKey) bool { return k.Key == intent.Key }) {
			configured = append(configured, id)
		}
	}
	others := make(map[uint][]*EntityAttribute, len(configured))
	for start := 0; start < len(configured); start += rdb.MaxLookupKeys {
		var attrs []*EntityAttribute
		if err := db.Where("entity_type = ? AND scope = ? AND attr_key <> ? AND entity_id IN ?", "device",
			string(AttributeScopeShared), intent.Key, configured[start:min(start+rdb.MaxLookupKeys, len(configured))]).
			Find(&attrs).Error; err != nil {
			return err
		}
		for _, a := range attrs {
			others[a.EntityId] = append(others[a.EntityId], a)
		}
	}
	isConfigured := make(map[uint]bool, len(configured))
	for _, id := range configured {
		isConfigured[id] = true
	}
	for _, line := range lines {
		if line.TargetId == nil || !isConfigured[*line.TargetId] {
			continue
		}
		id := *line.TargetId
		attr := &EntityAttribute{EntityType: "device", EntityId: id, Scope: string(AttributeScopeShared), AttrKey: intent.Key,
			ValueType: intent.ValueType, Value: sql.NullString{String: intent.Value, Valid: true}}
		doc, err := BuildConfigurationDocument(declarations[typeOf[id]], append(others[id], attr))
		if err == nil {
			err = validateConfigurationWrite(doc, intent.Key, true)
		}
		if err == nil {
			continue
		}
		var refusal *ConfigurationRefusal
		if !errors.As(err, &refusal) {
			return err
		}
		if refusal.Code == CodeConfigurationValueType && AttributeValueType(intent.ValueType) == AttributeValueJson {
			if _, err := canonicalConfigurationValue(intent.ValueType, intent.ValueType, intent.Value); err != nil {
				return fleetErr(FleetCodeInvalidRequest, "facet JSON numbers must fit in finite double precision when used in device configuration")
			}
		}
		return fleetErr(refusal.Code, "device at ordinal %d: %s", line.Ordinal, refusal.Message)
	}
	return nil
}

func fleetFacetHasNUL(intent FleetFacetsSetIntent) bool {
	return strings.ContainsRune(intent.Key, 0) || strings.ContainsRune(intent.Value, 0)
}

// Posting calls this under the same declaration lock as the facet import.
func fleetFacetDeclarationOn(tx *gorm.DB, intent FleetFacetsSetIntent) (*fleetDecision, error) {
	// Admission refuses a NUL now, but a build before that check could seal one. PostgreSQL
	// cannot store it in text, so every attempt would fail the same way and the line would
	// retry until the operation paused. Refuse the line instead: no retry can make it writable.
	if fleetFacetHasNUL(intent) {
		return &fleetDecision{FleetPostingRefused, FleetLineFacetInvalid, "the approved facet key or value contains NUL, which cannot be stored"}, nil
	}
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
