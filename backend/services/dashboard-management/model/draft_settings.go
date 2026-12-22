// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"gorm.io/datatypes"
)

// DashboardSetting names a protected setting in a dashboard definition.
type DashboardSetting string

const (
	DashboardSettingCanvasDepth DashboardSetting = "CANVAS_DEPTH"
	DashboardSettingBroadcast   DashboardSetting = "BROADCAST"
)

func (DashboardSetting) ImplementsGraphQLType(name string) bool { return name == "DashboardSetting" }

func (s *DashboardSetting) UnmarshalGraphQL(input any) error {
	value, _ := input.(string)
	switch setting := DashboardSetting(value); setting {
	case DashboardSettingCanvasDepth, DashboardSettingBroadcast:
		*s = setting
		return nil
	default:
		return fmt.Errorf("invalid DashboardSetting %v", input)
	}
}

// ErrDashboardSettingClearRequired identifies a removal without explicit, versioned intent.
var ErrDashboardSettingClearRequired = &dashboardSettingClearError{}

type dashboardSettingClearError struct{}

func (*dashboardSettingClearError) Error() string {
	return "To clear a dashboard setting, send clearSettings with the current expectedUpdatedAt. " +
		"Please reload the console before saving again. External editors must preserve canvas.depth and broadcast unless clearing them explicitly."
}

func (*dashboardSettingClearError) Extensions() map[string]any {
	return map[string]any{"code": "DASHBOARD_SETTING_CLEAR_REQUIRED"}
}

func replaceableSettings(definition datatypes.JSON) map[DashboardSetting]bool {
	// Match the editor's exact keys and its normalization of optional settings.
	var board, canvas map[string]json.RawMessage
	_ = json.Unmarshal(definition, &board)
	_ = json.Unmarshal(board["canvas"], &canvas)
	var depth string
	_ = json.Unmarshal(canvas["depth"], &depth)
	return map[DashboardSetting]bool{
		DashboardSettingCanvasDepth: depth == "solid" || depth == "glass",
		DashboardSettingBroadcast:   hasBroadcastShow(board["broadcast"]),
	}
}

// Match parseBroadcastShow in frontend/packages/dashboards/src/broadcast.ts.
// Every scene must parse. Optional show metadata can be ignored by the editor.
func hasBroadcastShow(raw json.RawMessage) bool {
	var show map[string]json.RawMessage
	var scenes []map[string]json.RawMessage
	if json.Unmarshal(raw, &show) != nil || json.Unmarshal(show["scenes"], &scenes) != nil ||
		len(scenes) < 1 || len(scenes) > 24 {
		return false
	}
	for _, scene := range scenes {
		var title *string
		var duration float64
		var transition string
		if json.Unmarshal(scene["title"], &title) != nil || title == nil ||
			json.Unmarshal(scene["durationSeconds"], &duration) != nil ||
			duration < 3 || duration > 300 || math.Trunc(duration) != duration ||
			json.Unmarshal(scene["transition"], &transition) != nil {
			return false
		}
		switch transition {
		case "push", "pan", "reveal":
		default:
			return false
		}
		if rawIDs, ok := scene["widgetIds"]; ok {
			var ids []string
			if json.Unmarshal(rawIDs, &ids) != nil || len(ids) < 1 || len(ids) > 4 || slices.Contains(ids, "") {
				return false
			}
		}
	}
	return true
}

func refuseImplicitSettingClear(current, replacement datatypes.JSON, clears []DashboardSetting) error {
	incoming := replaceableSettings(replacement)
	for setting, present := range replaceableSettings(current) {
		if present && !incoming[setting] && !slices.Contains(clears, setting) {
			return ErrDashboardSettingClearRequired
		}
	}
	return nil
}
