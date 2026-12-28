// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package failedevents

import (
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/userclient"
)

// An event-management that predates replay is recognised from the refusal's structure,
// not from its printed text: userclient no longer prints a server's or validator's message.
func TestReplayOnAnOldServerNamesTheUpgrade(t *testing.T) {
	for name, err := range map[string]error{
		"POST reached old pod":    &userclient.GraphQLError{Messages: []string{`Cannot query field "replayFailedEvents" on type "Mutation".`}, Codes: []string{"GRAPHQL_VALIDATION_FAILED"}},
		"status on old pod":       &userclient.GraphQLError{Messages: []string{`Cannot query field "failedEventReplay" on type "Query".`}, Codes: []string{""}},
		"OPTIONS reached old pod": &userclient.UnsupportedFeatureError{Detail: "this GraphQL operation", Messages: []string{`Unknown type "ReplayFailedEventsInput".`}},
	} {
		t.Run(name, func(t *testing.T) {
			got := replayServerError(err)
			if got == nil || !strings.Contains(got.Error(), "requires an upgraded event-management API") {
				t.Fatalf("expected the upgrade message, got %v", got)
			}
		})
	}
	for _, field := range []string{"failedEventReplayAvailable", "failedEventReplays"} {
		got := replayServerError(&userclient.GraphQLError{Messages: []string{`Cannot query field "` + field + `" on type "Query".`}, Codes: []string{""}})
		if got == nil || !strings.Contains(got.Error(), "does not support failed-event replay") {
			t.Fatalf("%s: expected the unsupported message, got %v", field, got)
		}
	}
	other := &userclient.GraphQLError{Messages: []string{"permission denied"}}
	if got := replayServerError(other); !errors.Is(got, other) {
		t.Fatalf("an unrelated refusal must pass through, got %v", got)
	}
}
