// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"gorm.io/datatypes"
)

// THE REGISTRY OF CONVERTED FAMILIES.
//
// Every entity whose update mutation carries the platform-wide partial-update
// semantic is declared here, once, and the harness in
// partial_update_harness_test.go drives all of its properties against every one.
// Converting the next family is adding a row here.
//
// 🔴 The `seeded` values in each field list are what the family's seed() must
// actually write. They are not documentation:
// TestPartialUpdate_SeedPopulatesEveryFieldDistinctly reads the row back and fails
// if the two disagree, because a fixture that does not hold what the table claims
// makes "the update preserved it" unobservable.
//
// EVERY family in this service is now converted, deviceProfile included — it was the
// last, and it was last because its payload token was a RENAME channel rather than a
// duplicate identity. That capability moved to renameDeviceProfile rather than being
// dropped, which is what made the conversion legitimate.
//
// The completeness of this list is not left to this comment to enforce.
// TestEveryUpdateTakesADedicatedUpdateRequest reflects over *Api's Update* methods and
// requires each to take a dedicated *UpdateRequest that IS registered here — so a family
// added tomorrow on the full-replace shape, or one quietly deleted from this list, fails
// there whether or not anyone remembers to write it down.
func partialUpdateFamilies() []putest.Family[*Api] {
	return []putest.Family[*Api]{
		deviceTypeFamily(),
		assetTypeFamily(),
		customerTypeFamily(),
		areaTypeFamily(),
		assetFamily(),
		customerFamily(),
		areaFamily(),
		deviceFamily(),
		metricDefinitionFamily(),
		commandDefinitionFamily(),
		maintenanceWindowFamily(),
		suppressionWindowFamily(false),
		suppressionWindowFamily(true),
		detectionRuleFamily(),
		geoFenceFamily(),
		localFrameFamily(),
		entityGroupFamily(),
		deviceCredentialFamily(),
		provisioningProfileFamily(),
		integrationFamily(),
		trustAnchorFamily(),
		entityRelationshipTypeFamily(),
		deviceProfileFamily(),
	}
}

// ─── shared fixture values ─────────────────────────────────────────────────
//
// brandedSeed and memberSeed are the single source for their fixtures: the create
// requests and the field tables both read them, so the "seeded" column cannot drift
// away from what the seed actually wrote.

var brandedSeed = struct {
	Name, Description, ImageUrl, Icon, Bg, Fg, Border, Metadata string
}{
	Name:        "Original name",
	Description: "Original description",
	ImageUrl:    "https://example.invalid/original.png",
	Icon:        "gauge",
	Bg:          "#111111",
	Fg:          "#222222",
	Border:      "#333333",
	Metadata:    `{"fleet":"north"}`,
}

var memberSeed = struct{ Name, Description, Metadata string }{
	Name:        "Original name",
	Description: "Original description",
	Metadata:    `{"fleet":"north"}`,
}

// The two type tokens every typed-member fixture creates: the one the member is
// seeded under, and the one the re-point property moves it to.
const (
	seededTypeToken = "type-a"
	otherTypeToken  = "type-b"
)

// ─── the branded registry types ────────────────────────────────────────────
//
// AssetType, CustomerType and AreaType are the same entity with three names —
// token, name, description, five branding fields, metadata. DeviceType is that
// shape plus a profile reference and two identity facets, so it is declared
// separately rather than through a parameter nobody else would use.

// brandedFields declares the eight shared fields, given accessors that reach them
// on one family's update request. The accessors are what make this type-safe: a
// field renamed on the request is a compile error here, not a silently skipped test.
func brandedFields[R any](
	name, description, imageURL, icon, bg, fg, border, metadata func(*R) *dcgraphql.OptionalString,
) []putest.Field {
	return []putest.Field{
		putest.OptionalStringField("name", brandedSeed.Name, "Renamed", name),
		putest.OptionalStringField("description", brandedSeed.Description, "Rewritten", description),
		putest.OptionalStringField("imageUrl", brandedSeed.ImageUrl, "https://example.invalid/new.png", imageURL),
		putest.OptionalStringField("icon", brandedSeed.Icon, "wrench", icon),
		putest.OptionalStringField("backgroundColor", brandedSeed.Bg, "#aaaaaa", bg),
		putest.OptionalStringField("foregroundColor", brandedSeed.Fg, "#bbbbbb", fg),
		putest.OptionalStringField("borderColor", brandedSeed.Border, "#cccccc", border),
		putest.OptionalStringField("metadata", brandedSeed.Metadata, `{"fleet":"south"}`, metadata),
	}
}

// readBranded is the read half, shared the same way: the eight columns every
// branded registry type stores, read off the embedded rdb structs.
func readBranded(named *namedBrandedRow) map[string]string {
	return map[string]string{
		"name":            nullStr(named.Name),
		"description":     nullStr(named.Description),
		"imageUrl":        nullStr(named.ImageUrl),
		"icon":            nullStr(named.Icon),
		"backgroundColor": nullStr(named.BackgroundColor),
		"foregroundColor": nullStr(named.ForegroundColor),
		"borderColor":     nullStr(named.BorderColor),
		"metadata":        jsonStr(named.Metadata),
	}
}

// seededPropertySchema is the draft property contract the asset-type family seeds,
// and the asset family publishes on both of its types. One STRING property with no
// constraints, so it can be filled, replaced and cleared without any of the harness's
// states colliding with a required-ness or bounds refusal — those are covered by
// their own tests, not by this one.
const seededPropertySchema = `[{"name":"vendor","dataType":"STRING"}]`

func assetTypeFamily() putest.Family[*Api] {
	return putest.Family[*Api]{
		Name:    "assetType",
		Token:   "at-1",
		Migrate: []any{&AssetType{}, &Asset{}, &SemanticContext{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			seedSemanticContext(t, api, ctx)
			if _, err := api.CreateAssetType(ctx, &AssetTypeCreateRequest{
				SemanticTypes: strs(iriStreetlightCabinet),
				Token:         "at-1", Name: strp(brandedSeed.Name), Description: strp(brandedSeed.Description),
				ImageUrl: strp(brandedSeed.ImageUrl), Icon: strp(brandedSeed.Icon),
				BackgroundColor: strp(brandedSeed.Bg), ForegroundColor: strp(brandedSeed.Fg),
				BorderColor: strp(brandedSeed.Border), Metadata: strp(brandedSeed.Metadata),
				PropertySchema: strp(seededPropertySchema),
			}); err != nil {
				t.Fatalf("seed asset type: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.AssetTypesByToken(ctx, []string{"at-1"})
			e := requireOne(t, "asset type", rows, err)
			got := readBranded(&namedBrandedRow{e.NamedEntity, e.BrandedEntity, e.Metadata})
			got["propertySchema"] = jsonStr(e.PropertySchema)
			got["semanticTypes"] = putest.RenderStringList(e.SemanticTypes)
			return got
		},
		NewRequest: func() any { return new(AssetTypeUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateAssetType(ctx, token, req.(*AssetTypeUpdateRequest))
			return err
		},
		Fields: append(brandedFields(
			func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Name },
			func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Description },
			func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalString { return &r.ImageUrl },
			func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Icon },
			func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalString { return &r.BackgroundColor },
			func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalString { return &r.ForegroundColor },
			func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalString { return &r.BorderColor },
			func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata },
		),
			// The draft contract behaves like every other optional document column:
			// omitted keeps it, null withdraws it, a value replaces it wholesale. It is
			// listed here rather than folded into brandedFields because only asset types
			// have one.
			putest.OptionalStringField("propertySchema", seededPropertySchema,
				`[{"name":"vendor","dataType":"STRING"},{"name":"stages","dataType":"INT"}]`,
				func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalString { return &r.PropertySchema }),
			putest.OptionalStringListField("semanticTypes", []string{iriStreetlightCabinet}, []string{iriElectricalMeter},
				func(r *AssetTypeUpdateRequest) *dcgraphql.OptionalStringList { return &r.SemanticTypes }),
		),
	}
}

func customerTypeFamily() putest.Family[*Api] {
	return putest.Family[*Api]{
		Name:    "customerType",
		Token:   "ct-1",
		Migrate: []any{&CustomerType{}, &Customer{}, &IssuedCustomerToken{}, &SemanticContext{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			seedSemanticContext(t, api, ctx)
			if _, err := api.CreateCustomerType(ctx, &CustomerTypeCreateRequest{
				SemanticTypes: strs(iriPublicAdmin),
				Token:         "ct-1", Name: strp(brandedSeed.Name), Description: strp(brandedSeed.Description),
				ImageUrl: strp(brandedSeed.ImageUrl), Icon: strp(brandedSeed.Icon),
				BackgroundColor: strp(brandedSeed.Bg), ForegroundColor: strp(brandedSeed.Fg),
				BorderColor: strp(brandedSeed.Border), Metadata: strp(brandedSeed.Metadata),
			}); err != nil {
				t.Fatalf("seed customer type: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.CustomerTypesByToken(ctx, []string{"ct-1"})
			e := requireOne(t, "customer type", rows, err)
			got := readBranded(&namedBrandedRow{e.NamedEntity, e.BrandedEntity, e.Metadata})
			got["semanticTypes"] = putest.RenderStringList(e.SemanticTypes)
			return got
		},
		NewRequest: func() any { return new(CustomerTypeUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateCustomerType(ctx, token, nil, req.(*CustomerTypeUpdateRequest))
			return err
		},
		Fields: append(brandedFields(
			func(r *CustomerTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Name },
			func(r *CustomerTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Description },
			func(r *CustomerTypeUpdateRequest) *dcgraphql.OptionalString { return &r.ImageUrl },
			func(r *CustomerTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Icon },
			func(r *CustomerTypeUpdateRequest) *dcgraphql.OptionalString { return &r.BackgroundColor },
			func(r *CustomerTypeUpdateRequest) *dcgraphql.OptionalString { return &r.ForegroundColor },
			func(r *CustomerTypeUpdateRequest) *dcgraphql.OptionalString { return &r.BorderColor },
			func(r *CustomerTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata },
		),
			putest.OptionalStringListField("semanticTypes", []string{iriPublicAdmin}, []string{iriDistrict},
				func(r *CustomerTypeUpdateRequest) *dcgraphql.OptionalStringList { return &r.SemanticTypes }),
		),
	}
}

func areaTypeFamily() putest.Family[*Api] {
	return putest.Family[*Api]{
		Name:    "areaType",
		Token:   "art-1",
		Migrate: []any{&AreaType{}, &Area{}, &SemanticContext{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			seedSemanticContext(t, api, ctx)
			if _, err := api.CreateAreaType(ctx, &AreaTypeCreateRequest{
				SemanticTypes: strs(iriDistrict),
				Token:         "art-1", Name: strp(brandedSeed.Name), Description: strp(brandedSeed.Description),
				ImageUrl: strp(brandedSeed.ImageUrl), Icon: strp(brandedSeed.Icon),
				BackgroundColor: strp(brandedSeed.Bg), ForegroundColor: strp(brandedSeed.Fg),
				BorderColor: strp(brandedSeed.Border), Metadata: strp(brandedSeed.Metadata),
			}); err != nil {
				t.Fatalf("seed area type: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.AreaTypesByToken(ctx, []string{"art-1"})
			e := requireOne(t, "area type", rows, err)
			got := readBranded(&namedBrandedRow{e.NamedEntity, e.BrandedEntity, e.Metadata})
			got["semanticTypes"] = putest.RenderStringList(e.SemanticTypes)
			return got
		},
		NewRequest: func() any { return new(AreaTypeUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateAreaType(ctx, token, req.(*AreaTypeUpdateRequest))
			return err
		},
		Fields: append(brandedFields(
			func(r *AreaTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Name },
			func(r *AreaTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Description },
			func(r *AreaTypeUpdateRequest) *dcgraphql.OptionalString { return &r.ImageUrl },
			func(r *AreaTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Icon },
			func(r *AreaTypeUpdateRequest) *dcgraphql.OptionalString { return &r.BackgroundColor },
			func(r *AreaTypeUpdateRequest) *dcgraphql.OptionalString { return &r.ForegroundColor },
			func(r *AreaTypeUpdateRequest) *dcgraphql.OptionalString { return &r.BorderColor },
			func(r *AreaTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata },
		),
			putest.OptionalStringListField("semanticTypes", []string{iriDistrict}, []string{iriPublicAdmin},
				func(r *AreaTypeUpdateRequest) *dcgraphql.OptionalStringList { return &r.SemanticTypes }),
		),
	}
}

// ─── the typed members: Asset, Customer, Area ──────────────────────────────
//
// Name, description, metadata and a REQUIRED reference to their type. The
// reference is where they differ from the branded types in more than naming: its
// column is NOT NULL, so a null on it is refused rather than honoured, and the
// harness asserts that refusal in place of the clearing property.

func memberFields[R any](refName string,
	name, description, metadata, typeToken func(*R) *dcgraphql.OptionalString,
) []putest.Field {
	return []putest.Field{
		putest.OptionalStringField("name", memberSeed.Name, "Renamed", name),
		putest.OptionalStringField("description", memberSeed.Description, "Rewritten", description),
		putest.OptionalStringField("metadata", memberSeed.Metadata, `{"fleet":"south"}`, metadata),
		putest.RequiredRefField(refName, seededTypeToken, otherTypeToken, typeToken),
	}
}

func readMember(named *namedRow, refName, refToken string) map[string]string {
	return map[string]string{
		"name":        nullStr(named.Name),
		"description": nullStr(named.Description),
		"metadata":    jsonStr(named.Metadata),
		refName:       refToken,
	}
}

func assetFamily() putest.Family[*Api] {
	return putest.Family[*Api]{
		Name:    "asset",
		Token:   "a-1",
		Migrate: []any{&AssetType{}, &Asset{}, &AssetTypeVersion{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			// BOTH types declare AND PUBLISH the same contract. Publishing is what makes
			// properties settable at all, and giving both types the same one is what lets
			// the retype field move the asset between them without its already-stored
			// properties becoming undeclared in the destination — that refusal is real and
			// has its own test; here it would only be a fixture fighting the harness.
			for _, tok := range []string{seededTypeToken, otherTypeToken} {
				if _, err := api.CreateAssetType(ctx, &AssetTypeCreateRequest{
					Token: tok, PropertySchema: strp(seededPropertySchema),
				}); err != nil {
					t.Fatalf("seed asset type %q: %v", tok, err)
				}
				if _, err := api.PublishAssetType(ctx, tok, nil, nil, "harness"); err != nil {
					t.Fatalf("publish asset type %q: %v", tok, err)
				}
			}
			if _, err := api.CreateAsset(ctx, &AssetCreateRequest{
				Token: "a-1", AssetTypeToken: seededTypeToken,
				Name: strp(memberSeed.Name), Description: strp(memberSeed.Description),
				Metadata: strp(memberSeed.Metadata), Properties: strp(seededProperties),
			}); err != nil {
				t.Fatalf("seed asset: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.AssetsByToken(ctx, []string{"a-1"})
			e := requireOne(t, "asset", rows, err)
			got := readMember(&namedRow{e.NamedEntity, e.Metadata}, "assetTypeToken",
				refTokenOf(t, e.AssetType == nil, func() string { return e.AssetType.Token }))
			got["properties"] = jsonStr(e.Properties)
			return got
		},
		NewRequest: func() any { return new(AssetUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateAsset(ctx, token, nil, req.(*AssetUpdateRequest))
			return err
		},
		Fields: append(memberFields("assetTypeToken",
			func(r *AssetUpdateRequest) *dcgraphql.OptionalString { return &r.Name },
			func(r *AssetUpdateRequest) *dcgraphql.OptionalString { return &r.Description },
			func(r *AssetUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata },
			func(r *AssetUpdateRequest) *dcgraphql.OptionalString { return &r.AssetTypeToken },
		),
			// The property document is nullable — clearing it is how an asset stops
			// carrying properties — so it takes the honoured-null path, not the refused
			// one its assetTypeToken neighbour takes.
			putest.OptionalStringField("properties", seededProperties, `{"vendor":"Northwind"}`,
				func(r *AssetUpdateRequest) *dcgraphql.OptionalString { return &r.Properties }),
		),
	}
}

// seededProperties fills seededPropertySchema's one declared property.
const seededProperties = `{"vendor":"Acme"}`

func customerFamily() putest.Family[*Api] {
	return putest.Family[*Api]{
		Name:    "customer",
		Token:   "c-1",
		Migrate: []any{&CustomerType{}, &Customer{}, &IssuedCustomerToken{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			for _, tok := range []string{seededTypeToken, otherTypeToken} {
				if _, err := api.CreateCustomerType(ctx, &CustomerTypeCreateRequest{Token: tok}); err != nil {
					t.Fatalf("seed customer type %q: %v", tok, err)
				}
			}
			if _, err := api.CreateCustomer(ctx, &CustomerCreateRequest{
				Token: "c-1", CustomerTypeToken: seededTypeToken,
				Name: strp(memberSeed.Name), Description: strp(memberSeed.Description),
				Metadata: strp(memberSeed.Metadata),
			}); err != nil {
				t.Fatalf("seed customer: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.CustomersByToken(ctx, []string{"c-1"})
			e := requireOne(t, "customer", rows, err)
			return readMember(&namedRow{e.NamedEntity, e.Metadata}, "customerTypeToken",
				refTokenOf(t, e.CustomerType == nil, func() string { return e.CustomerType.Token }))
		},
		NewRequest: func() any { return new(CustomerUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateCustomer(ctx, token, nil, req.(*CustomerUpdateRequest))
			return err
		},
		Fields: memberFields("customerTypeToken",
			func(r *CustomerUpdateRequest) *dcgraphql.OptionalString { return &r.Name },
			func(r *CustomerUpdateRequest) *dcgraphql.OptionalString { return &r.Description },
			func(r *CustomerUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata },
			func(r *CustomerUpdateRequest) *dcgraphql.OptionalString { return &r.CustomerTypeToken },
		),
	}
}

// The two fences the area family's boundary link moves between.
const (
	seededFenceToken = "fence-a"
	otherFenceToken  = "fence-b"
)

func areaFamily() putest.Family[*Api] {
	return putest.Family[*Api]{
		Name:    "area",
		Token:   "ar-1",
		Migrate: []any{&AreaType{}, &Area{}, &GeoFence{}, &GeoFenceSetVersion{}, &GeoFenceGeometryBlob{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			for _, tok := range []string{seededTypeToken, otherTypeToken} {
				if _, err := api.CreateAreaType(ctx, &AreaTypeCreateRequest{Token: tok}); err != nil {
					t.Fatalf("seed area type %q: %v", tok, err)
				}
			}
			// The boundary link must name a fence that exists, so both of the values the
			// harness writes are real fences.
			for _, tok := range []string{seededFenceToken, otherFenceToken} {
				if _, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: tok, Geometry: boxGeometry(0, 0, 1, 1)}); err != nil {
					t.Fatalf("seed geofence %q: %v", tok, err)
				}
			}
			if _, err := api.CreateArea(ctx, &AreaCreateRequest{
				Token: "ar-1", AreaTypeToken: seededTypeToken,
				Name: strp(memberSeed.Name), Description: strp(memberSeed.Description),
				Metadata: strp(memberSeed.Metadata), BoundaryFenceToken: strp(seededFenceToken),
			}); err != nil {
				t.Fatalf("seed area: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.AreasByToken(ctx, []string{"ar-1"})
			e := requireOne(t, "area", rows, err)
			got := readMember(&namedRow{e.NamedEntity, e.Metadata}, "areaTypeToken",
				refTokenOf(t, e.AreaType == nil, func() string { return e.AreaType.Token }))
			got["boundaryFenceToken"] = nullStr(e.BoundaryFenceToken)
			return got
		},
		NewRequest: func() any { return new(AreaUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateArea(ctx, token, nil, req.(*AreaUpdateRequest))
			return err
		},
		Fields: append(memberFields("areaTypeToken",
			func(r *AreaUpdateRequest) *dcgraphql.OptionalString { return &r.Name },
			func(r *AreaUpdateRequest) *dcgraphql.OptionalString { return &r.Description },
			func(r *AreaUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata },
			func(r *AreaUpdateRequest) *dcgraphql.OptionalString { return &r.AreaTypeToken },
		), putest.OptionalStringField("boundaryFenceToken", seededFenceToken, otherFenceToken,
			func(r *AreaUpdateRequest) *dcgraphql.OptionalString { return &r.BoundaryFenceToken })),
	}
}

// ─── Device ────────────────────────────────────────────────────────────────
//
// The member shape plus externalId. Its type reference is required for the same
// reason the others' are, and carries more weight: a re-type may move the device
// onto a different profile, which is what the post-commit roster fan-out watches.

func deviceFamily() putest.Family[*Api] {
	const externalIdSeed = "ext-original"
	const aliasSeed = "alias-original"
	return putest.Family[*Api]{
		Name:  "device",
		Token: "d-1",
		Migrate: []any{&Device{}, &DeviceAlias{}, &IntegrationUnregisteredDevice{}, &DeviceType{}, &DeviceProfile{}, &DeviceProfileVersion{}, &AutomationReviewPolicy{}, &AutomationReviewPolicyChange{}, &AutomationReviewBreakGlass{}, &DeviceProfileActivation{},
			&MetricDefinition{}, &CommandDefinition{}, &DetectionRule{}, &DetectionRuleScopeRef{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			for _, tok := range []string{seededTypeToken, otherTypeToken} {
				if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: tok}); err != nil {
					t.Fatalf("seed device type %q: %v", tok, err)
				}
			}
			if _, err := api.CreateDevice(ctx, &DeviceCreateRequest{
				Token: "d-1", DeviceTypeToken: seededTypeToken, ExternalId: strp(externalIdSeed),
				Name: strp(memberSeed.Name), Description: strp(memberSeed.Description),
				Metadata: strp(memberSeed.Metadata),
				Aliases:  &[]DeviceAliasInput{{Scheme: "custom.acme", Value: aliasSeed}},
			}); err != nil {
				t.Fatalf("seed device: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.DevicesByToken(ctx, []string{"d-1"})
			e := requireOne(t, "device", rows, err)
			got := readMember(&namedRow{e.NamedEntity, e.Metadata}, "deviceTypeToken",
				refTokenOf(t, e.DeviceType == nil, func() string { return e.DeviceType.Token }))
			got["externalId"] = nullStr(e.ExternalId)
			got["enabled"] = boolStr(!e.IsDisabled())
			aliases, err := api.DeviceAliases(ctx, e.ID)
			if err != nil {
				t.Fatalf("read device aliases: %v", err)
			}
			got["aliases"] = putest.RenderStringList(renderDeviceAliases(aliases))
			return got
		},
		NewRequest: func() any { return new(DeviceUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateDevice(ctx, token, req.(*DeviceUpdateRequest))
			return err
		},
		Fields: append(
			memberFields("deviceTypeToken",
				func(r *DeviceUpdateRequest) *dcgraphql.OptionalString { return &r.Name },
				func(r *DeviceUpdateRequest) *dcgraphql.OptionalString { return &r.Description },
				func(r *DeviceUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata },
				func(r *DeviceUpdateRequest) *dcgraphql.OptionalString { return &r.DeviceTypeToken },
			),
			putest.OptionalStringField("externalId", externalIdSeed, "ext-new",
				func(r *DeviceUpdateRequest) *dcgraphql.OptionalString { return &r.ExternalId }),
			// Stored as a nullable disabled-since instant, read here as the flag the
			// API exposes. Required: a null is refused, never read as "disable".
			putest.RequiredBoolField("enabled", true,
				func(r *DeviceUpdateRequest) *dcgraphql.OptionalBool { return &r.Enabled }),
			// A list of {scheme, value} objects, rendered as "scheme=value" strings. Like every
			// list it folds null and [] onto an EMPTY set, so it is Clearable and clears to "[]".
			deviceAliasesField("aliases", []string{"custom.acme=" + aliasSeed}, []string{"custom.acme=alias-replaced"}),
		),
	}
}

// deviceAliasesField describes a device's alias set for the partial-update harness. The harness
// carries every value as a string, so an alias is rendered "scheme=value" and parsed back here.
func deviceAliasesField(name string, seeded, replace []string) putest.Field {
	parse := func(v string) []DeviceAliasInput {
		out := []DeviceAliasInput{}
		for _, entry := range putest.ParseStringList(v) {
			scheme, value, _ := strings.Cut(entry, "=")
			out = append(out, DeviceAliasInput{Scheme: scheme, Value: value})
		}
		return out
	}
	pick := func(req any) *OptionalDeviceAliasList { return &req.(*DeviceUpdateRequest).Aliases }
	return putest.Field{
		Name: name, Seeded: putest.RenderStringList(seeded), Replace: putest.RenderStringList(replace),
		Cleared: putest.RenderStringList(nil), Kind: putest.Clearable,
		Set:      func(req any, v string) { *pick(req) = OptionalDeviceAliasListOf(parse(v)) },
		SetNull:  func(req any) { *pick(req) = OptionalDeviceAliasList{Set: true} },
		SetEmpty: func(req any) { *pick(req) = OptionalDeviceAliasListOf([]DeviceAliasInput{}) },
	}
}

// ─── DeviceType ────────────────────────────────────────────────────────────
//
// The first family converted, and the one the harness was extracted from. It is
// the branded shape plus two identity facets and a NULLABLE profile reference —
// nullable, unlike every other reference here, because "no profile adopted" is a
// real state for a device type. That is why profileToken clears where
// assetTypeToken refuses.
//
// The behaviours unique to it — an empty profileToken detaching, an unknown one
// refusing the whole update, a re-point moving it — stay in
// api_device_type_partial_update_test.go, which is where a reader looks for them.

func deviceTypeFamily() putest.Family[*Api] {
	const (
		manufacturerSeed = "Acme"
		modelSeed        = "A-1000"
		profileSeed      = "profile-a"
	)
	return putest.Family[*Api]{
		Name:  "deviceType",
		Token: "dt-1",
		Migrate: []any{&Device{}, &DeviceType{}, &DeviceProfile{}, &DeviceProfileVersion{}, &AutomationReviewPolicy{}, &AutomationReviewPolicyChange{}, &AutomationReviewBreakGlass{}, &DeviceProfileActivation{},
			&MetricDefinition{}, &CommandDefinition{}, &DetectionRule{}, &DetectionRuleScopeRef{},
			&MaintenanceWindow{}, &SemanticContext{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			seedSemanticContext(t, api, ctx)
			for _, tok := range []string{profileSeed, "profile-b"} {
				if _, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: tok}); err != nil {
					t.Fatalf("seed profile %q: %v", tok, err)
				}
			}
			for _, tok := range []string{"mw-a", "mw-b"} {
				if _, err := api.CreateMaintenanceWindow(ctx, &MaintenanceWindowCreateRequest{
					Token: tok, Timezone: "UTC", Slots: `[{"day":"SUNDAY","start":"02:00","durationMinutes":60}]`,
				}); err != nil {
					t.Fatalf("seed maintenance window %q: %v", tok, err)
				}
			}
			if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{
				Token: "dt-1", Name: strp(brandedSeed.Name), Description: strp(brandedSeed.Description),
				ImageUrl: strp(brandedSeed.ImageUrl), Icon: strp(brandedSeed.Icon),
				BackgroundColor: strp(brandedSeed.Bg), ForegroundColor: strp(brandedSeed.Fg),
				BorderColor: strp(brandedSeed.Border), Metadata: strp(brandedSeed.Metadata),
				ProfileToken: strp(profileSeed), MaintenanceWindowToken: strp("mw-a"),
				Manufacturer: strp(manufacturerSeed), Model: strp(modelSeed),
				CommandChannel: strp(CommandChannelHTTPPull),
				SemanticTypes:  strs(iriStreetlight),
			}); err != nil {
				t.Fatalf("seed device type: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.DeviceTypesByToken(ctx, []string{"dt-1"})
			e := requireOne(t, "device type", rows, err)
			got := readBranded(&namedBrandedRow{e.NamedEntity, e.BrandedEntity, e.Metadata})
			got["manufacturer"] = nullStr(e.Manufacturer)
			got["model"] = nullStr(e.ModelName)
			got["commandChannel"] = nullStr(e.CommandChannel)
			got["semanticTypes"] = putest.RenderStringList(e.SemanticTypes)
			got["maintenanceWindowToken"] = nullMarker
			if e.MaintenanceWindowId != nil {
				windows, werr := api.MaintenanceWindowsById(ctx, []uint{*e.MaintenanceWindowId})
				if werr != nil || len(windows) != 1 {
					t.Fatalf("resolve assigned window %d: %v (%d matches)", *e.MaintenanceWindowId, werr, len(windows))
				}
				got["maintenanceWindowToken"] = windows[0].Token
			}
			got["profileToken"] = nullMarker
			if e.ProfileId != nil {
				profiles, perr := api.DeviceProfilesById(ctx, []uint{*e.ProfileId})
				if perr != nil || len(profiles) != 1 {
					t.Fatalf("resolve adopted profile %d: %v (%d matches)", *e.ProfileId, perr, len(profiles))
				}
				got["profileToken"] = profiles[0].Token
			}
			return got
		},
		NewRequest: func() any { return new(DeviceTypeUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateDeviceType(ctx, token, req.(*DeviceTypeUpdateRequest))
			return err
		},
		Fields: append(
			brandedFields(
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Name },
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Description },
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.ImageUrl },
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Icon },
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.BackgroundColor },
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.ForegroundColor },
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.BorderColor },
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata },
			),
			putest.OptionalStringField("manufacturer", manufacturerSeed, "Globex",
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Manufacturer }),
			putest.OptionalStringField("model", modelSeed, "B-2000",
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Model }),
			putest.OptionalStringField("commandChannel", CommandChannelHTTPPull, CommandChannelPublish,
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.CommandChannel }),
			// NULLABLE, unlike every other reference in this file: detaching a profile is
			// a state a device type can legitimately be in.
			putest.OptionalStringField("profileToken", profileSeed, "profile-b",
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.ProfileToken }),
			// NULLABLE too: a type with no window dispatches its disruptive commands
			// whenever the device is reachable.
			putest.OptionalStringField("maintenanceWindowToken", "mw-a", "mw-b",
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalString { return &r.MaintenanceWindowToken }),
			putest.OptionalStringListField("semanticTypes", []string{iriStreetlight}, []string{iriLuminaire},
				func(r *DeviceTypeUpdateRequest) *dcgraphql.OptionalStringList { return &r.SemanticTypes }),
		),
	}
}

// ─── read plumbing ─────────────────────────────────────────────────────────

// namedBrandedRow and namedRow carry the embedded rdb structs a read needs, so
// readBranded/readMember can be written once instead of per family. They exist
// because Go has no way to say "any struct embedding rdb.NamedEntity".
type namedBrandedRow struct {
	rdb.NamedEntity
	rdb.BrandedEntity
	Metadata *datatypes.JSON
}

type namedRow struct {
	rdb.NamedEntity
	Metadata *datatypes.JSON
}

// refTokenOf reads a required reference's token, failing rather than returning a
// plausible blank when the preload came back nil. A nil preload means a dangling FK
// — a real defect — and reporting it as "" would make the harness's own assertions
// compare two empty strings and pass.
func refTokenOf(t *testing.T, isNil bool, read func() string) string {
	t.Helper()
	if isNil {
		t.Fatal("the entity's type preload is nil, so its reference is dangling")
	}
	return read()
}

// ─── the profile-scoped definitions ────────────────────────────────────────
//
// MetricDefinition, CommandDefinition and DetectionRule all hang off a DeviceProfile
// through a NOT NULL FK, so all three declare deviceProfileToken as a required
// REFERENCE: a null is refused, and an unknown token refuses the whole update.

// twoProfiles seeds the profile a definition is created under and the one the re-parent
// property moves it to. TWO is load-bearing — with one profile, "the reference moved"
// and "the reference was left alone" are the same observation.
func twoProfiles(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	for _, tok := range []string{seededProfileToken, otherProfileToken} {
		seedDeviceProfile(t, api, ctx, tok)
	}
}

const (
	seededProfileToken = "prof-a"
	otherProfileToken  = "prof-b"
)

func metricDefinitionFamily() putest.Family[*Api] {
	const (
		metricKeySeed   = "temperature"
		dataTypeSeed    = string(MetricDouble)
		unitSeed        = "Cel"
		enumSeed        = `["low","high"]`
		descriptorSeed  = "wot:TemperatureProperty"
		minSeed         = 1.5
		maxSeed         = 90.25
		nameSeed        = "Original name"
		descriptionSeed = "Original description"
		metadataSeed    = `{"fleet":"north"}`
		// The seeded metric is CALCULATED, because expression is three-state only on one:
		// a calculated metric's formula is a required value (settable, unclearable), while a
		// measured metric refuses any formula at all, which no field kind describes. The
		// measured side is pinned in calculated_metrics_test.go.
		expressionSeed = "humidity_raw * 0.5"
	)
	return putest.Family[*Api]{
		Name:    "metricDefinition",
		Token:   "md-1",
		Migrate: append(append([]any{}, deviceProfileTables...), &SemanticContext{}),
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			seedSemanticContext(t, api, ctx)
			twoProfiles(t, api, ctx)
			minValue, maxValue := minSeed, maxSeed
			if _, err := api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{
				Token: "md-1", DeviceProfileToken: seededProfileToken, MetricKey: metricKeySeed,
				Name: strp(nameSeed), Description: strp(descriptionSeed), DataType: dataTypeSeed,
				Unit: strp(unitSeed), MinValue: &minValue, MaxValue: &maxValue,
				Enum: strp(enumSeed), Descriptor: strp(descriptorSeed), Metadata: strp(metadataSeed),
				Expression:       strp(expressionSeed),
				SemanticProperty: strp(iriActivePower), SemanticPointClass: strp(iriZoneAirTempSensor),
			}); err != nil {
				t.Fatalf("seed metric definition: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.MetricDefinitionsByToken(ctx, []string{"md-1"})
			e := requireOne(t, "metric definition", rows, err)
			return map[string]string{
				"deviceProfileToken": refTokenOf(t, e.DeviceProfile == nil, func() string { return e.DeviceProfile.Token }),
				"metricKey":          e.MetricKey,
				"name":               nullStr(e.Name),
				"description":        nullStr(e.Description),
				"dataType":           e.DataType,
				"unit":               nullStr(e.Unit),
				"minValue":           nullFloatStr(e.MinValue),
				"maxValue":           nullFloatStr(e.MaxValue),
				"enum":               jsonStr(e.Enum),
				"descriptor":         nullStr(e.Descriptor),
				"metadata":           jsonStr(e.Metadata),
				"expression":         nullStr(e.Expression),
				"semanticProperty":   nullPtrStr(e.SemanticProperty),
				"semanticPointClass": nullPtrStr(e.SemanticPointClass),
			}
		},
		NewRequest: func() any { return new(MetricDefinitionUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateMetricDefinition(ctx, token, req.(*MetricDefinitionUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.RequiredRefField("deviceProfileToken", seededProfileToken, otherProfileToken,
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.DeviceProfileToken }),
			putest.RequiredStringField("metricKey", metricKeySeed, "humidity",
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.MetricKey }),
			putest.OptionalStringField("name", nameSeed, "Renamed",
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", descriptionSeed, "Rewritten",
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			// The replacement is another STORABLE type. INT is; STRING is not, and using it
			// would make this property fail for a reason that belongs to the vocabulary
			// check rather than to the fold under test.
			putest.RequiredStringField("dataType", dataTypeSeed, string(MetricInt),
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.DataType }),
			putest.OptionalStringField("unit", unitSeed, "kW",
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Unit }),
			putest.OptionalFloat64Field("minValue", minSeed, -40,
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalFloat64 { return &r.MinValue }),
			putest.OptionalFloat64Field("maxValue", maxSeed, 125,
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalFloat64 { return &r.MaxValue }),
			putest.OptionalStringField("enum", enumSeed, `["cold","hot"]`,
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Enum }),
			putest.OptionalStringField("descriptor", descriptorSeed, "wot:HumidityProperty",
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Descriptor }),
			putest.OptionalStringField("metadata", metadataSeed, `{"fleet":"south"}`,
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
			putest.RequiredStringField("expression", expressionSeed, "humidity_raw * 0.25",
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Expression }),
			putest.OptionalStringField("semanticProperty", iriActivePower, iriActivePowerR,
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.SemanticProperty }),
			putest.OptionalStringField("semanticPointClass", iriZoneAirTempSensor, iriAvgZoneAirTempSensor,
				func(r *MetricDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.SemanticPointClass }),
		},
	}
}

func commandDefinitionFamily() putest.Family[*Api] {
	const (
		commandKeySeed  = "drive"
		schemaSeed      = `[{"name":"speed","dataType":"DOUBLE"}]`
		nameSeed        = "Original name"
		descriptionSeed = "Original description"
		metadataSeed    = `{"fleet":"north"}`
	)
	// An encoder requires its schema. The generic harness moves/clears the pair;
	// the encoder lifecycle tests cover independent edits and refusing a schema clear.
	encoderField, schemaField := putest.PairedWith(
		putest.OptionalStringField("encoder", `{"fPort":10,"fields":[{"const":"01"}]}`, `{"fPort":11,"fields":[{"const":"02"}]}`,
			func(r *CommandDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Encoder }),
		putest.OptionalStringField("parameterSchema", schemaSeed, `[{"name":"angle","dataType":"INT"}]`,
			func(r *CommandDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.ParameterSchema }),
	)
	return putest.Family[*Api]{
		Name:    "commandDefinition",
		Token:   "cd-1",
		Migrate: deviceProfileTables,
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			twoProfiles(t, api, ctx)
			// An effect names a metric of the definition's own profile, so a move needs it in both.
			api.EffectChecks = true
			for token, profile := range map[string]string{"m-1": seededProfileToken, "m-2": otherProfileToken} {
				if _, err := api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{
					Token: token, DeviceProfileToken: profile, MetricKey: "watts", DataType: "DOUBLE", Unit: new("W"),
				}); err != nil {
					t.Fatalf("seed metric definition: %v", err)
				}
			}
			if _, err := api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{
				Token: "cd-1", DeviceProfileToken: seededProfileToken, CommandKey: commandKeySeed,
				Name: strp(nameSeed), Description: strp(descriptionSeed),
				Encoder: strp(`{"fPort":10,"fields":[{"const":"01"}]}`), ParameterSchema: strp(schemaSeed), Metadata: strp(metadataSeed),
				ExpectedEffect: new(lampEffect),
			}); err != nil {
				t.Fatalf("seed command definition: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.CommandDefinitionsByToken(ctx, []string{"cd-1"})
			e := requireOne(t, "command definition", rows, err)
			return map[string]string{
				"deviceProfileToken": refTokenOf(t, e.DeviceProfile == nil, func() string { return e.DeviceProfile.Token }),
				"commandKey":         e.CommandKey,
				"name":               nullStr(e.Name),
				"description":        nullStr(e.Description),
				"parameterSchema":    jsonStr(e.ParameterSchema),
				"encoder":            jsonStr(e.Encoder),
				"impact":             e.Impact,
				"expectedEffect":     jsonStr(e.ExpectedEffect),
				"metadata":           jsonStr(e.Metadata),
			}
		},
		NewRequest: func() any { return new(CommandDefinitionUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateCommandDefinition(ctx, token, req.(*CommandDefinitionUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.RequiredRefField("deviceProfileToken", seededProfileToken, otherProfileToken,
				func(r *CommandDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.DeviceProfileToken }),
			putest.RequiredStringField("commandKey", commandKeySeed, "steer",
				func(r *CommandDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.CommandKey }),
			putest.OptionalStringField("name", nameSeed, "Renamed",
				func(r *CommandDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", descriptionSeed, "Rewritten",
				func(r *CommandDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			encoderField, schemaField,
			putest.RequiredStringField("impact", ImpactNormal, ImpactDisruptive,
				func(r *CommandDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Impact }),
			putest.OptionalStringField("expectedEffect", lampEffect, strings.Replace(lampEffect, `"minimum":20`, `"minimum":30`, 1),
				func(r *CommandDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.ExpectedEffect }),
			putest.OptionalStringField("metadata", metadataSeed, `{"fleet":"south"}`,
				func(r *CommandDefinitionUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
		},
	}
}

// ─── MaintenanceWindow ─────────────────────────────────────────────────────

func maintenanceWindowFamily() putest.Family[*Api] {
	const (
		nameSeed        = "Original name"
		descriptionSeed = "Original description"
		metadataSeed    = `{"fleet":"north"}`
		zoneSeed        = "Europe/Berlin"
		slotsSeed       = `[{"day":"SUNDAY","start":"02:00","durationMinutes":240}]`
		slotsReplace    = `[{"day":"SATURDAY","start":"22:00","durationMinutes":120}]`
	)
	return putest.Family[*Api]{
		Name:    "maintenanceWindow",
		Token:   "mw-1",
		Migrate: []any{&MaintenanceWindow{}, &DeviceType{}, &DeviceProfile{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			if _, err := api.CreateMaintenanceWindow(ctx, &MaintenanceWindowCreateRequest{
				Token: "mw-1", Name: strp(nameSeed), Description: strp(descriptionSeed),
				Timezone: zoneSeed, Slots: slotsSeed, Metadata: strp(metadataSeed),
			}); err != nil {
				t.Fatalf("seed maintenance window: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.MaintenanceWindowsByToken(ctx, []string{"mw-1"})
			e := requireOne(t, "maintenance window", rows, err)
			return map[string]string{
				"name":        nullStr(e.Name),
				"description": nullStr(e.Description),
				"timezone":    e.Timezone,
				"slots":       jsonStr(&e.Slots),
				"metadata":    jsonStr(e.Metadata),
			}
		},
		NewRequest: func() any { return new(MaintenanceWindowUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateMaintenanceWindow(ctx, token, req.(*MaintenanceWindowUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.OptionalStringField("name", nameSeed, "Renamed",
				func(r *MaintenanceWindowUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", descriptionSeed, "Rewritten",
				func(r *MaintenanceWindowUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			putest.RequiredStringField("timezone", zoneSeed, "America/New_York",
				func(r *MaintenanceWindowUpdateRequest) *dcgraphql.OptionalString { return &r.Timezone }),
			putest.RequiredStringField("slots", slotsSeed, slotsReplace,
				func(r *MaintenanceWindowUpdateRequest) *dcgraphql.OptionalString { return &r.Slots }),
			putest.OptionalStringField("metadata", metadataSeed, `{"fleet":"south"}`,
				func(r *MaintenanceWindowUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
		},
	}
}

// ─── DetectionRule ─────────────────────────────────────────────────────────
//
// The only family here whose fields are not independent: entityGroupToken and
// entityGroupVersion are one SCOPE validated as a pair, so they are declared with
// putest.PairedWith and the harness moves them together. See putest.Field.Partner.
//
// The fixture publishes two dynamic entity groups because the pair's replacement value
// has to be a scope that EXISTS: moving the token to grp-b and the version to 2 in one
// request means grp-b@2 must resolve, which is why grp-b is published twice.

func detectionRuleFamily() putest.Family[*Api] {
	const (
		definitionSeed     = `{"type":"threshold","metric":"temp","op":">","value":30}`
		definitionReplace  = `{"type":"threshold","metric":"temp","op":">","value":45}`
		authoringGraphSeed = `{"nodes":[],"edges":[]}`
		nameSeed           = "Original name"
		descriptionSeed    = "Original description"
		metadataSeed       = `{"fleet":"north"}`
		scopeGroupSeed     = "grp-a"
		scopeGroupReplace  = "grp-b"
	)
	scopeToken, scopeVersion := putest.PairedWith(
		putest.OptionalStringField("entityGroupToken", scopeGroupSeed, scopeGroupReplace,
			func(r *DetectionRuleUpdateRequest) *dcgraphql.OptionalString { return &r.EntityGroupToken }),
		putest.OptionalInt32Field("entityGroupVersion", 1, 2,
			func(r *DetectionRuleUpdateRequest) *dcgraphql.OptionalInt32 { return &r.EntityGroupVersion }),
	)
	return putest.Family[*Api]{
		Name:  "detectionRule",
		Token: "dr-1",
		FieldLimitations: map[string]string{
			"authoredVia": "Append-only door history defaults saves to API, rather than replacing or clearing. TestRuleProvenanceDoorsRoundTrip, TestRuleProvenanceMixedDoorsStayFrozen and TestRuleProvenanceStoredHistory drive its states.",
		},
		Migrate: append(append([]any{}, deviceProfileTables...),
			&EntityGroup{}, &IssuedGroupToken{}, &EntityGroupVersion{}, &EntityGroupMembership{}, &EntityGroupFacetRef{},
			&EntityAttribute{}),
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			twoProfiles(t, api, ctx)
			publishDynamicGroupVersions(t, api, ctx, scopeGroupSeed, 1)
			publishDynamicGroupVersions(t, api, ctx, scopeGroupReplace, 2)
			if _, err := api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{
				Token: "dr-1", DeviceProfileToken: seededProfileToken,
				Name: strp(nameSeed), Description: strp(descriptionSeed),
				Definition: definitionSeed, Enabled: true, Metadata: strp(metadataSeed),
				AuthoringGraph:   strp(authoringGraphSeed),
				EntityGroupToken: strp(scopeGroupSeed), EntityGroupVersion: i32p(1),
			}); err != nil {
				t.Fatalf("seed detection rule: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.DetectionRulesByToken(ctx, []string{"dr-1"})
			e := requireOne(t, "detection rule", rows, err)
			got := map[string]string{
				"deviceProfileToken": refTokenOf(t, e.DeviceProfile == nil, func() string { return e.DeviceProfile.Token }),
				"name":               nullStr(e.Name),
				"description":        nullStr(e.Description),
				"definition":         string(e.Definition),
				"enabled":            boolStr(e.Enabled),
				"metadata":           jsonStr(e.Metadata),
				"authoringGraph":     nullMarker,
				"entityGroupToken":   nullMarker,
				"entityGroupVersion": nullMarker,
			}
			if len(e.AuthoringGraph) > 0 {
				got["authoringGraph"] = string(e.AuthoringGraph)
			}
			if e.EntityGroupToken != nil {
				got["entityGroupToken"] = *e.EntityGroupToken
			}
			if e.EntityGroupVersion != nil {
				got["entityGroupVersion"] = intStr(*e.EntityGroupVersion)
			}
			return got
		},
		NewRequest: func() any { return new(DetectionRuleUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateDetectionRule(ctx, token, req.(*DetectionRuleUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.RequiredRefField("deviceProfileToken", seededProfileToken, otherProfileToken,
				func(r *DetectionRuleUpdateRequest) *dcgraphql.OptionalString { return &r.DeviceProfileToken }),
			putest.OptionalStringField("name", nameSeed, "Renamed",
				func(r *DetectionRuleUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", descriptionSeed, "Rewritten",
				func(r *DetectionRuleUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			putest.RequiredStringField("definition", definitionSeed, definitionReplace,
				func(r *DetectionRuleUpdateRequest) *dcgraphql.OptionalString { return &r.Definition }),
			putest.RequiredBoolField("enabled", true,
				func(r *DetectionRuleUpdateRequest) *dcgraphql.OptionalBool { return &r.Enabled }),
			putest.OptionalStringField("metadata", metadataSeed, `{"fleet":"south"}`,
				func(r *DetectionRuleUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
			putest.OptionalStringField("authoringGraph", authoringGraphSeed, `{"nodes":[{"id":"n1"}],"edges":[]}`,
				func(r *DetectionRuleUpdateRequest) *dcgraphql.OptionalString { return &r.AuthoringGraph }),
			scopeToken,
			scopeVersion,
		},
	}
}

// publishDynamicGroupVersions creates a dynamic entity group and publishes it `versions`
// times, so a scope can pin any version from 1 to that number. Each publish needs a
// DIFFERENT draft selector, because a publish that would freeze the selector already
// frozen mints nothing.
func publishDynamicGroupVersions(t *testing.T, api *Api, ctx context.Context, token string, versions int) {
	t.Helper()
	dynamic := string(MembershipDynamic)
	selector := `attr["climate"] == "v1"`
	if _, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{
		Token: token, MemberType: "device", MembershipMode: &dynamic, Selector: &selector,
	}); err != nil {
		t.Fatalf("seed dynamic group %q: %v", token, err)
	}
	for v := 1; v <= versions; v++ {
		if v > 1 {
			next := `attr["climate"] == "v` + intStr(int32(v)) + `"`
			if _, err := api.UpdateEntityGroup(ctx, token, nil, &EntityGroupUpdateRequest{
				Selector: dcgraphql.OptionalStringOf(next),
			}); err != nil {
				t.Fatalf("edit %q draft for v%d: %v", token, v, err)
			}
		}
		published, err := api.PublishEntityGroup(ctx, token, nil, nil, "harness")
		if err != nil {
			t.Fatalf("publish %q v%d: %v", token, v, err)
		}
		if published.Version != int32(v) {
			t.Fatalf("publishing %q produced version %d, want %d — the scope fixture pins "+
				"version numbers, so a mint that skipped would make the family's declared "+
				"values name a version that does not exist", token, published.Version, v)
		}
	}
}

// ─── GeoFence ──────────────────────────────────────────────────────────────

func geoFenceFamily() putest.Family[*Api] {
	const (
		nameSeed        = "Original name"
		descriptionSeed = "Original description"
		metadataSeed    = `{"fleet":"north"}`
	)
	// The STORED geometry is the canonical form, not the bytes the request carried, so the
	// declared readings are canonicalized through the same function the write path uses.
	// That does make canonicalization itself unobservable here — deliberately: this harness
	// is about which fields an update touches, and the canonical form has its own tests in
	// geofence_canonical_test.go. The anti-vacuity control still bites, since the two
	// canonical documents below differ.
	seededGeometry := canonicalGeometryFor(polygonGeometry(-84.3881, 33.7490, -84.3875, 33.7492,
		-84.3872, 33.7486, -84.3879, 33.7483, -84.3881, 33.7490))
	replaceGeometry := canonicalGeometryFor(polygonGeometry(-84.40, 33.75, -84.39, 33.76,
		-84.38, 33.74, -84.40, 33.75))
	return putest.Family[*Api]{
		Name:    "geoFence",
		Token:   "gf-1",
		Migrate: []any{&GeoFence{}, &GeoFenceSetVersion{}, &GeoFenceGeometryBlob{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			if _, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{
				Token: "gf-1", Geometry: seededGeometry,
				Name: strp(nameSeed), Description: strp(descriptionSeed), Metadata: strp(metadataSeed),
			}); err != nil {
				t.Fatalf("seed geofence: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.GeoFencesByToken(ctx, []string{"gf-1"})
			e := requireOne(t, "geofence", rows, err)
			return map[string]string{
				"name":        nullStr(e.Name),
				"description": nullStr(e.Description),
				"geometry":    string(e.Geometry),
				"metadata":    jsonStr(e.Metadata),
			}
		},
		NewRequest: func() any { return new(GeoFenceUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateGeoFence(ctx, token, req.(*GeoFenceUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.OptionalStringField("name", nameSeed, "Renamed",
				func(r *GeoFenceUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", descriptionSeed, "Rewritten",
				func(r *GeoFenceUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			putest.RequiredStringField("geometry", seededGeometry, replaceGeometry,
				func(r *GeoFenceUpdateRequest) *dcgraphql.OptionalString { return &r.Geometry }),
			putest.OptionalStringField("metadata", metadataSeed, `{"fleet":"south"}`,
				func(r *GeoFenceUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
		},
	}
}

func localFrameFamily() putest.Family[*Api] {
	const nameSeed, descriptionSeed = "Original name", "Original description"
	yaw := 15.0
	return putest.Family[*Api]{
		Name:    "localFrame",
		Token:   "lf-1",
		Migrate: []any{&LocalFrame{}, &LocalFrameRevision{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			if _, err := api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "lf-1", Name: strp(nameSeed),
				Description: strp(descriptionSeed), Latitude: 35.25, Longitude: -115.75, ElevationMeters: 800, YawDegrees: &yaw}); err != nil {
				t.Fatalf("seed local frame: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.LocalFramesByToken(ctx, []string{"lf-1"})
			f := requireOne(t, "local frame", rows, err)
			return map[string]string{
				"name":            nullStr(f.Name),
				"description":     nullStr(f.Description),
				"latitude":        floatStr(f.Latitude),
				"longitude":       floatStr(f.Longitude),
				"elevationMeters": floatStr(f.ElevationMeters),
				"yawDegrees":      floatStr(f.YawDegrees),
			}
		},
		NewRequest: func() any { return new(LocalFrameUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateLocalFrame(ctx, token, req.(*LocalFrameUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.OptionalStringField("name", nameSeed, "Renamed",
				func(r *LocalFrameUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", descriptionSeed, "Rewritten",
				func(r *LocalFrameUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			putest.RequiredFloat64Field("latitude", 35.25, 36,
				func(r *LocalFrameUpdateRequest) *dcgraphql.OptionalFloat64 { return &r.Latitude }),
			putest.RequiredFloat64Field("longitude", -115.75, -116,
				func(r *LocalFrameUpdateRequest) *dcgraphql.OptionalFloat64 { return &r.Longitude }),
			putest.RequiredFloat64Field("elevationMeters", 800, 810,
				func(r *LocalFrameUpdateRequest) *dcgraphql.OptionalFloat64 { return &r.ElevationMeters }),
			putest.RequiredFloat64Field("yawDegrees", yaw, 30,
				func(r *LocalFrameUpdateRequest) *dcgraphql.OptionalFloat64 { return &r.YawDegrees }),
		},
	}
}

// canonicalGeometryFor renders a geometry document the way the store will hold it.
func canonicalGeometryFor(raw string) string {
	canonical, _, err := validateGeoFenceGeometry(raw)
	if err != nil {
		panic("the geofence family declared an invalid geometry: " + err.Error())
	}
	return canonical
}

// ─── EntityGroup ───────────────────────────────────────────────────────────
//
// The fixture is a DYNAMIC group, because that is the mode in which every field of the
// input is exercisable: a static group has no selector, so seeding one would leave the
// only field with three interesting states out of the harness entirely.

func entityGroupFamily() putest.Family[*Api] {
	const selectorSeed = `attr["climate"] == "arid"`
	return putest.Family[*Api]{
		Name:    "entityGroup",
		Token:   "eg-1",
		Migrate: []any{&EntityGroup{}, &IssuedGroupToken{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			dynamic := string(MembershipDynamic)
			selector := selectorSeed
			if _, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{
				Token: "eg-1", MemberType: "device", MembershipMode: &dynamic, Selector: &selector,
				Name: strp(brandedSeed.Name), Description: strp(brandedSeed.Description),
				ImageUrl: strp(brandedSeed.ImageUrl), Icon: strp(brandedSeed.Icon),
				BackgroundColor: strp(brandedSeed.Bg), ForegroundColor: strp(brandedSeed.Fg),
				BorderColor: strp(brandedSeed.Border), Metadata: strp(brandedSeed.Metadata),
			}); err != nil {
				t.Fatalf("seed entity group: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.EntityGroupsByToken(ctx, []string{"eg-1"})
			e := requireOne(t, "entity group", rows, err)
			got := readBranded(&namedBrandedRow{e.NamedEntity, e.BrandedEntity, e.Metadata})
			got["selector"] = nullStr(e.Selector)
			return got
		},
		NewRequest: func() any { return new(EntityGroupUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateEntityGroup(ctx, token, nil, req.(*EntityGroupUpdateRequest))
			return err
		},
		Fields: append(
			brandedFields(
				func(r *EntityGroupUpdateRequest) *dcgraphql.OptionalString { return &r.Name },
				func(r *EntityGroupUpdateRequest) *dcgraphql.OptionalString { return &r.Description },
				func(r *EntityGroupUpdateRequest) *dcgraphql.OptionalString { return &r.ImageUrl },
				func(r *EntityGroupUpdateRequest) *dcgraphql.OptionalString { return &r.Icon },
				func(r *EntityGroupUpdateRequest) *dcgraphql.OptionalString { return &r.BackgroundColor },
				func(r *EntityGroupUpdateRequest) *dcgraphql.OptionalString { return &r.ForegroundColor },
				func(r *EntityGroupUpdateRequest) *dcgraphql.OptionalString { return &r.BorderColor },
				func(r *EntityGroupUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata },
			),
			putest.RequiredStringField("selector", selectorSeed, `attr["climate"] == "humid"`,
				func(r *EntityGroupUpdateRequest) *dcgraphql.OptionalString { return &r.Selector }),
		),
	}
}

// ─── DeviceCredential ──────────────────────────────────────────────────────

func deviceCredentialFamily() putest.Family[*Api] {
	const (
		credentialIdSeed    = "a-minted-bearer-0123456789abcdefghij"
		credentialValueSeed = "s3cret-material-0123"
		expiresAtSeed       = "2031-03-04T05:06:07Z"
		metadataSeed        = `{"fleet":"north"}`
	)
	// The type and the id move together: the id is a username under one type and a token
	// digest under the other, so a change to or from ACCESS_TOKEN has to name the id in the
	// same request (ErrCredentialIdRequiredForType).
	typeField, idField := putest.PairedWith(
		putest.RequiredStringField("credentialType", string(CredentialMqttBasic), string(CredentialAccessToken),
			func(r *DeviceCredentialUpdateRequest) *dcgraphql.OptionalString { return &r.CredentialType }),
		putest.RequiredStringField("credentialId", credentialIdSeed, "a-rotated-bearer-0123456789abcdefghij",
			func(r *DeviceCredentialUpdateRequest) *dcgraphql.OptionalString { return &r.CredentialId }),
	)
	return putest.Family[*Api]{
		Name:    "deviceCredential",
		Token:   "dcred-1",
		Migrate: append(append([]any{}, deviceProfileTables...), &DeviceCredential{}, &DeviceReplacement{}, &UnitReplacement{}),
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "dt"}); err != nil {
				t.Fatalf("seed device type: %v", err)
			}
			for _, tok := range []string{"dev-a", "dev-b"} {
				if _, err := api.CreateDevice(ctx, &DeviceCreateRequest{
					Token: tok, DeviceTypeToken: "dt",
				}); err != nil {
					t.Fatalf("seed device %q: %v", tok, err)
				}
			}
			if _, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{
				Token: "dcred-1", DeviceToken: "dev-a",
				CredentialType: string(CredentialMqttBasic), CredentialId: credentialIdSeed,
				CredentialValue: strp(credentialValueSeed), Enabled: true,
				ExpiresAt: strp(expiresAtSeed), Metadata: strp(metadataSeed),
			}); err != nil {
				t.Fatalf("seed device credential: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.DeviceCredentialsByToken(ctx, []string{"dcred-1"})
			e := requireOne(t, "device credential", rows, err)
			return map[string]string{
				"deviceToken":    refTokenOf(t, e.Device == nil, func() string { return e.Device.Token }),
				"credentialType": e.CredentialType,
				// An access token is stored as its digest, so the id reads as the candidate
				// token it digests, the way a secret does.
				"credentialId": credentialIdOf(e, credentialIdSeed, "a-rotated-bearer-0123456789abcdefghij"),
				// A type that compares no secret holds none by design (checked in
				// credential_secret_length_test.go), so the seed stands in for it here and a
				// change of type is not read as a change of password.
				"credentialValue": credentialValueOf(e, credentialValueSeed, "rotated-material-0123"),
				"enabled":         boolStr(e.Enabled),
				"expiresAt":       nullTimeStr(e.ExpiresAt),
				"metadata":        jsonStr(e.Metadata),
			}
		},
		NewRequest: func() any { return new(DeviceCredentialUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateDeviceCredential(ctx, token, req.(*DeviceCredentialUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.RequiredRefField("deviceToken", "dev-a", "dev-b",
				func(r *DeviceCredentialUpdateRequest) *dcgraphql.OptionalString { return &r.DeviceToken }),
			typeField,
			idField,
			putest.OptionalStringField("credentialValue", credentialValueSeed, "rotated-material-0123",
				func(r *DeviceCredentialUpdateRequest) *dcgraphql.OptionalString { return &r.CredentialValue }),
			putest.RequiredBoolField("enabled", true,
				func(r *DeviceCredentialUpdateRequest) *dcgraphql.OptionalBool { return &r.Enabled }),
			putest.OptionalStringField("expiresAt", expiresAtSeed, "2032-01-02T03:04:05Z",
				func(r *DeviceCredentialUpdateRequest) *dcgraphql.OptionalString { return &r.ExpiresAt }),
			putest.OptionalStringField("metadata", metadataSeed, `{"fleet":"south"}`,
				func(r *DeviceCredentialUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
		},
	}
}

// nullTimeStr renders a nullable timestamp the way the API's own String field carries it,
// so a family's declared value and the stored one are comparable.
//
// 🔴 .UTC() is not decoration. SQLite hands the time back in the local zone, so a
// declared "2031-03-04T05:06:07Z" would read as "2031-03-04T00:06:07-05:00" — the same
// instant, a different string, and the anti-vacuity control failing for a reason that has
// nothing to do with partial updates.
func nullTimeStr(v sql.NullTime) string {
	if !v.Valid {
		return nullMarker
	}
	return v.Time.UTC().Format(time.RFC3339)
}

// nullFloatStr renders a nullable Float column the same way optionalFloat64Field renders
// the value a caller sends, so the two are comparable.
func nullFloatStr(v sql.NullFloat64) string {
	if !v.Valid {
		return nullMarker
	}
	return floatStr(v.Float64)
}

// ─── ProvisioningProfile ───────────────────────────────────────────────────

// nullIntPtrStr renders a nullable *int column the way an Int field a caller sends renders.
func nullIntPtrStr(v *int) string {
	if v == nil {
		return nullMarker
	}
	return strconv.Itoa(*v)
}

func provisioningProfileFamily() putest.Family[*Api] {
	const (
		nameSeed        = "Original name"
		descriptionSeed = "Original description"
		provisionKey    = "fleet-key"
		maxDevicesSeed  = 40
		expiresAtSeed   = "2031-03-04T05:06:07Z"
		metadataSeed    = `{"fleet":"north"}`
	)
	return putest.Family[*Api]{
		Name:    "provisioningProfile",
		Token:   "pp-1",
		Migrate: append(append([]any{}, deviceProfileTables...), &ProvisioningProfile{}, &DeviceTrustAnchor{}),
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			for _, tok := range []string{"dt-a", "dt-b"} {
				if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: tok}); err != nil {
					t.Fatalf("seed device type %q: %v", tok, err)
				}
			}
			// The profile is a certificate profile, so that re-pointing it at another anchor
			// (its one anchor-related edit) is driven too. Every other field is the same on
			// either kind.
			for _, tok := range []string{"anchor-a", "anchor-b"} {
				if _, err := api.CreateDeviceTrustAnchor(ctx, &DeviceTrustAnchorCreateRequest{
					Token: tok, CertificatePem: newRootCA(t, tok).pem()}); err != nil {
					t.Fatalf("seed trust anchor %q: %v", tok, err)
				}
			}
			maxDevices := int32(maxDevicesSeed)
			_, err := api.CreateProvisioningProfile(ctx, &ProvisioningProfileCreateRequest{
				Token: "pp-1", Name: strp(nameSeed), Description: strp(descriptionSeed),
				ProvisionKey: provisionKey, MaxDevices: &maxDevices,
				Strategy: string(ProvisionAllowNew), DeviceTypeToken: "dt-a",
				Enabled: true, ExpiresAt: strp(expiresAtSeed), Metadata: strp(metadataSeed),
				TrustAnchorToken: strp("anchor-a"),
			})
			if err != nil {
				t.Fatalf("seed provisioning profile: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.ProvisioningProfilesByToken(ctx, []string{"pp-1"})
			e := requireOne(t, "provisioning profile", rows, err)
			return map[string]string{
				"name":             nullStr(e.Name),
				"description":      nullStr(e.Description),
				"provisionKey":     e.ProvisionKey,
				"maxDevices":       nullIntPtrStr(e.MaxDevices),
				"strategy":         e.Strategy,
				"deviceTypeToken":  refTokenOf(t, e.DeviceType == nil, func() string { return e.DeviceType.Token }),
				"enabled":          boolStr(e.Enabled),
				"expiresAt":        nullTimeStr(e.ExpiresAt),
				"metadata":         jsonStr(e.Metadata),
				"trustAnchorToken": anchorTokenOf(t, api, ctx, e.TrustAnchorId),
			}
		},
		NewRequest: func() any { return new(ProvisioningProfileUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateProvisioningProfile(ctx, token, req.(*ProvisioningProfileUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.OptionalStringField("name", nameSeed, "Renamed",
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", descriptionSeed, "Rewritten",
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			putest.RequiredStringField("provisionKey", provisionKey, "rotated-key",
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalString { return &r.ProvisionKey }),
			putest.OptionalInt32Field("maxDevices", maxDevicesSeed, 41,
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalInt32 { return &r.MaxDevices }),
			putest.RequiredStringField("strategy", string(ProvisionAllowNew), string(ProvisionCheckPreProvisioned),
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalString { return &r.Strategy }),
			putest.RequiredRefField("deviceTypeToken", "dt-a", "dt-b",
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalString { return &r.DeviceTypeToken }),
			putest.RequiredBoolField("enabled", true,
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalBool { return &r.Enabled }),
			putest.OptionalStringField("expiresAt", expiresAtSeed, "2032-01-02T03:04:05Z",
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalString { return &r.ExpiresAt }),
			putest.OptionalStringField("metadata", metadataSeed, `{"fleet":"south"}`,
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
			putest.RequiredRefField("trustAnchorToken", "anchor-a", "anchor-b",
				func(r *ProvisioningProfileUpdateRequest) *dcgraphql.OptionalString { return &r.TrustAnchorToken }),
		},
	}
}

// anchorTokenOf is the token of the trust anchor with this id, or "" for none.
func anchorTokenOf(t *testing.T, api *Api, ctx context.Context, id *uint) string {
	t.Helper()
	if id == nil {
		return ""
	}
	rows, err := api.DeviceTrustAnchorsById(ctx, []uint{*id})
	return requireOne(t, "trust anchor", rows, err).Token
}

// ─── Integration ───────────────────────────────────────────────────────────

func integrationFamily() putest.Family[*Api] {
	const (
		nameSeed        = "Original name"
		descriptionSeed = "Original description"
		identitySeed    = "ALIAS:custom.alpha"
		genericSeed     = `{"idFrom":"pointer:/id"}`
		metadataSeed    = `{"fleet":"north"}`
	)
	return putest.Family[*Api]{
		Name:    "integration",
		Token:   "int-1",
		Migrate: append(append([]any{}, deviceProfileTables...), &Integration{}, &IntegrationDeviceType{}),
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			for _, tok := range []string{"dt-a", "dt-b"} {
				if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: tok}); err != nil {
					t.Fatalf("seed device type %q: %v", tok, err)
				}
			}
			_, err := api.CreateIntegration(ctx, &IntegrationCreateRequest{
				Token: "int-1", Name: strp(nameSeed), Description: strp(descriptionSeed),
				Type: string(IntegrationGenericJSON), Enabled: true, DeviceTypeTokens: []string{"dt-a"},
				Identity: strp(identitySeed), Generic: strp(genericSeed), Metadata: strp(metadataSeed),
			})
			if err != nil {
				t.Fatalf("seed integration: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.IntegrationsByToken(ctx, []string{"int-1"})
			e := requireOne(t, "integration", rows, err)
			scope := make([]string, 0, len(e.DeviceTypes))
			for _, dt := range e.DeviceTypes {
				scope = append(scope, dt.Token)
			}
			return map[string]string{
				"name":             nullStr(e.Name),
				"description":      nullStr(e.Description),
				"enabled":          boolStr(e.Enabled),
				"deviceTypeTokens": putest.RenderStringList(scope),
				"identity":         e.Identity,
				"generic":          jsonStr(e.Generic),
				"linkMetrics":      boolStr(e.LinkMetrics),
				"metadata":         jsonStr(e.Metadata),
			}
		},
		NewRequest: func() any { return new(IntegrationUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateIntegration(ctx, token, req.(*IntegrationUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.OptionalStringField("name", nameSeed, "Renamed",
				func(r *IntegrationUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", descriptionSeed, "Rewritten",
				func(r *IntegrationUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			putest.RequiredBoolField("enabled", true,
				func(r *IntegrationUpdateRequest) *dcgraphql.OptionalBool { return &r.Enabled }),
			putest.RequiredStringListField("deviceTypeTokens", []string{"dt-a"}, []string{"dt-b"},
				func(r *IntegrationUpdateRequest) *dcgraphql.OptionalStringList { return &r.DeviceTypeTokens }),
			putest.RequiredStringField("identity", identitySeed, "ALIAS:custom.beta",
				func(r *IntegrationUpdateRequest) *dcgraphql.OptionalString { return &r.Identity }),
			putest.RequiredStringField("generic", genericSeed, `{"idFrom":"header:X-Device-Id"}`,
				func(r *IntegrationUpdateRequest) *dcgraphql.OptionalString { return &r.Generic }),
			putest.RequiredBoolField("linkMetrics", false,
				func(r *IntegrationUpdateRequest) *dcgraphql.OptionalBool { return &r.LinkMetrics }),
			putest.OptionalStringField("metadata", metadataSeed, `{"fleet":"south"}`,
				func(r *IntegrationUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
		},
	}
}

// ─── EntityRelationshipType ────────────────────────────────────────────────

func entityRelationshipTypeFamily() putest.Family[*Api] {
	return putest.Family[*Api]{
		Name:    "entityRelationshipType",
		Token:   "ert-1",
		Migrate: []any{&EntityRelationshipType{}, &EntityRelationship{}, &PendingOwnershipFact{}, &PendingEntityDeletion{}, &PendingAlarmEvent{}, &SemanticContext{}},
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			seedSemanticContext(t, api, ctx)
			if _, err := api.CreateEntityRelationshipType(ctx, &EntityRelationshipTypeCreateRequest{
				Token: "ert-1", Name: strp(memberSeed.Name), Description: strp(memberSeed.Description),
				Metadata: strp(memberSeed.Metadata), Tracked: true,
				SemanticPredicate: strp(iriFeeds), SemanticInverse: strp(iriIsFedBy),
			}); err != nil {
				t.Fatalf("seed entity relationship type: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.EntityRelationshipTypesByToken(ctx, []string{"ert-1"})
			e := requireOne(t, "entity relationship type", rows, err)
			return map[string]string{
				"name":        nullStr(e.Name),
				"description": nullStr(e.Description),
				"metadata":    jsonStr(e.Metadata),
				"tracked":     boolStr(e.Tracked),

				"semanticPredicate": nullStr(e.SemanticPredicate),
				"semanticInverse":   nullStr(e.SemanticInverse),
			}
		},
		NewRequest: func() any { return new(EntityRelationshipTypeUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateEntityRelationshipType(ctx, token, req.(*EntityRelationshipTypeUpdateRequest))
			return err
		},
		Fields: append([]putest.Field{
			putest.OptionalStringField("name", memberSeed.Name, "Renamed",
				func(r *EntityRelationshipTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", memberSeed.Description, "Rewritten",
				func(r *EntityRelationshipTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			putest.OptionalStringField("metadata", memberSeed.Metadata, `{"fleet":"south"}`,
				func(r *EntityRelationshipTypeUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
			putest.RequiredBoolField("tracked", true,
				func(r *EntityRelationshipTypeUpdateRequest) *dcgraphql.OptionalBool { return &r.Tracked }),
		}, semanticPairFields()...),
	}
}

// semanticPairFields declares the predicate and its inverse as the PAIR they are: an inverse
// is meaningless without a predicate, so the predicate's null takes the inverse with it and a
// changed predicate re-derives the pack's declared one. Driving either alone would assert
// that a legal request is refused, which is what Partner exists to avoid.
func semanticPairFields() []putest.Field {
	predicate, inverse := putest.PairedWith(
		putest.OptionalStringField("semanticPredicate", iriFeeds, iriHasPart,
			func(r *EntityRelationshipTypeUpdateRequest) *dcgraphql.OptionalString { return &r.SemanticPredicate }),
		putest.OptionalStringField("semanticInverse", iriIsFedBy, iriIsPartOf,
			func(r *EntityRelationshipTypeUpdateRequest) *dcgraphql.OptionalString { return &r.SemanticInverse }),
	)
	return []putest.Field{predicate, inverse}
}

// ─── the device profile, and its one non-scalar field ──────────────────────
//
// deviceProfile was the LAST family in this service on the full-replace shape, and it
// was last because its payload token was a RENAME CHANNEL rather than a duplicate
// identity — dropping the field would have deleted a capability rather than converted
// one. The rename moved to renameDeviceProfile (pinned in api_profiles_rename_test.go)
// and the update input then converted like every other.

// deviceProfileSeed is the single source for what the profile fixture writes; the seed
// and the field table both read it, so the "seeded" column cannot drift away from the
// row.
var deviceProfileSeed = struct{ Name, Description, Category, Metadata string }{
	Name:        "Original name",
	Description: "Original description",
	Category:    "tracker",
	Metadata:    `{"fleet":"north"}`,
}

// The two renderings of the position declaration the family drives. They are the
// literal JSON the column holds, because that is what the harness compares — the
// encoder marshals LocationDeclaration with omitempty, so a field left nil is absent
// from the document rather than present as null.
const (
	seededLocation   = `{"expectedAccuracyMeters":7.25,"expectedUpdateIntervalSeconds":60}`
	replacedLocation = `{"expectedAccuracyMeters":1.5}`
)

// locationField declares the profile's position declaration for the harness.
//
// 🔴 IT IS HAND-BUILT RATHER THAN COMING FROM ONE OF core's FIELD CONSTRUCTORS, and the
// reason is the type: this is the platform's only INPUT-OBJECT field carrying the three
// states, so there is no shared constructor to reach for. What it must still satisfy is
// the contract every other field does — Seeded, Replace and Cleared pairwise distinct,
// Set and SetNull both present — and the harness's anti-vacuity control checks that
// rather than trusting it.
//
// The value is carried as the rendered JSON in both directions: Set parses it back into
// a declaration, so the "sent with a value" state and the reading the harness compares
// against cannot be two different spellings of one document.
func locationField() putest.Field {
	return putest.Field{
		Name: "location", Seeded: seededLocation, Replace: replacedLocation,
		Cleared: nullMarker,
		Kind:    putest.Clearable,
		Set: func(req any, v string) {
			var decl LocationDeclaration
			if err := json.Unmarshal([]byte(v), &decl); err != nil {
				panic("the location field was declared with a value that is not a rendered " +
					"declaration: " + v)
			}
			req.(*DeviceProfileUpdateRequest).Location = OptionalLocationDeclarationOf(decl)
		},
		SetNull: func(req any) {
			req.(*DeviceProfileUpdateRequest).Location = ClearedLocationDeclaration()
		},
	}
}

func deviceProfileFamily() putest.Family[*Api] {
	return putest.Family[*Api]{
		Name:    "deviceProfile",
		Token:   "dp-1",
		Migrate: deviceProfileTables,
		Seed: func(t *testing.T, api *Api, ctx context.Context) {
			var decl LocationDeclaration
			if err := json.Unmarshal([]byte(seededLocation), &decl); err != nil {
				t.Fatalf("the seeded location is not a rendered declaration: %v", err)
			}
			if _, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{
				Token: "dp-1", Name: strp(deviceProfileSeed.Name),
				Description: strp(deviceProfileSeed.Description),
				Category:    strp(deviceProfileSeed.Category),
				Metadata:    strp(deviceProfileSeed.Metadata),
				Location:    &decl,
			}); err != nil {
				t.Fatalf("seed device profile: %v", err)
			}
		},
		Read: func(t *testing.T, api *Api, ctx context.Context) map[string]string {
			rows, err := api.DeviceProfilesByToken(ctx, []string{"dp-1"})
			e := requireOne(t, "device profile", rows, err)
			return map[string]string{
				"name":        nullStr(e.Name),
				"description": nullStr(e.Description),
				"category":    nullStr(e.Category),
				"metadata":    jsonStr(e.Metadata),
				"location":    jsonStr(e.LocationDeclaration),
			}
		},
		NewRequest: func() any { return new(DeviceProfileUpdateRequest) },
		Update: func(api *Api, ctx context.Context, token string, req any) error {
			_, err := api.UpdateDeviceProfile(ctx, token, req.(*DeviceProfileUpdateRequest))
			return err
		},
		Fields: []putest.Field{
			putest.OptionalStringField("name", deviceProfileSeed.Name, "Renamed",
				func(r *DeviceProfileUpdateRequest) *dcgraphql.OptionalString { return &r.Name }),
			putest.OptionalStringField("description", deviceProfileSeed.Description, "Rewritten",
				func(r *DeviceProfileUpdateRequest) *dcgraphql.OptionalString { return &r.Description }),
			putest.OptionalStringField("category", deviceProfileSeed.Category, "gateway",
				func(r *DeviceProfileUpdateRequest) *dcgraphql.OptionalString { return &r.Category }),
			putest.OptionalStringField("metadata", deviceProfileSeed.Metadata, `{"fleet":"south"}`,
				func(r *DeviceProfileUpdateRequest) *dcgraphql.OptionalString { return &r.Metadata }),
			locationField(),
		},
	}
}

// credentialValueOf reads a credential's password back for the partial-update families: the
// candidate it verifies, or the seed when the type holds no secret.
func credentialValueOf(e *DeviceCredential, seed string, candidates ...string) string {
	if !credentialRequiresSecret(e.CredentialType) {
		return seed
	}
	return secretStr(e.SecretDigest, append([]string{seed}, candidates...)...)
}

// credentialIdOf reads a credential's id back for the partial-update families: the id as
// stored for a type that keeps it as sent, and for an ACCESS_TOKEN the candidate token its
// digest is the digest of, or the digest itself when it is none of them.
func credentialIdOf(e *DeviceCredential, candidates ...string) string {
	if !accessTokenCredential(e.CredentialType) {
		return e.CredentialId
	}
	for _, c := range candidates {
		if e.CredentialId == testTokenDigest(e.TenantId, c) {
			return c
		}
	}
	return "unverified digest " + e.CredentialId
}
