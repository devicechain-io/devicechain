// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package profilecheck confirms device-profile tokens against device-management, over a
// service token scoped to device:read and the caller's tenant.
package profilecheck

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-update-management/model"
)

// Querier is the slice of svcclient.Client this package uses.
type Querier interface {
	Query(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any) error
}

// Checker implements model.ProfileChecker.
type Checker struct {
	client Querier
	url    string
}

var _ Querier = (*svcclient.Client)(nil)

// New builds a checker that asks the device-management GraphQL endpoint at graphqlURL.
func New(client Querier, graphqlURL string) *Checker {
	return &Checker{client: client, url: graphqlURL}
}

const profilesByToken = `query($tokens: [String!]!) { deviceProfilesByToken(tokens: $tokens) { token } }`

// Missing returns the requested tokens that are not device profiles in the tenant. An
// error means the answer could not be obtained; it is never reported as "none missing".
func (c *Checker) Missing(ctx context.Context, tenant string, tokens []string) ([]string, error) {
	var out struct {
		DeviceProfilesByToken []struct {
			Token string `json:"token"`
		} `json:"deviceProfilesByToken"`
	}
	if err := c.client.Query(ctx, c.url, tenant, profilesByToken, map[string]any{"tokens": tokens}, &out); err != nil {
		return nil, fmt.Errorf("device-management profile lookup: %w", err)
	}
	found := make(map[string]bool, len(out.DeviceProfilesByToken))
	for _, p := range out.DeviceProfilesByToken {
		found[p.Token] = true
	}
	var missing []string
	for _, t := range tokens {
		if !found[t] {
			missing = append(missing, t)
		}
	}
	return missing, nil
}

// deviceFacts reads the device and, in the same request, its scope anchors (ADR-081) — the
// stamp an assignment is written with. One request, so the two describe the device as one
// read saw it.
const deviceFacts = `query($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) { id createdAt token enabled deviceType { profile { token } } }
  deviceScopeAnchors(deviceTokens: $tokens) { deviceToken anchors }
}`

var physicalDeviceFacts = strings.Replace(deviceFacts, "deviceTokens: $tokens) { deviceToken anchors }",
	"deviceTokens: $tokens, physicalUnit: true) { deviceToken anchors unit { tenant deviceId generation } }", 1)

// scopeAnchors is one deviceScopeAnchors row, with its unit when the query asked for it.
type scopeAnchors struct {
	DeviceToken string   `json:"deviceToken"`
	Anchors     []string `json:"anchors"`
	Unit        *struct {
		Tenant, DeviceID string
		Generation       *string
	}
}

func (a scopeAnchors) unit(tenant string) (unitswap.ResolvedUnit, error) {
	if a.Unit == nil || a.Unit.Generation == nil || a.Anchors == nil || a.Unit.Tenant != tenant {
		return unitswap.ResolvedUnit{}, unitswap.ErrUnavailable
	}
	id, idErr := deviceIncarnation(a.Unit.DeviceID)
	generation, genErr := strconv.ParseUint(*a.Unit.Generation, 10, min(63, strconv.IntSize))
	if idErr != nil || genErr != nil || uint64(uint(id)) != id {
		return unitswap.ResolvedUnit{}, unitswap.ErrUnavailable
	}
	return unitswap.ResolvedUnit{Tenant: tenant, DeviceID: uint(id), Generation: uint(generation), Anchors: a.Anchors}, nil
}

// DeviceOf implements model.DeviceLookup: the token of the device-profile a device resolves
// through (empty for a device whose type has none), whether an operator has disabled it, and
// found=false for a device the tenant does not have, and its scope anchors. An error means the
// answer could not be obtained; it is never reported as a device that does not exist or one
// that is enabled — nor as a device nobody owns, which an answer missing the anchors would be
// read as.
func (c *Checker) DeviceOf(ctx context.Context, tenant, deviceToken string) (model.DeviceFacts, bool, error) {
	return c.deviceOf(ctx, tenant, deviceToken, false)
}

func (c *Checker) DeviceUnitOf(ctx context.Context, tenant, deviceToken string) (model.DeviceFacts, bool, error) {
	return c.deviceOf(ctx, tenant, deviceToken, true)
}

func (c *Checker) deviceOf(ctx context.Context, tenant, deviceToken string, physical bool) (facts model.DeviceFacts, found bool, err error) {
	var out struct {
		DevicesByToken []struct {
			Token      string `json:"token"`
			ID         string `json:"id"`
			CreatedAt  string `json:"createdAt"`
			Enabled    *bool  `json:"enabled"`
			DeviceType struct {
				Profile *struct {
					Token string `json:"token"`
				} `json:"profile"`
			} `json:"deviceType"`
		} `json:"devicesByToken"`
		DeviceScopeAnchors *[]scopeAnchors `json:"deviceScopeAnchors"`
	}
	query := deviceFacts
	if physical {
		query = physicalDeviceFacts
	}
	if err := c.client.Query(ctx, c.url, tenant, query, map[string]any{"tokens": []string{deviceToken}}, &out); err != nil {
		return model.DeviceFacts{}, false, fmt.Errorf("device-management device lookup: %w", err)
	}
	for _, d := range out.DevicesByToken {
		if d.Token != deviceToken {
			continue
		}
		// `enabled` is non-null in the schema; an answer without it is not "enabled".
		if d.Enabled == nil {
			return model.DeviceFacts{}, false, errors.New("device-management device lookup: the answer carries no enabled flag")
		}
		id, err := deviceIncarnation(d.ID)
		if err != nil {
			return model.DeviceFacts{}, false, err
		}
		facts.Incarnation = id
		facts.CreatedAt, err = time.Parse(time.RFC3339, d.CreatedAt)
		if err != nil || facts.CreatedAt.IsZero() {
			return model.DeviceFacts{}, false, fmt.Errorf("device-management device lookup: invalid createdAt %q", d.CreatedAt)
		}
		facts.Disabled = !*d.Enabled
		if d.DeviceType.Profile != nil {
			facts.Profile = d.DeviceType.Profile.Token
		}
		if out.DeviceScopeAnchors == nil {
			return model.DeviceFacts{}, false, errors.New("device-management device lookup: the answer carries no anchors")
		}
		facts.Anchors = []string{}
		for _, a := range *out.DeviceScopeAnchors {
			if a.DeviceToken == deviceToken {
				facts.Anchors = append(facts.Anchors, a.Anchors...)
				if physical {
					unit, err := a.unit(tenant)
					if err != nil || facts.Unit != nil || uint64(unit.DeviceID) != facts.Incarnation {
						return model.DeviceFacts{}, false, unitswap.ErrUnavailable
					}
					facts.Unit = &unit
				}
			}
		}
		if physical && facts.Unit == nil {
			return model.DeviceFacts{}, false, unitswap.ErrUnavailable
		}
		return facts, true, nil
	}
	return model.DeviceFacts{}, false, nil
}

// resolveDeviceGroupTargets walks a group's device members by KEYSET cursor (the contract command
// delivery's batches rely on): offset paging would silently skip a member that stays in the group
// while an earlier one leaves.
const resolveDeviceGroupTargets = `query($groupToken: String!, $version: Int, $afterId: String, $limit: Int!) {
  resolveDeviceGroupTargets(groupToken: $groupToken, version: $version, afterId: $afterId, limit: $limit) {
    rejected
    code
    reason
    deviceTokens
    nextCursor
    resolvedVersion
  }
}`

// ResolveGroupTargets implements model.GroupResolver: one page of a group's device members.
//
// A REJECTION (no such group, not a device group, never published) is a decided fact carried on
// the page; a transport or availability failure is an error the caller fails closed on. `rejected`
// is decoded through a pointer because it is non-null in the schema: an answer without it is a
// broken response, and reading it as false would turn it into a resolved, EMPTY group.
func (c *Checker) ResolveGroupTargets(ctx context.Context, groupToken string, version *int32,
	afterCursor string, limit int) (*model.GroupTargetPage, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, errors.New("device-management group lookup: no tenant in context")
	}
	var out struct {
		ResolveDeviceGroupTargets struct {
			Rejected        *bool    `json:"rejected"`
			Code            *string  `json:"code"`
			Reason          *string  `json:"reason"`
			DeviceTokens    []string `json:"deviceTokens"`
			NextCursor      *string  `json:"nextCursor"`
			ResolvedVersion *int32   `json:"resolvedVersion"`
		} `json:"resolveDeviceGroupTargets"`
	}
	vars := map[string]any{"groupToken": groupToken, "limit": limit, "version": nil, "afterId": nil}
	if version != nil {
		vars["version"] = *version
	}
	if afterCursor != "" {
		vars["afterId"] = afterCursor
	}
	if err := c.client.Query(ctx, c.url, tenant, resolveDeviceGroupTargets, vars, &out); err != nil {
		return nil, fmt.Errorf("device-management group lookup: %w", err)
	}
	page := out.ResolveDeviceGroupTargets
	if page.Rejected == nil {
		return nil, errors.New("device-management group lookup: the answer carries no rejected verdict")
	}
	resolved := &model.GroupTargetPage{Rejected: *page.Rejected, DeviceTokens: page.DeviceTokens,
		ResolvedVersion: page.ResolvedVersion}
	if page.Code != nil {
		resolved.Code = *page.Code
	}
	if page.Reason != nil {
		resolved.Reason = *page.Reason
	}
	if page.NextCursor != nil {
		resolved.NextCursor = *page.NextCursor
	}
	return resolved, nil
}

const incarnationChunk = 100
const deviceIncarnations = `query($tokens: [String!]!) { devicesByToken(tokens: $tokens) { id token } }`

var _ model.DeviceIncarnationLookup = (*Checker)(nil)

func deviceIncarnation(raw string) (uint64, error) {
	id, err := strconv.ParseUint(raw, 10, 63)
	if err != nil || id == 0 {
		return 0, fmt.Errorf("device-management device lookup: invalid id %q", raw)
	}
	return id, nil
}

// DeviceIncarnations freezes identities with one devicesByToken query per bounded chunk.
// A returned invalid id is an error, never absence; only tokens omitted from a valid list are absent.
func (c *Checker) DeviceIncarnations(ctx context.Context, tenant string, tokens []string) (map[string]uint64, error) {
	if len(tokens) > model.MaxRolloutTargets {
		return nil, errors.New("device incarnation lookup exceeds rollout target bound")
	}
	found := make(map[string]uint64, len(tokens))
	for start := 0; start < len(tokens); start += incarnationChunk {
		chunk := tokens[start:min(start+incarnationChunk, len(tokens))]
		var out struct {
			DevicesByToken *[]struct {
				Token string `json:"token"`
				ID    string `json:"id"`
			} `json:"devicesByToken"`
		}
		if err := c.client.Query(ctx, c.url, tenant, deviceIncarnations, map[string]any{"tokens": chunk}, &out); err != nil {
			return nil, fmt.Errorf("device-management incarnation lookup: %w", err)
		}
		if out.DevicesByToken == nil {
			return nil, errors.New("device-management incarnation lookup: the answer carries no devices list")
		}
		requested := make(map[string]bool, len(chunk))
		for _, token := range chunk {
			requested[token] = true
		}
		for _, d := range *out.DevicesByToken {
			if !requested[d.Token] {
				return nil, fmt.Errorf("device-management incarnation lookup: unexpected or duplicate token %q", d.Token)
			}
			delete(requested, d.Token)
			id, err := deviceIncarnation(d.ID)
			if err != nil {
				return nil, err
			}
			found[d.Token] = id
		}
	}
	return found, nil
}

const deviceUnits = `query($tokens: [String!]!) {
  deviceScopeAnchors(deviceTokens: $tokens, physicalUnit: true) { deviceToken anchors unit { tenant deviceId generation } }
}`

var _ model.DeviceUnitsLookup = (*Checker)(nil)

// DeviceUnitsOf resolves physical units with one query per chunk, as DeviceIncarnations does.
func (c *Checker) DeviceUnitsOf(ctx context.Context, tenant string, tokens []string) (map[string]unitswap.ResolvedUnit, error) {
	units := make(map[string]unitswap.ResolvedUnit, len(tokens))
	for chunk := range slices.Chunk(tokens, incarnationChunk) {
		var out struct {
			DeviceScopeAnchors *[]scopeAnchors `json:"deviceScopeAnchors"`
		}
		if err := c.client.Query(ctx, c.url, tenant, deviceUnits, map[string]any{"tokens": chunk}, &out); err != nil {
			return nil, fmt.Errorf("device-management unit lookup: %w", err)
		}
		if out.DeviceScopeAnchors == nil {
			return nil, errors.New("device-management unit lookup: the answer carries no units")
		}
		for _, a := range *out.DeviceScopeAnchors {
			unit, err := a.unit(tenant)
			if _, twice := units[a.DeviceToken]; err != nil || twice || !slices.Contains(chunk, a.DeviceToken) {
				return nil, unitswap.ErrUnavailable
			}
			units[a.DeviceToken] = unit
		}
	}
	return units, nil
}

const tokenIncarnation = `query($tokens: [String!]!) { devicesByToken(tokens: $tokens) { id token tokenIncarnationOpenedAt } }`

var _ model.TokenIncarnationLookup = (*Checker)(nil)

// TokenIncarnationOpened implements model.TokenIncarnationLookup. It is a request of its own,
// asked only for an inventory report after the rollout fence has been raised.
func (c *Checker) TokenIncarnationOpened(ctx context.Context, tenant, deviceToken string) (uint64, *time.Time, bool, error) {
	var out struct {
		DevicesByToken []struct {
			ID                       string          `json:"id"`
			Token                    string          `json:"token"`
			TokenIncarnationOpenedAt json.RawMessage `json:"tokenIncarnationOpenedAt"`
		} `json:"devicesByToken"`
	}
	if err := c.client.Query(ctx, c.url, tenant, tokenIncarnation, map[string]any{"tokens": []string{deviceToken}}, &out); err != nil {
		return 0, nil, false, fmt.Errorf("device-management token incarnation lookup: %w", err)
	}
	for _, d := range out.DevicesByToken {
		if d.Token != deviceToken {
			continue
		}
		id, err := deviceIncarnation(d.ID)
		if err != nil {
			return 0, nil, false, err
		}
		if string(d.TokenIncarnationOpenedAt) == "null" {
			return id, nil, true, nil
		}
		var value string
		if err := json.Unmarshal(d.TokenIncarnationOpenedAt, &value); err != nil {
			return 0, nil, false, fmt.Errorf("device-management token incarnation lookup: invalid opening: %w", err)
		}
		opened, err := time.Parse(time.RFC3339Nano, value)
		if err != nil || opened.IsZero() {
			return 0, nil, false, fmt.Errorf("device-management token incarnation lookup: invalid opening %q", value)
		}
		return id, &opened, true, nil
	}
	return 0, nil, false, nil
}

// timezoneAttribute is the attribute that names a device's or an area's IANA time zone.
const timezoneAttribute = "timezone"

// timezoneBatch is how many entities one request names: each is an alias of one root field, and the
// server refuses a query over either limit.
const timezoneBatch = min(graphql.DefaultGraphQLMaxFieldAliases, graphql.DefaultGraphQLMaxQueryRootFields)

var _ model.TimezoneLookup = (*Checker)(nil)

// DeviceTimezones implements model.TimezoneLookup: the timezone attribute of each device, else of the
// first of its areas (by token) that has one. Only values the platform sets count, SERVER before
// SHARED; one the device reports about itself does not decide when it is updated.
func (c *Checker) DeviceTimezones(ctx context.Context, tenant string, deviceTokens []string) (map[string]string, error) {
	zones, err := c.timezonesOf(ctx, tenant, "device", deviceTokens)
	if err != nil {
		return nil, err
	}
	rest := slices.DeleteFunc(slices.Clone(deviceTokens), func(d string) bool { return zones[d] != "" })
	if len(rest) == 0 {
		return zones, nil
	}
	var out struct {
		DeviceScopeAnchors *[]struct {
			DeviceToken string   `json:"deviceToken"`
			Anchors     []string `json:"anchors"`
		} `json:"deviceScopeAnchors"`
	}
	if err := c.client.Query(ctx, c.url, tenant, deviceAnchors, map[string]any{"tokens": rest}, &out); err != nil {
		return nil, fmt.Errorf("device-management area lookup: %w", err)
	}
	if out.DeviceScopeAnchors == nil {
		return nil, errors.New("device-management area lookup: the answer carries no anchors")
	}
	areas := map[string][]string{}
	var all []string
	for _, a := range *out.DeviceScopeAnchors {
		for _, anchor := range slices.Sorted(slices.Values(a.Anchors)) {
			if area, ok := strings.CutPrefix(anchor, "area:"); ok {
				areas[a.DeviceToken] = append(areas[a.DeviceToken], area)
				all = append(all, area)
			}
		}
	}
	slices.Sort(all)
	areaZones, err := c.timezonesOf(ctx, tenant, "area", slices.Compact(all))
	if err != nil {
		return nil, err
	}
	for device, own := range areas {
		for _, area := range own {
			if zones[device] == "" && areaZones[area] != "" {
				zones[device] = areaZones[area]
			}
		}
	}
	return zones, nil
}

const deviceAnchors = `query($tokens: [String!]!) { deviceScopeAnchors(deviceTokens: $tokens) { deviceToken anchors } }`

// timezoneQuery reads one entity per alias: e0 for the variable $e0, and so on. entityAttributes takes
// a single entity, and without one it answers with every entity of the tenant.
func timezoneQuery(n int) string {
	var vars, fields strings.Builder
	for i := range n {
		fmt.Fprintf(&vars, ", $e%d: String!", i)
		fmt.Fprintf(&fields, "\n  e%d: entityAttributes(criteria: {pageNumber: 1, pageSize: 10, entityType: $type, entity: $e%d, attrKeys: $keys}) { results { scope value } }", i, i)
	}
	return "query($type: String!, $keys: [String!]!" + vars.String() + ") {" + fields.String() + "\n}"
}

func (c *Checker) timezonesOf(ctx context.Context, tenant, entityType string, entities []string) (map[string]string, error) {
	zones := map[string]string{}
	for chunk := range slices.Chunk(entities, timezoneBatch) {
		vars := map[string]any{"type": entityType, "keys": []string{timezoneAttribute}}
		for i, entity := range chunk {
			vars[fmt.Sprintf("e%d", i)] = entity
		}
		out := map[string]*struct {
			Results []struct {
				Scope string  `json:"scope"`
				Value *string `json:"value"`
			} `json:"results"`
		}{}
		if err := c.client.Query(ctx, c.url, tenant, timezoneQuery(len(chunk)), vars, &out); err != nil {
			return nil, fmt.Errorf("device-management time zone lookup: %w", err)
		}
		for i, entity := range chunk {
			answer := out[fmt.Sprintf("e%d", i)]
			if answer == nil {
				return nil, errors.New("device-management time zone lookup: the answer carries no attributes")
			}
			byScope := map[string]string{}
			for _, a := range answer.Results {
				if a.Value != nil {
					byScope[a.Scope] = strings.TrimSpace(*a.Value)
				}
			}
			if zone := cmp.Or(byScope["SERVER"], byScope["SHARED"]); zone != "" {
				zones[entity] = zone
			}
		}
	}
	return zones, nil
}
