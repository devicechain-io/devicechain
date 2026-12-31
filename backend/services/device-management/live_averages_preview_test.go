// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
)

func TestLiveAveragesPreviewSwitch(t *testing.T) {
	const key = "DC_LIVE_AVERAGES_PREVIEW"
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		t.Setenv(key, value)
		var api model.Api
		if err := configureIntentPreviews(&api); err != nil || api.LiveAverages != want {
			t.Errorf("%q: on=%t, err=%v", value, api.LiveAverages, err)
		}
	}
	for _, value := range []string{"yes", "1", "TRUE", " true"} {
		t.Setenv(key, value)
		var api model.Api
		if err := configureIntentPreviews(&api); err == nil || api.LiveAverages {
			t.Errorf("%q: on=%t, err=%v", value, api.LiveAverages, err)
		}
	}
}
