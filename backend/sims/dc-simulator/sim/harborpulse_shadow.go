// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"time"
)

const (
	HarborpulseIntentToken    = "hp-east-quay-dim-pin"
	HarborpulseIntentDim      = "dim"
	HarborpulseIntentPin      = "40"
	HarborpulseIntentDrift    = "65"
	HarborpulseIntentLamp     = "hp-light-east-1"
	HarborpulseIntentEditHour = 20.0

	HarborpulseDefectIntentPostedPlan  = "intent-plan-posted"
	HarborpulseDefectIntentWrongReport = "intent-shadow-report-wrong"
	HarborpulseDefectIntentWrongGroup  = "intent-group-off-by-one-zone"
	HarborpulseDefectIntentSkippedEdit = "intent-manual-edit-skipped"
)

const (
	createShadowIntent  = `mutation($r:IntentCreateRequest!){createIntent(request:$r){draftDigest}}`
	publishShadowIntent = `mutation($t:String!,$d:String!){publishIntent(token:$t,draftDigest:$d){lifecycle}}`
	readShadowLifecycle = `query($t:String!){intent(token:$t){lifecycle}}`
	queryShadowReady    = `{automationInfo{compilerBuild}}`
	writeShadowDim      = `mutation($r:EntityAttributeSetRequest!){setEntityAttribute(request:$r){value valueType lastUpdated}}`
	postShadowPlan      = `mutation($r:BulkChangeCreateRequest!){createBulkChange(request:$r){token}}`
)

// ScenarioShadowNight is the first night's ledger. Heads carry only acknowledged sim writes.
// A new immutable snapshot is published to /status after each beat.
type ScenarioShadowNight struct {
	PublishedAt time.Time                     `json:"publishedAt"`
	DriftFrom   time.Time                     `json:"driftFrom"`
	Heads       map[string]ScenarioShadowHead `json:"heads"`
	Hold        *ScenarioHoldRun              `json:"hold,omitempty"`
	draftDigest string
	posted      bool
}

// ScenarioShadowHead identifies a desired record by its value, write time and revision.
type ScenarioShadowHead struct {
	Value       string    `json:"value"`
	LastUpdated time.Time `json:"lastUpdated"`
	Revision    int       `json:"revision"`
}

// ResolveAutomation derives the chart's tenant route from the handshake.
func (e Endpoints) ResolveAutomation() (string, error) {
	u, err := url.Parse(e.DeviceMgmtGraphQL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/api/device-management/graphql" || u.RawPath != "" {
		return "", fmt.Errorf("cannot derive the Automation route from the chart's device-management endpoint")
	}
	u.Path = "/api/automation/graphql"
	return u.String(), nil
}

func (s *harborpulse) bootstrapShadowNight(ctx context.Context, rt *Runtime) error {
	if os.Getenv("DC_SIM_HARBORPULSE_SHADOW") != "1" {
		return nil
	}
	endpoint, err := rt.Endpoints.ResolveAutomation()
	if err != nil {
		return err
	}
	// Fail during bootstrap if the opt-in area or the sim tenant-admin's grant is absent.
	var ready struct {
		AutomationInfo *struct{ CompilerBuild string }
	}
	if err := rt.Session.Query(ctx, endpoint, queryShadowReady, nil, &ready); err != nil {
		return fmt.Errorf("Harborpulse SHADOW needs Automation: %w", err)
	}
	if ready.AutomationInfo == nil || ready.AutomationInfo.CompilerBuild == "" {
		return fmt.Errorf("Harborpulse SHADOW: missing automationInfo")
	}
	night := &ScenarioShadowNight{Heads: map[string]ScenarioShadowHead{}}
	// The new tenant's lamp profile declares dim as its sole configuration key.
	// These are the first per-device configuration revisions.
	for _, lamp := range HarborpulseGroupMembers()[HarborpulseAllLightsGroup] {
		head, err := setShadowDim(ctx, rt, lamp, HarborpulseIntentPin, 1)
		if err != nil {
			return err
		}
		night.Heads[lamp] = head
	}
	if os.Getenv("DC_SIM_HARBORPULSE_HOLDS") == "1" {
		if err := setupHarborpulseHolds(ctx, rt, night); err != nil {
			return err
		}
	}
	night.draftDigest, err = createHarborpulsePin(ctx, rt, endpoint, slices.Contains(s.defects.names, HarborpulseDefectIntentWrongGroup))
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.shadow = night
	s.mu.Unlock()
	return nil
}

func setShadowDim(ctx context.Context, rt *Runtime, lamp, value string, revision int) (ScenarioShadowHead, error) {
	var out struct {
		SetEntityAttribute struct {
			Value, ValueType string
			LastUpdated      time.Time
		}
	}
	req := map[string]any{"entityType": "device", "entity": lamp, "scope": "SHARED",
		"attrKey": HarborpulseIntentDim, "valueType": "LONG", "value": value}
	if err := rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, writeShadowDim, map[string]any{"r": req}, &out); err != nil {
		return ScenarioShadowHead{}, fmt.Errorf("write desired dim for %s: %w", lamp, err)
	}
	a := out.SetEntityAttribute
	if a.Value != value || a.ValueType != "LONG" || a.LastUpdated.IsZero() {
		return ScenarioShadowHead{}, fmt.Errorf("desired dim write for %s did not return its head", lamp)
	}
	return ScenarioShadowHead{Value: value, LastUpdated: a.LastUpdated, Revision: revision}, nil
}

func (s *harborpulse) tickShadowNight(ctx context.Context, rt *Runtime, elapsed time.Duration) error {
	s.mu.Lock()
	current := s.shadow
	s.mu.Unlock()
	hour := harborHourOf(elapsed, s.dayLength)
	if current == nil || harborDayOf(elapsed, s.dayLength) != 0 || hour < 18 || hour >= 23 {
		return nil
	}
	night := *current
	if night.PublishedAt.IsZero() {
		if err := publishHarborpulsePin(ctx, rt, night.draftDigest); err != nil {
			return err
		}
		night.PublishedAt = s.now().UTC()
		s.mu.Lock()
		s.shadow = &night
		s.mu.Unlock()
		return nil
	}
	if hour >= HarborpulseIntentEditHour && night.DriftFrom.IsZero() {
		if !slices.Contains(s.defects.names, HarborpulseDefectIntentSkippedEdit) {
			head, err := setShadowDim(ctx, rt, HarborpulseIntentLamp, HarborpulseIntentDrift, night.Heads[HarborpulseIntentLamp].Revision+1)
			if err != nil {
				return err
			}
			night.Heads = maps.Clone(night.Heads)
			night.Heads[HarborpulseIntentLamp] = head
			night.DriftFrom = head.LastUpdated
		} else {
			night.DriftFrom = s.now().UTC()
		}
	}
	if night.DriftFrom != current.DriftFrom {
		s.mu.Lock()
		s.shadow = &night
		s.mu.Unlock()
		return nil
	}
	if hour >= 22 && !night.DriftFrom.IsZero() && !night.posted && slices.Contains(s.defects.names, HarborpulseDefectIntentPostedPlan) {
		if err := postHarborpulsePin(ctx, rt); err != nil {
			return err
		}
		posted := night
		posted.posted = true
		s.mu.Lock()
		s.shadow = &posted
		s.mu.Unlock()
	}
	return nil
}

func createHarborpulsePin(ctx context.Context, rt *Runtime, endpoint string, wrongGroup bool) (string, error) {
	group := HarborpulseEastLightsGroup
	if wrongGroup {
		group = HarborpulseAllLightsGroup
	}
	version := rt.GroupVersions[group]
	if version < 1 {
		return "", fmt.Errorf("Harborpulse SHADOW: no published version for group %s", group)
	}
	spec := fmt.Sprintf(`{"target":{"groupToken":%q,"groupVersion":%d},"point":{"configKey":%q},"value":{"valueType":"LONG","value":%q},"class":"SCHEDULE","ceiling":{"maxDevices":100},"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":50,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":0}}`,
		group, version, HarborpulseIntentDim, HarborpulseIntentPin)
	var draft struct{ CreateIntent struct{ DraftDigest string } }
	req := map[string]any{"token": HarborpulseIntentToken, "name": "East Quay dim pin", "spec": spec}
	if err := rt.Session.Query(ctx, endpoint, createShadowIntent, map[string]any{"r": req}, &draft); err != nil {
		return "", fmt.Errorf("create Harborpulse intent: %w", err)
	}
	digest := draft.CreateIntent.DraftDigest
	if digest == "" {
		return "", fmt.Errorf("Harborpulse intent has no draft digest")
	}
	return digest, nil
}

func publishHarborpulsePin(ctx context.Context, rt *Runtime, digest string) error {
	endpoint, err := rt.Endpoints.ResolveAutomation()
	if err != nil {
		return err
	}
	var published struct{ PublishIntent struct{ Lifecycle string } }
	if err := rt.Session.Query(ctx, endpoint, publishShadowIntent, map[string]any{"t": HarborpulseIntentToken, "d": digest}, &published); err != nil {
		// Publication may have committed before the response was lost.
		var got struct{ Intent struct{ Lifecycle string } }
		if readErr := rt.Session.Query(ctx, endpoint, readShadowLifecycle, map[string]any{"t": HarborpulseIntentToken}, &got); readErr == nil &&
			got.Intent.Lifecycle == "SHADOW" {
			return nil
		}
		return fmt.Errorf("publish Harborpulse intent: %w", err)
	}
	if published.PublishIntent.Lifecycle != "SHADOW" {
		return fmt.Errorf("Harborpulse intent published as %q, want SHADOW", published.PublishIntent.Lifecycle)
	}
	return nil
}

// The planted control sends the real create request using this tenant's own identity.
// Keeping the draft unstarted preserves the drift fixture for the observation judge.
func postHarborpulsePin(ctx context.Context, rt *Runtime) error {
	req := map[string]any{"token": "hp-shadow-post-control", "name": "Harborpulse planted plan post", "kind": "config.set",
		"configSet":    map[string]string{"key": HarborpulseIntentDim, "value": HarborpulseIntentPin, "valueType": "LONG"},
		"deviceTokens": []string{HarborpulseIntentLamp}}
	var out json.RawMessage
	return rt.Session.Query(ctx, rt.Endpoints.DeviceMgmtGraphQL, postShadowPlan, map[string]any{"r": req}, &out)
}
