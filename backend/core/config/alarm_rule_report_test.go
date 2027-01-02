// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"testing"
)

func TestAlarmRuleReportDefaultsOff(t *testing.T) {
	for _, value := range []string{"", "false", "true"} {
		t.Setenv("DC_ALARM_RULE_REPORT_PREVIEW", value)
		on, err := AlarmRuleReportPreviewEnabled(os.Getenv)
		if err != nil || on != (value == "true") {
			t.Errorf("switch %q gave %v, %v", value, on, err)
		}
	}
}

func TestAlarmRuleReportRefusesInvalidSwitch(t *testing.T) {
	for _, value := range []string{"TRUE", "1", " true", "false ", "yes"} {
		t.Setenv("DC_ALARM_RULE_REPORT_PREVIEW", value)
		if on, err := AlarmRuleReportPreviewEnabled(os.Getenv); err == nil || on {
			t.Errorf("accepted %q at startup", value)
		}
	}
}
