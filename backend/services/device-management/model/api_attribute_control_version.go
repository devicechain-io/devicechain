// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type attributeControlVersion struct {
	at          time.Time
	incarnation rdb.TenantIncarnation
	present     bool
	generation  int64
	epoch       int64
	protocol    int32
	inputs      int64
	markers     []attributeScopeMarker
	memberships []uint
}

type attributeScopeMarker struct {
	ID              uint
	GroupToken      string
	SelectorVersion int32
	FacetKey        string
}

func (v attributeControlVersion) matches(other attributeControlVersion) bool {
	return v.incarnation.Known && other.incarnation.Known && v.incarnation.Epoch.Equal(other.incarnation.Epoch) &&
		!other.at.Before(v.at) && v.present == other.present && v.generation == other.generation &&
		v.epoch == other.epoch && v.protocol == other.protocol && v.inputs == other.inputs &&
		slices.Equal(v.markers, other.markers) && slices.Equal(v.memberships, other.memberships)
}

func readAttributeControlVersion(tx *gorm.DB, tenant string) (attributeControlVersion, *ControlClaimHead, error) {
	var v attributeControlVersion
	var err error
	v.at, err = controlClaimNow(tx)
	if err != nil {
		return v, nil, err
	}
	v.incarnation, err = controljournal.EvidenceIncarnation(tx, tenant, v.at)
	if err != nil {
		return v, nil, err
	}
	var heads []ControlClaimHead
	if err := tx.Select("generation", "coverage_epoch", "required_protocol").Limit(1).Find(&heads).Error; err != nil || len(heads) == 0 {
		return v, nil, err
	}
	head := &heads[0]
	v.present, v.generation, v.epoch, v.protocol = true, head.Generation, head.CoverageEpoch, head.RequiredProtocol
	return v, head, nil
}

func (v *attributeControlVersion) readScopes(tx *gorm.DB, id uint, scopes []string) error {
	if len(scopes) == 0 {
		return nil
	}
	pairs := make([][]any, 0, len(scopes))
	for _, scope := range scopes {
		token, version, _ := parseControlGroupScopeRef(scope)
		pairs = append(pairs, []any{token, version})
	}
	// Registration tears down the old marker rows before rebuilding, including on old
	// pods. Comparing row identities detects a teardown/rebuild with the same keys.
	if err := tx.Model(&EntityGroupFacetRef{}).Select("id", "group_token", "selector_version", "facet_key").
		Where("member_type = ? AND (group_token, selector_version) IN ?", "device", pairs).
		Order("id").Find(&v.markers).Error; err != nil {
		return err
	}
	// The add-only enrollment repair can insert a membership without recreating markers.
	if err := tx.Model(&EntityGroupMembership{}).Where("entity_type = ? AND entity_id = ? AND (group_token, selector_version) IN ?",
		"device", id, pairs).Order("id").Pluck("id", &v.memberships).Error; err != nil {
		return err
	}
	keys := make([]string, 0, len(v.markers))
	for _, marker := range v.markers {
		keys = append(keys, marker.FacetKey)
	}
	if len(keys) == 0 {
		return nil
	}
	// The existing sequence advances on every SHARED mutation, including UNSET, in
	// the same transaction as membership. Restrict it to selector inputs so a write
	// to an unrelated configuration key does not invalidate its own proof.
	return tx.Model(&AttributeGeneration{}).Select("COALESCE(MAX(generation), 0)").
		Where("device_id = ? AND scope = ? AND attr_key IN ?", id, "SHARED", keys).Scan(&v.inputs).Error
}

// An old writer can leave an incomplete reverse index. Missing selector inputs
// make the remaining markers insufficient to certify membership for that scope.
func (v attributeControlVersion) scopeComplete(tx *gorm.DB, api *Api, scope string) (bool, error) {
	token, version, _ := parseControlGroupScopeRef(scope)
	_, _, keys, err := api.loadGroupVersionForScoping(tx.Statement.Context, tx, token, version)
	if err != nil {
		return false, err
	}
	for _, key := range keys {
		if !slices.ContainsFunc(v.markers, func(marker attributeScopeMarker) bool {
			return marker.GroupToken == token && marker.SelectorVersion == version && marker.FacetKey == key
		}) {
			return false, nil
		}
	}
	return len(keys) != 0, nil
}
