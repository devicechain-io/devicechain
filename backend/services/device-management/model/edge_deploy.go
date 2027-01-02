// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const edgeRulesKey = "edgeRulesV1"

var (
	errEdgeReserved = errors.New("use local alarm deployment to change edgeRulesV1")
	errEdgeChanged  = errors.New("local alarm selection changed or unavailable")
	errEdgeSupport  = errors.New("gateway has no fresh local alarm capability")
)

// EdgeCompiler is the trusted adapter to edgerules.Explain. Return the serialized
// definitions in request order only on complete acceptance. Event processing
// imports our contract. Keep its compiler out of the model's module dependencies.
type EdgeCompiler func(context.Context, []contract.EdgePair, map[string]contract.EdgeProfile) ([]json.RawMessage, error)

type edgeUnit struct {
	ID, Replacement, ProfileID uint
	Profile                    string
}

type edgeDeployment struct {
	Tenant, Gateway string
	Units           map[string]edgeUnit
	Pairs           []contract.EdgePair
	profiles        map[string]contract.EdgeProfile
	definitions     []json.RawMessage
}

type edgePlan struct {
	edgeDeployment
	Installation, Epoch string
	Generation          int64
	Definitions         []json.RawMessage
	Digest              string `json:",omitempty"`
}

// DeployEdgeRules replaces the whole selection. Redeploying earlier choices
// validates them again and advances the generation even on identical inputs.
func (api *Api) DeployEdgeRules(ctx context.Context, gateway string, pairs []contract.EdgePair) error {
	if len(pairs) == 0 || len(pairs) > contract.MaxEdgePairs {
		return errEdgeChanged
	}
	return api.writeEdgeRules(ctx, gateway, slices.Clone(pairs))
}

// DisableEdgeRules pins an explicit empty plan even when a former child is gone.
func (api *Api) DisableEdgeRules(ctx context.Context, gateway string) error {
	return api.writeEdgeRules(ctx, gateway, []contract.EdgePair{})
}

func (api *Api) writeEdgeRules(ctx context.Context, gateway string, pairs []contract.EdgePair) error {
	tenant, err := api.edgeAuthority(ctx)
	if err != nil {
		return err
	}
	// Resolve once outside the attribute retry loop. Even a retry after a
	// deadlock must keep the original device and publication identities.
	want := edgeDeployment{Tenant: tenant, Gateway: gateway, Pairs: pairs}
	tokens := []string{gateway}
	for _, pair := range pairs {
		tokens = append(tokens, pair.Child)
	}
	var devices []*Device
	db := api.RDB.DB(ctx)
	if err := rdb.FindByKeys(db.Preload("DeviceType.Profile"), &devices, "token", tokens); err != nil {
		return err
	}
	want.Units, err = edgeUnits(db, devices)
	if err != nil {
		return err
	}
	if err := api.compileEdgeSelection(ctx, &want); err != nil {
		return err
	}
	_, err = api.setEntityAttribute(ctx, &EntityAttributeSetRequest{
		EntityType: string(entity.TypeDevice), Entity: gateway, Scope: string(AttributeScopeShared),
		AttrKey: edgeRulesKey, ValueType: string(AttributeValueJson),
	}, &want)
	return err
}

// Finish the read snapshot before contacting the compiler. A slow peer must
// never hold device locks or a pool connection. Keep these inputs across retries
// and compare the entire frozen selection under lock, even on renewal. A profile
// version label alone cannot prove that the compiler saw the same contents.
func (api *Api) compileEdgeSelection(ctx context.Context, want *edgeDeployment) error {
	if len(want.Pairs) == 0 {
		return nil
	}
	if api.CompileEdgeRules == nil {
		return errEdgeSupport
	}
	profiles, err := api.EdgeProfiles(ctx, want.Pairs)
	if err != nil {
		return err
	}
	if _, found := profiles[want.Gateway]; found {
		return errEdgeChanged
	}
	defs, err := api.CompileEdgeRules(ctx, want.Pairs, profiles)
	if err != nil {
		return err
	}
	if len(defs) != len(want.Pairs) {
		return errEdgeChanged
	}
	want.profiles, want.definitions = profiles, defs
	return nil
}

func edgeUnits(tx *gorm.DB, devices []*Device) (map[string]edgeUnit, error) {
	units := make(map[string]edgeUnit, len(devices))
	for _, d := range devices {
		replacement, err := latestReportingUnit(tx, d.ID)
		if err != nil {
			return nil, err
		}
		pin := edgeUnit{ID: d.ID, Replacement: replacement.ID}
		if d.DeviceType != nil && d.DeviceType.Profile != nil && d.DeviceType.Profile.ActiveVersion.Valid {
			p := d.DeviceType.Profile
			pin.ProfileID = p.ID
			pin.Profile = fmt.Sprintf("%s@%d", p.Token, p.ActiveVersion.Int32)
		}
		units[d.Token] = pin
	}
	return units, nil
}

func (api *Api) lockedEdgePlan(tx *gorm.DB, id uint, want *edgeDeployment) (*edgePlan, error) {
	if id == 0 || want.Units[want.Gateway].ID != id || len(want.Units) > len(want.Pairs)+1 {
		return nil, errEdgeChanged
	}
	ids := make([]uint, 0, len(want.Units))
	for _, pin := range want.Units {
		ids = append(ids, pin.ID)
	}
	// One lock order independent of request order, including a gateway
	// created after its children. SHARE freezes adoption and publication.
	share := func(q *gorm.DB) *gorm.DB {
		return q.Order("id").Clauses(clause.Locking{Strength: "SHARE"})
	}
	var devices []*Device
	q := tx.Order("id").Clauses(clause.Locking{Strength: unitLockStrength}).
		Preload("DeviceType", share).Preload("DeviceType.Profile", share)
	if err := rdb.FindByKeys(q, &devices, "id", ids); err != nil {
		return nil, err
	}
	units, err := edgeUnits(tx, devices)
	if err != nil {
		return nil, err
	}
	if !maps.Equal(units, want.Units) {
		return nil, errEdgeChanged
	}
	for _, d := range devices {
		if d.IsDisabled() || d.ID == id && d.GatewayId != nil ||
			d.ID != id && (d.GatewayId == nil || *d.GatewayId != id) {
			return nil, errEdgeChanged
		}
	}
	declared, _, err := activeConfigurationDeclaration(tx, id)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(declared, func(k ConfigurationKey) bool {
		return k.Key == edgeRulesKey && k.ValueType == string(AttributeValueJson)
	}) {
		return nil, errEdgeReserved
	}
	plan := &edgePlan{edgeDeployment: *want, Definitions: []json.RawMessage{}}
	if len(want.Pairs) > 0 {
		profiles := make(map[string]contract.EdgeProfile)
		if err := loadEdgeProfiles(tx, want.Tenant, devices, profiles); err != nil {
			return nil, err
		}
		delete(profiles, want.Gateway)
		for _, pair := range want.Pairs {
			if profiles[pair.Child].ProfileVersionToken == "" {
				return nil, errEdgeChanged
			}
		}
		if !reflect.DeepEqual(profiles, want.profiles) {
			return nil, errEdgeChanged
		}
		plan.Definitions = want.definitions
	}
	report, err := api.FreshEdgeRules(tx, id, 1, time.Now)
	if err != nil {
		return nil, err
	}
	if report == nil {
		return nil, errEdgeSupport
	}
	plan.Installation, plan.Epoch = report.Installation, report.Epoch
	return plan, nil
}

func (p *edgePlan) encode() (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	canonical, err := canonicalConfigurationValue("JSON", "JSON", string(raw))
	if err != nil {
		return "", err
	}
	p.Digest = ConfigurationDigest(canonical)
	raw, err = json.Marshal(p)
	if err != nil {
		return "", err
	}
	if len(raw) > 12<<10 {
		return "", limit.Exceeded("local alarm plan bytes", len(raw), 12<<10)
	}
	return string(raw), nil
}

func (api *Api) buildEdgeRules(ctx context.Context, tx *gorm.DB, id uint, want *edgeDeployment) (string, error) {
	if err := lockDeviceAttributes(ctx, tx, id); err != nil {
		return "", err
	}
	plan, err := api.lockedEdgePlan(tx, id, want)
	if err != nil {
		return "", err
	}
	// The previous attribute generation is serialized by the owner lock.
	// Unrelated keys and ordinary syncs cannot advance this plan.
	last, _, err := attributeGeneration(tx, id, string(AttributeScopeShared), edgeRulesKey)
	if err != nil {
		return "", err
	}
	plan.Generation = last + 1
	return plan.encode()
}

func (api *Api) edgeAuthority(ctx context.Context) (string, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return "", err
	}
	if err := auth.AuthorizeCatalogue(ctx, auth.DeviceRead); err != nil {
		return "", err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return "", core.ErrNoTenant
	}
	c, ok := auth.ClaimsFromContext(ctx)
	if !ok || c.Tenant != tenant || core.IsSystemContext(ctx) {
		return "", auth.ErrForbidden
	}
	if api.EdgeAlarmsWriter == nil {
		return "", errEdgeSupport
	}
	return tenant, nil
}

// CheckEdgeRenewal confirms only the currently desired generation and digest.
// Sync and unrelated configuration writes convey no lease extension.
func (api *Api) CheckEdgeRenewal(ctx context.Context, gateway string, generation int64, digest string) error {
	tenant, err := api.edgeAuthority(ctx)
	if err != nil {
		return err
	}
	id, err := api.deviceIdByToken(ctx, gateway)
	if err != nil {
		return err
	}
	db := api.RDB.DB(ctx)
	latest, err := latestConfigurationRevision(db, id)
	if err != nil {
		return err
	}
	if latest == nil {
		return errEdgeChanged
	}
	doc, err := parseConfigurationDocument(latest.Document)
	if err != nil {
		return err
	}
	var saved edgePlan
	if json.Unmarshal(doc[edgeRulesKey], &saved) != nil || saved.Tenant != tenant || saved.Gateway != gateway ||
		saved.Generation != generation || saved.Digest != digest || len(saved.Pairs) == 0 || len(saved.Pairs) > contract.MaxEdgePairs {
		return errEdgeChanged
	}
	if err := api.compileEdgeSelection(ctx, &saved.edgeDeployment); err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		current, err := api.lockedEdgePlan(tx, id, &saved.edgeDeployment)
		if err != nil {
			return err
		}
		current.Generation = generation
		if _, err := current.encode(); err != nil {
			return err
		}
		if current.Digest != digest {
			return errEdgeChanged
		}
		if err := lockDeviceConfiguration(ctx, tx, id); err != nil {
			return err
		}
		head, err := latestConfigurationRevision(tx, id)
		if err != nil {
			return err
		}
		if head == nil || head.ID != latest.ID || head.Digest != latest.Digest {
			return errEdgeChanged
		}
		return nil
	})
}

// A switch rollback cannot release a generated key to a generic writer.
func enrolledEdgePlan(rows []EntityAttribute) bool {
	for _, row := range rows {
		var plan edgePlan
		if json.Unmarshal([]byte(row.Value.String), &plan) == nil && plan.Digest != "" && plan.Generation > 0 {
			return true
		}
	}
	return false
}
