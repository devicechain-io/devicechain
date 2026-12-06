// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/semantic"
	"github.com/devicechain-io/dc-microservice/semantic/capability"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// ProfileCapabilityBindingInput binds a semantic term to a concrete profile endpoint.
type ProfileCapabilityBindingInput struct {
	Capability  string
	Role        capability.Role
	EndpointKey string
	Unit        *string
}

// ProfileCapabilityBinding is the durable draft and published binding representation.
type ProfileCapabilityBinding struct {
	CapabilityIRI string          `json:"capabilityIri"`
	Role          capability.Role `json:"role"`
	EndpointKey   string          `json:"endpointKey"`
	EndpointKind  string          `json:"endpointKind"`
	ValueType     string          `json:"valueType"`
	Unit          string          `json:"unit"`
	PackID        string          `json:"packId"`
	PackVersion   string          `json:"packVersion"`
}

// ProfileCapabilityDraft encodes the draft revision and the full replacement list
// together so even clearing the list advances the revision.
type ProfileCapabilityDraft struct {
	Revision int32                      `json:"revision"`
	Bindings []ProfileCapabilityBinding `json:"bindings"`
}

func (p *DeviceProfile) CapabilityDraft() (ProfileCapabilityDraft, error) {
	var draft ProfileCapabilityDraft
	if p.CapabilityBindingDraft == nil {
		return draft, nil
	}
	if err := json.Unmarshal(*p.CapabilityBindingDraft, &draft); err != nil {
		return draft, capabilityError(capability.ProfileBindingInvalid, "invalid stored draft: %v", err)
	}
	if draft.Revision <= 0 {
		return draft, capabilityError(capability.ProfileBindingInvalid, "invalid stored draft revision")
	}
	return draft, nil
}

func capabilityError(code capability.Refusal, format string, args ...any) error {
	return &SemanticError{Field: "capabilityBindings", Code: string(code),
		Err: fmt.Errorf("%w: %s", code, fmt.Sprintf(format, args...))}
}

func (api *Api) SetDeviceProfileCapabilityBindings(ctx context.Context, token string, expectedRevision int32, inputs []ProfileCapabilityBindingInput) (*DeviceProfile, error) {
	if !api.ProfileCapabilitiesEnabled {
		return nil, capabilityError(capability.DependencyUnavailable, "profile capability authoring is disabled")
	}
	if len(inputs) > maxProfileCapabilityBindings {
		return nil, capabilityError(capability.ProfileBindingInvalid, "at most %d bindings may be declared", maxProfileCapabilityBindings)
	}
	profile, err := api.deviceProfileByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Publish and rollback take the same tenant lock before the profile row.
		if err := lockTenantCreates(tx, profile.TenantId, "active_rules"); err != nil {
			return err
		}
		locked, err := lockProfile(tx, profile.ID)
		if err != nil {
			return err
		}
		profile = locked
		draft, err := profile.CapabilityDraft()
		if err != nil {
			return err
		}
		if draft.Revision != expectedRevision {
			return conflict.New("profile capability binding draft changed; read it and retry")
		}
		if draft.Revision == math.MaxInt32 {
			return capabilityError(capability.ProfileBindingInvalid, "draft revision limit reached")
		}
		bindings := []ProfileCapabilityBinding{}
		if len(inputs) > 0 {
			config, err := profile.ConfigurationKeys()
			if err != nil {
				return err
			}
			var metrics []*MetricDefinition
			if err := tx.Where("device_profile_id = ?", profile.ID).Find(&metrics).Error; err != nil {
				return err
			}
			tc, err := profileCapabilityContext(tx)
			if err != nil {
				return err
			}
			bindings, err = resolveProfileBindings(tc, &ProfileSnapshot{Configuration: config, Metrics: metrics}, inputs)
			if err != nil {
				return err
			}
		}
		raw, err := json.Marshal(ProfileCapabilityDraft{Revision: draft.Revision + 1, Bindings: bindings})
		if err != nil {
			return err
		}
		doc := datatypes.JSON(raw)
		if err := rdb.AdvancingFrom(tx, profile.UpdatedAt).Model(profile).Update("capability_binding_draft", doc).Error; err != nil {
			return err
		}
		profile.CapabilityBindingDraft = &doc
		return nil
	})
	if err != nil {
		return nil, err
	}
	return profile, nil
}

const maxProfileCapabilityBindings = 32

func profileCapabilityContext(tx *gorm.DB) (semantic.TenantContext, error) {
	row, err := readTenantSemanticContext(tx)
	if err != nil {
		return semantic.TenantContext{}, err
	}
	return tenantContextOf(row)
}

func resolveProfileBindings(tc semantic.TenantContext, snap *ProfileSnapshot, inputs []ProfileCapabilityBindingInput) ([]ProfileCapabilityBinding, error) {
	out := make([]ProfileCapabilityBinding, 0, len(inputs))
	type bindingIdentity struct {
		iri  semantic.IRI
		role capability.Role
	}
	seen := make(map[bindingIdentity]bool, len(inputs))
	for _, in := range inputs {
		if !in.Role.Valid() {
			return nil, capabilityError(capability.ProfileBindingInvalid, "unsupported role %q", in.Role)
		}
		iri, err := deviceSemanticRegistry().Expand(in.Capability, tc)
		if err != nil {
			return nil, capabilityError(capability.VocabularyUnavailable, "%v", err)
		}
		def, ok := capability.BuiltinV1(string(iri), in.Role)
		if !ok {
			return nil, capabilityError(capability.ProfileBindingInvalid, "%q does not define role %q", iri, in.Role)
		}
		id := bindingIdentity{iri: iri, role: in.Role}
		if seen[id] {
			return nil, capabilityError(capability.ProfileBindingInvalid, "duplicate capability %q and role %q", iri, in.Role)
		}
		seen[id] = true
		valueType, endpointUnit := capabilityEndpoint(snap, in.Role, in.EndpointKey)
		if valueType == "" || valueType != def.ValueType {
			return nil, capabilityError(capability.ProfileBindingInvalid, "%s %q must be declared as %s", def.EndpointKind, in.EndpointKey, def.ValueType)
		}
		if (endpointUnit.Valid && endpointUnit.String != def.Unit) || (in.Unit != nil && *in.Unit != def.Unit) {
			return nil, capabilityError(capability.ProfileBindingInvalid, "%s %q requires canonical unit %q", def.EndpointKind, in.EndpointKey, def.Unit)
		}
		out = append(out, ProfileCapabilityBinding{CapabilityIRI: string(iri), Role: in.Role,
			EndpointKey: in.EndpointKey, EndpointKind: def.EndpointKind, ValueType: valueType, Unit: def.Unit,
			PackID: capability.LightingPackID, PackVersion: capability.LightingPackVersion})
	}
	return out, nil
}

func capabilityEndpoint(snap *ProfileSnapshot, role capability.Role, key string) (string, sql.NullString) {
	switch role {
	case capability.Setpoint:
		for _, decl := range snap.Configuration {
			if decl.Key == key {
				return decl.ValueType, sql.NullString{}
			}
		}
	case capability.Measure:
		for _, metric := range snap.Metrics {
			if metric != nil && metric.MetricKey == key {
				return metric.DataType, metric.Unit
			}
		}
	}
	return "", sql.NullString{}
}

func validateStoredProfileBindings(tc semantic.TenantContext, snap *ProfileSnapshot) error {
	if len(snap.CapabilityBindings) > maxProfileCapabilityBindings {
		return capabilityError(capability.ProfileBindingInvalid, "too many stored bindings")
	}
	inputs := make([]ProfileCapabilityBindingInput, 0, len(snap.CapabilityBindings))
	for _, b := range snap.CapabilityBindings {
		inputs = append(inputs, ProfileCapabilityBindingInput{
			Capability: b.CapabilityIRI, Role: b.Role, EndpointKey: b.EndpointKey, Unit: &b.Unit,
		})
	}
	want, err := resolveProfileBindings(tc, snap, inputs)
	if err != nil {
		return err
	}
	if !slices.Equal(want, snap.CapabilityBindings) {
		return capabilityError(capability.ProfileBindingInvalid, "stored endpoint or vocabulary provenance is inconsistent")
	}
	return nil
}

func validateActiveProfileBindings(tx *gorm.DB, snap *ProfileSnapshot) error {
	if len(snap.CapabilityBindings) == 0 {
		return nil
	}
	tc, err := profileCapabilityContext(tx)
	if err != nil {
		return err
	}
	return validateStoredProfileBindings(tc, snap)
}

// countLiveProfileBindings only runs when the tenant removes the lighting pack.
// Published history retains its original provenance and is excluded.
func countLiveProfileBindings(tx *gorm.DB) (int, error) {
	var profiles []DeviceProfile
	if err := tx.Select("capability_binding_draft").Where("capability_binding_draft IS NOT NULL").Find(&profiles).Error; err != nil {
		return 0, err
	}
	count := 0
	for _, profile := range profiles {
		draft, err := profile.CapabilityDraft()
		if err != nil {
			return 0, err
		}
		count += len(draft.Bindings)
	}
	var versions []DeviceProfileVersion
	if err := tx.Select("device_profile_versions.snapshot").Joins(`JOIN device_profiles p
		ON p.id = device_profile_versions.device_profile_id AND p.active_version = device_profile_versions.version
		AND p.tenant_id = device_profile_versions.tenant_id AND p.deleted_at IS NULL`).Find(&versions).Error; err != nil {
		return 0, err
	}
	for _, version := range versions {
		snap, err := parseProfileSnapshot(version.Snapshot)
		if err != nil {
			return 0, capabilityError(capability.ProfileBindingInvalid, "invalid published snapshot: %v", err)
		}
		count += len(snap.CapabilityBindings)
	}
	return count, nil
}

// PublishedCapabilityBindings checks frozen bindings against their own version's
// declarations. Historical reads use the recorded vocabulary, even after disablement.
func PublishedCapabilityBindings(snapshot datatypes.JSON) ([]ProfileCapabilityBinding, error) {
	snap, err := parseProfileSnapshot(snapshot)
	if err != nil {
		return nil, capabilityError(capability.ProfileBindingInvalid, "invalid published snapshot: %v", err)
	}
	tc := semantic.TenantContext{EnabledPacks: []string{capability.LightingPackID}}
	if err := validateStoredProfileBindings(tc, snap); err != nil {
		return nil, err
	}
	return snap.CapabilityBindings, nil
}

type DeviceCapabilityDiscovery struct {
	ProfileToken   string
	ProfileVersion int32
	Bindings       []ProfileCapabilityBinding
}

// DiscoverDeviceCapabilities resolves the device's currently active profile
// version and bindings in a single tenant-local read.
func (api *Api) DiscoverDeviceCapabilities(ctx context.Context, token string) (*DeviceCapabilityDiscovery, error) {
	_, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}
	var row struct {
		ProfileToken  string
		ActiveVersion sql.NullInt32
		VersionID     sql.NullInt64
		Snapshot      datatypes.JSON
	}
	// The model query injects the tenant predicate on devices; every joined table also
	// equates its tenant column, so the statement is tenant-safe by the query itself
	// (hack/check-raw-joins.sh).
	err := api.RDB.DB(ctx).Model(&Device{}).
		Select("device_profiles.token AS profile_token, device_profiles.active_version AS active_version, "+
			"device_profile_versions.id AS version_id, device_profile_versions.snapshot AS snapshot").
		Joins("JOIN device_types ON device_types.id = devices.device_type_id AND device_types.tenant_id = devices.tenant_id "+
			"AND device_types.deleted_at IS NULL").
		Joins("JOIN device_profiles ON device_profiles.id = device_types.profile_id AND device_profiles.tenant_id = device_types.tenant_id "+
			"AND device_profiles.deleted_at IS NULL").
		Joins("LEFT JOIN device_profile_versions ON device_profile_versions.device_profile_id = device_profiles.id "+
			"AND device_profile_versions.version = device_profiles.active_version "+
			"AND device_profile_versions.tenant_id = device_profiles.tenant_id AND device_profile_versions.deleted_at IS NULL").
		Where("devices.token = ?", token).
		Scan(&row).Error
	if err != nil || !row.ActiveVersion.Valid {
		return nil, err
	}
	if !row.VersionID.Valid {
		return nil, capabilityError(capability.ProfileBindingInvalid, "active profile version is missing")
	}
	bindings, err := PublishedCapabilityBindings(row.Snapshot)
	if err != nil {
		return nil, err
	}
	return &DeviceCapabilityDiscovery{ProfileToken: row.ProfileToken, ProfileVersion: row.ActiveVersion.Int32, Bindings: bindings}, nil
}
