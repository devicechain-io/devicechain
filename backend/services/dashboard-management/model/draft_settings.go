// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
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
	// Exact JSON keys match the editor. A missing, null or non-object canvas has no
	// depth. The values themselves are opaque, including settings from future editors.
	var board, canvas map[string]json.RawMessage
	_ = json.Unmarshal(definition, &board)
	_ = json.Unmarshal(board["canvas"], &canvas)
	present := func(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }
	return map[DashboardSetting]bool{
		DashboardSettingCanvasDepth: present(canvas["depth"]),
		DashboardSettingBroadcast:   present(board["broadcast"]),
	}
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
