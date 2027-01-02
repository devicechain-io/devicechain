// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
)

func TestOutcomePreviewDefaultOff(t *testing.T) {
	var api model.Api
	t.Setenv("DC_INTENT_EXECUTION_PREVIEW_ENABLED", "true")
	const key = "DC_OUTCOME_INTENTS_PREVIEW"
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	if err := configureIntentPreviews(&api); api.OutcomePreview || !api.IntentActing || err != nil {
		t.Fatalf("unset: enabled=%t, err=%v", api.OutcomePreview, err)
	}
	for _, value := range []string{"true", "false"} {
		t.Setenv(key, value)
		if err := configureIntentPreviews(&api); api.OutcomePreview != (value == "true") || err != nil {
			t.Fatalf("%q: enabled=%t, err=%v", value, api.OutcomePreview, err)
		}
	}
}

func TestOutcomePreviewStrict(t *testing.T) {
	var api model.Api
	t.Setenv("DC_INTENT_EXECUTION_PREVIEW_ENABLED", "true")
	const key = "DC_OUTCOME_INTENTS_PREVIEW"
	for _, value := range []string{"yes", "", "1", "TRUE", " true"} {
		t.Setenv(key, value)
		if err := configureIntentPreviews(&api); api.OutcomePreview || err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%q: enabled=%t, err=%v", value, api.OutcomePreview, err)
		}
	}
}
