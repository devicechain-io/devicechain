// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sdldesc_test

import (
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-docsgql/sdldesc"
)

func TestPreviewSurfaceDescriptionsAreComplete(t *testing.T) {
	// Check each operation and its arguments, and each dedicated type and its members.
	// Shared pagination stays covered even where a Preview operation uses it.
	surfaces := map[string][]string{
		"user-management": {
			"Mutation.proposeAssistantAlarmAck", "AssistantAckOutcome", "AssistantAckPreview",
		},
		"device-management": {
			"AgentAlarmProposalPreview",
			"Query.buildingView", "BuildingView", "BuildingViewFloor", "BuildingViewRoom",
			"BuildingViewCorner", "BuildingViewDevice", "BuildingViewPosition",
			"Query.buildingReportedPositions", "BuildingReportedPosition", "BuildingReportedPositionStatus",
			"GeoFence.roomOwner", "RoomFenceOwner",
			"BuildingPlan.roomFences", "RoomFence", "RoomFenceRequest", "RoomFenceChange",
			"Query.previewBuildingPublication", "Mutation.bindRoomFence", "Mutation.retireRoomFence",
			"Mutation.publishBuilding", "Mutation.refreshBuildingFrame",
			"Query.previewDelegatedAlarmAck", "Query.delegatedAlarmAckReceipt",
			"Query.delegatedAlarmAckReceipts", "Query.delegatedAlarmAckForReview",
			"Mutation.submitDelegatedAlarmAck", "Mutation.approveDelegatedAlarmAck",
			"Mutation.rejectDelegatedAlarmAck", "DelegatedAlarmAckInput", "DelegatedAlarmAckTarget",
			"DelegatedAlarmAckPreview", "DelegatedAlarmAckReceipt", "DelegatedAlarmAckReceiptPage",
			"PaginationInput", "SearchResultsPagination",
			"Alarm.assignment", "AlarmSearchCriteria.owner", "AlarmCountCriteria.owner", "AlarmOwnerFilter",
			"Query.alarmAssignmentHistory", "Mutation.setAlarmOwner", "AlarmOwnerTarget", "AlarmAssignment",
			"AlarmAssignmentHistoryPage", "AlarmAssignmentChange",
		},
	}
	surfaces["user-management"] = append(surfaces["user-management"],
		"Query.alarmOwnerSession", "Query.alarmOwnerCandidates", "Query.alarmOwnerMembers", "Query.alarmOwnerTarget",
		"AlarmOwnerSession", "AlarmOwnerMember", "AlarmOwnerPage")
	served, err := sdldesc.LoadServed("../../../services")
	if err != nil {
		t.Fatal(err)
	}
	schemas := make(map[string][]sdldesc.Element)
	for _, schema := range served {
		schemas[schema.Name] = schema.Elements
	}
	for name, roots := range surfaces {
		for _, root := range roots {
			want := root != "PaginationInput" && root != "SearchResultsPagination"
			found := false
			for _, e := range schemas[name] {
				if e.Coord == root {
					found = true
				} else if !strings.HasPrefix(e.Coord, root+".") && !strings.HasPrefix(e.Coord, root+"(") {
					continue
				}
				preview := strings.HasPrefix(e.Desc, "Preview.") || strings.HasPrefix(e.Desc, "(Preview:") ||
					strings.HasPrefix(e.Desc, "Preview: may change in a minor release.")
				if preview != want {
					t.Errorf("%s %s: want Preview=%t, got %q", name, e.Coord, want, e.Desc)
				}
			}
			if !found {
				t.Errorf("%s: missing %s", name, root)
			}
		}
	}

	for _, dir := range []string{
		"docs",
		"i18n/es/docusaurus-plugin-content-docs/current",
		"i18n/zh-CN/docusaurus-plugin-content-docs/current",
	} {
		for _, page := range []string{"deployment/versioning-policy.md", "reference/graphql-api.md"} {
			path := "../../../../docs/" + dir + "/" + page
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body := string(data)
			for _, roots := range surfaces {
				for _, root := range roots {
					if _, op, ok := strings.Cut(root, "."); ok && !strings.Contains(body, "`"+op+"`") {
						t.Errorf("%s: missing Preview operation %s", path, op)
					}
				}
			}
		}
	}
}

func TestCoveredIntentHoldAndUsageDescriptions(t *testing.T) {
	// A root must exist, and its dedicated members and arguments inherit its coverage
	// unless listed separately as Preview below.
	covered := map[string][]string{
		"device-management": {
			"Query.configurationKeyStateDigest", "Query.configurationKeyState", "Query.groupTargetsIntersect",
			"Query.previewIntentBulkChange", "Query.bulkChangeGranteeStanding", "Query.intentBulkChangeReadiness",
			"IntentSeamTargetInput", "ConfigurationKeyDeclarationCount", "ConfigurationKeyStateDigest",
			"ConfigurationKeyStateRow", "ConfigurationKeyStatePage", "GroupTargetsIntersection",
			"BulkChangeGranteeStanding", "IntentBulkChangeReadiness",
			"Query.inspectOutcomeTarget", "Query.observeOutcomes", "Query.configurationKeyStateCounts", "ConfigurationKeyStateCountAnswer", "ConfigurationKeyStateCountSnapshot",
			"ConfigurationKeyStateProfile", "ConfigurationKeyStateCohort", "ConfigurationKeyStateDesiredCounts", "ConfigurationKeyStateReportedCounts",
			"Query.controlClaim", "Query.controlClaims", "Query.controlAdmission",
			"Mutation.placeControlHold", "Mutation.renewControlHold", "Mutation.releaseControlHold",
			"ControlScopeKind", "ControlPointKind", "ControlScopeInput", "ControlPointInput", "ControlHoldPlaceRequest",
			"ControlClaimSearchCriteria", "ControlClaimScope", "ControlPoint", "ControlClaim", "ControlClaimSearchResults",
			"ControlEffectKind", "ControlEffectInput", "ControlAdmissionInput", "ControlAdmission", "ControlAdmissionEntry",
		},
		"automation": {
			"Query.automationInfo", "AutomationLimits", "AutomationInfo",
			"Query.previewIntent", "IntentPreview", "IntentPreviewDeclaration",
			"Intent.status", "IntentStatus", "IntentState", "IntentHealth",
			"Query.intentPlans", "IntentPlan", "IntentPlanSearchCriteria", "IntentPlanSearchResults", "SearchResultsPagination",
			"Query.intentShadowReport", "IntentShadowReport", "IntentShadowCodeCount", "IntentShadowStatusTime",
			"Query.intentConfigurationCounts", "IntentConfigurationCounts", "IntentConfigurationCountSnapshot",
			"IntentDesiredConfigurationCounts", "IntentReportedConfigurationCounts",
			"Query.intentEvents", "IntentEventStart", "IntentEventPage", "IntentEventEdge", "IntentJournalEvent",
			"IntentJournalStatusChange", "IntentWatchSnapshot", "IntentWatchStatus",
			"Query.intent", "Query.intents", "Query.intentVersions", "Intent", "IntentLifecycle", "IntentVersion",
			"IntentSearchCriteria", "IntentSearchResults", "IntentVersionSearchCriteria", "IntentVersionSearchResults",
			"IntentCreateRequest", "Mutation.createIntent", "Mutation.replaceIntentDraft", "Mutation.publishIntent",
			"Mutation.rollbackIntent", "Mutation.suspendIntent", "Mutation.resumeIntent", "Mutation.retireIntent",
		},
		"ai-inference-admin":        {"Query.tenantInferenceUsage", "TenantInferenceUsageDay"},
		"outbound-connectors-admin": {"Query.tenantConnectorUsage", "TenantConnectorUsageDay"},
	}
	preview := map[string][]string{
		"notification-management": {"Query.smsPreview", "SMSPreview", "SMSPreview.available", "SMSPreview.dailyLimit", "SMSPreview.usedToday"},
		"automation": {
			"IntentLifecycle.ACTIVE",
			"Query.outcomeIntents", "OutcomeIntentPage", "OutcomeIntent", "OutcomeTrial",
			"Query.checkOutcomeIntent", "OutcomeIntentCheck", "Mutation.publishOutcomeIntent", "Mutation.retireOutcomeIntent",
			"Query.intentActuationPolicy", "Query.previewIntentActivation", "Query.intentApprovalsWaiting", "Mutation.setIntentActuationPolicy",
			"Mutation.requestIntentActivation", "Mutation.approveIntentActivation", "Mutation.revokeIntentApproval",
			"Mutation.prepareIntentExecution", "IntentExecutionTerms", "Mutation.declineOutcomeReview",
			"IntentApprovalsWaiting.outcomes", "OutcomeApprovalsWaiting", "IntentReviewWaiting.reviewedEvidence",
		},
		"device-management": {
			"Query.outcomeExecutions", "Query.outcomeStopTargets", "OutcomeExecution", "OutcomeExecutionPage", "OutcomeStopTarget", "OutcomeStopTargetPage",
			"Mutation.setDeviceProfileOutcome", "Mutation.clearDeviceProfileOutcome",
			"DeviceProfile.outcome", "DeviceProfileVersion.outcome", "AutomationReviewProfileChangeArea.OUTCOME",
			"ControlHoldPlaceRequest.requestId", "PendingControlHold",
			"Query.pendingControlHold", "Mutation.cancelPendingControlHold",
		},
	}
	schemas, err := sdldesc.LoadServed("../../../services")
	if err != nil {
		t.Fatal(err)
	}
	elements := make(map[string]map[string]string)
	for _, schema := range schemas {
		elements[schema.Name] = make(map[string]string)
		for _, e := range schema.Elements {
			elements[schema.Name][e.Coord] = e.Desc
		}
	}
	isPreview := func(desc string) bool {
		return strings.HasPrefix(desc, "Preview.") || strings.HasPrefix(desc, "(Preview:") ||
			strings.HasPrefix(desc, "Preview: may change in a minor release.")
	}
	for name, roots := range covered {
		for _, root := range roots {
			if _, ok := elements[name][root]; !ok {
				t.Errorf("%s: missing covered coordinate %s", name, root)
			}
			for coord, desc := range elements[name] {
				if coord != root && !strings.HasPrefix(coord, root+".") && !strings.HasPrefix(coord, root+"(") {
					continue
				}
				wantPreview := name == "automation" && coord == "IntentLifecycle.ACTIVE" ||
					name == "device-management" && coord == "ControlHoldPlaceRequest.requestId"
				if isPreview(desc) != wantPreview {
					t.Errorf("%s %s: want Preview=%t, got %q", name, coord, wantPreview, desc)
				}
			}
		}
	}
	for name, roots := range preview {
		for _, root := range roots {
			if !isPreview(elements[name][root]) {
				t.Errorf("%s %s: missing Preview description", name, root)
			}
		}
	}
	for _, usage := range []struct{ schema, query, result string }{
		{"ai-inference-admin", "tenantInferenceUsage", "TenantInferenceUsageDay"},
		{"outbound-connectors-admin", "tenantConnectorUsage", "TenantConnectorUsageDay"},
	} {
		coords := elements[usage.schema]
		for _, coord := range []string{"Query." + usage.query, usage.result + ".count"} {
			for _, phrase := range []string{"whole number", "lower bound"} {
				if !strings.Contains(strings.ToLower(coords[coord]), phrase) {
					t.Errorf("%s %s: missing %q", usage.schema, coord, phrase)
				}
			}
		}
		if !strings.Contains(coords[usage.result+".quality"], "Always LOWER_BOUND") {
			t.Errorf("%s: quality must describe LOWER_BOUND", usage.schema)
		}
	}
}
