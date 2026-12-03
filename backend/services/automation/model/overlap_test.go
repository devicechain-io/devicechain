// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
)

func TestOverlapWithoutSizeIsExplicitlyUnknown(t *testing.T) {
	f := &fakeSeam{digests: []reply{{digest: accepted(7)}}, intersects: map[string][]reply{"other-group": {overlapping()}}}
	req := draftRequest(t, intent.LifecycleDraft, competing(20, "other-group", intent.LifecycleShadow))
	_, err := run(t, req, f, DefaultRulings())
	e := wantCode(t, err, CodeOverlappingIntent)
	ext := e.Extensions()
	if ext["otherIntentToken"] != "other-20" || ext["overlapSize"] != "unknown" || !strings.Contains(e.Message, "unknown") {
		t.Fatalf("missing unknown overlap size: %v (%s)", ext, e.Message)
	}
	if _, exists := ext["overlapCount"]; exists {
		t.Fatalf("unknown must not be a numeric count: %v", ext)
	}
}
