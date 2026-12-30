// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"sort"
	"strings"
	"testing"

	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/graph-gophers/graphql-go/introspection"
	"github.com/stretchr/testify/require"
)

const desiredRecordPhrase = "Counted from the desired record: the configuration DeviceChain holds for each device, not what the device has reported."

const currentDesiredRecordPhrase = "Classified from current declarations and desired records."
const reportedConfigurationPhrase = "Classified from last accepted configuration reports and revision evidence."

var configurationCountLabels = map[string]string{
	"IntentConfigurationCountSnapshot.memberCount":          "Members of the observed cohort.",
	"IntentActivationPreview.cohortSize":                    "Members of the pinned shadow cohort.",
	"IntentConfigurationCountSnapshot.quiet":                "Members with a recorded configuration signal whose newest signal is over 72 hours old.",
	"IntentDesiredConfigurationCounts.inSync":               currentDesiredRecordPhrase,
	"IntentDesiredConfigurationCounts.drifted":              currentDesiredRecordPhrase,
	"IntentDesiredConfigurationCounts.keyUndeclared":        currentDesiredRecordPhrase,
	"IntentDesiredConfigurationCounts.declaredTypeMismatch": currentDesiredRecordPhrase,
	"IntentReportedConfigurationCounts.neverReported":       reportedConfigurationPhrase,
	"IntentReportedConfigurationCounts.confirmed":           reportedConfigurationPhrase,
	"IntentReportedConfigurationCounts.rejected":            reportedConfigurationPhrase,
	"IntentReportedConfigurationCounts.pending":             reportedConfigurationPhrase,
	"IntentReportedConfigurationCounts.unverified":          reportedConfigurationPhrase,
}

// Exact schema coordinates only: a new numeric field is denied until labelled or reviewed here.
var numericLabelExemptions = map[string]string{
	"Query.outcomeIntents(version:)": "Publication version filter.",
	"Query.outcomeIntents(first:)":   "Requested page size.",
	"OutcomeIntent.version":          "Publication version.",
	"OutcomeTrial.coveredMinutes":    "Trial duration with evidence.",
	"OutcomeTrial.longestGapMinutes": "Duration without evidence.",
	"OutcomeTrial.requiredApprovals": "Human approval quorum.",

	"OutcomeIntentCheck.nextVersion":                  "Outcome publication version identifier.",
	"Mutation.publishOutcomeIntent(expectedVersion:)": "Outcome publication version identifier.",
	"Mutation.retireOutcomeIntent(version:)":          "Outcome publication version identifier.",

	"AutomationLimits.maxIntentsPerTenant":          "Platform ceiling, not an observed count.",
	"AutomationLimits.maxDevicesPerIntent":          "Platform ceiling, not an observed count.",
	"AutomationLimits.minIntervalSeconds":           "Minimum duration in seconds.",
	"AutomationLimits.maxIntervalSeconds":           "Maximum duration in seconds.",
	"AutomationLimits.maxLinesPerReconcile":         "Platform ceiling, not an observed count.",
	"AutomationLimits.maxActuationsPerDevicePerDay": "Platform ceiling, not an observed count.",
	"AutomationLimits.maxManualDwellSeconds":        "Maximum duration in seconds.",
	"AutomationLimits.maxSpecBytes":                 "Document size ceiling in bytes.",
	"AutomationLimits.maxTokenLen":                  "Token length ceiling in characters.",
	"AutomationLimits.maxIntentValueBytes":          "Value size ceiling in bytes.",
	"AutomationLimits.maxObservedDevicesPerTenant":  "Platform ceiling, not an observed count.",
	"AutomationLimits.evaluationDutyCyclePercent":   "Evaluation time ceiling as a percentage.",
	"AutomationLimits.maxChunkBytes":                "Batch size ceiling in bytes.",
	"Intent.epoch":                                  "Lifecycle concurrency counter, not a device count.",
	"Intent.publishedVersion":                       "Published version identifier.",
	"IntentVersion.version":                         "Published version identifier.",
	"IntentPlan.version":                            "Published version identifier.",
	"IntentPlan.epoch":                              "Lifecycle concurrency counter, not a device count.",
	"IntentPlanSearchCriteria.pageNumber":           "Requested page position.",
	"IntentPlanSearchCriteria.pageSize":             "Requested page size ceiling.",
	"IntentShadowStatusTime.seconds":                "Duration in seconds, not a count.",
	"IntentShadowReport.shadowDwellSeconds":         "Duration in seconds, not a count.",
	"IntentStatus.effectiveIntervalSeconds":         "Duration in seconds, not a count.",
	"SearchResultsPagination.pageStart":             "Position of the first result, not a count.",
	"SearchResultsPagination.pageEnd":               "Position of the last result, not a count.",
	"IntentSearchCriteria.pageNumber":               "Requested page position.",
	"IntentSearchCriteria.pageSize":                 "Requested page size ceiling.",
	"IntentVersionSearchCriteria.pageNumber":        "Requested page position.",
	"IntentVersionSearchCriteria.pageSize":          "Requested page size ceiling.",
	"Mutation.rollbackIntent(version:)":             "Version identifier to publish again.",
	"IntentConfigurationCounts.intentVersion":       "Published intent version identifier.",
	"IntentConfigurationCounts.groupVersion":        "Frozen group version identifier.",
	"Query.intentEvents(first:)":                    "Requested event page size ceiling.",
	"IntentJournalEvent.version":                    "Published version identifier.",
	"IntentActivationPreview.version":               "Published version identifier.",
	"IntentActivationPreview.requiredApprovals":     "Human approval quorum.",
	"IntentReviewWaiting.requiredApprovals":         "Human approval quorum.",
	"IntentReviewWaiting.cohortSize":                "Members of the pinned cohort a person reviews, not a live count.",
	"IntentActivationPreview.maxDevicesPerWave":     "Reviewed wave size ceiling.",
	"IntentActivationPreview.maxOpenWaves":          "Reviewed concurrency ceiling.",
	"IntentActivationPreview.maxWavesPerHour":       "Reviewed wave start rate ceiling.",
	"IntentApproval.round":                          "Review round identifier.",
	"IntentPriorApproval.round":                     "Approved review round identifier.",
	"IntentApproval.version":                        "Published version identifier.",
	"Mutation.declineOutcomeReview(round:)":         "Expected review round identifier.",
	"Mutation.declineOutcomeReview(version:)":       "Expected published version identifier.",
	"Mutation.approveIntentActivation(round:)":      "Expected review round identifier.",
	"Mutation.approveIntentActivation(version:)":    "Expected published version identifier.",
	"Mutation.requestIntentActivation(version:)":    "Expected published version identifier.",
	"Mutation.prepareIntentExecution(version:)":     "Expected published version identifier.",
	"Query.previewIntentActivation(version:)":       "Expected published version identifier.",
	"AgentIntentProposalOutcome.requiredApprovals":  "Human approval quorum.",
	"AgentIntentProposalOutcome.targetCount":        "Size of the proposed group, not a count of configuration state.",
	"AgentProposal.policyVersion":                   "Agent policy version identifier.",
	"Mutation.approveAgentProposal(approvalsSeen:)": "How many human approvals the approver was shown.",
	"Mutation.approveAgentProposal(requiredSeen:)":  "The approval quorum the approver was shown.",
	"AgentProposal.requiredApprovals":               "Human approval quorum.",
	"AgentProposal.targetCount":                     "Size of the proposed group, not a count of configuration state.",
	"AgentProposalSearchCriteria.pageNumber":        "Requested page position.",
	"AgentProposalSearchCriteria.pageSize":          "Requested page size ceiling.",
}

// scanNumericLabels uses the production parser and its served descriptions, not a regex or a
// second SDL parser. Both the real embedded SDL and every negative control pass through this walk.
func scanNumericLabels(sdl string, exemptions map[string]string) []string {
	schema := gqlcore.MustParseSchema(sdl, nil).Inspect()
	all := &struct{ IncludeDeprecated bool }{IncludeDeprecated: true}
	seen := map[string]bool{}
	var problems []string
	labelled := 0
	check := func(coordinate string, typ *introspection.Type, description *string) {
		for typ.Kind() == "LIST" || typ.Kind() == "NON_NULL" {
			typ = typ.OfType()
		}
		if typ.Name() == nil || (*typ.Name() != "Int" && *typ.Name() != "Float") {
			return
		}
		seen[coordinate] = true
		if reason, exempt := exemptions[coordinate]; exempt {
			if strings.TrimSpace(reason) == "" {
				problems = append(problems, coordinate+": exemption needs a written reason")
			}
			return
		}
		if label, count := configurationCountLabels[coordinate]; count {
			if description == nil || !strings.Contains(strings.Join(strings.Fields(*description), " "), label) {
				problems = append(problems, coordinate+": missing configuration count source")
				return
			}
			labelled++
			return
		}
		if description == nil || !strings.Contains(strings.Join(strings.Fields(*description), " "), desiredRecordPhrase) {
			problems = append(problems, coordinate+": missing fixed desired-record phrase")
			return
		}
		labelled++
	}
	for _, typ := range schema.Types() {
		if typ.Name() == nil || strings.HasPrefix(*typ.Name(), "__") {
			continue
		}
		name := *typ.Name()
		if fields := typ.InputFields(all); fields != nil {
			for _, field := range *fields {
				check(name+"."+field.Name(), field.Type(), field.Description())
			}
		}
		if fields := typ.Fields(all); fields != nil {
			for _, field := range *fields {
				check(name+"."+field.Name(), field.Type(), field.Description())
				for _, arg := range field.Args(all) {
					check(name+"."+field.Name()+"("+arg.Name()+":)", arg.Type(), arg.Description())
				}
			}
		}
	}
	for coordinate := range exemptions {
		if !seen[coordinate] {
			problems = append(problems, coordinate+": stale exemption names no numeric field")
		}
	}
	if len(seen) == 0 {
		problems = append(problems, "empty numeric scan")
	} else if labelled == 0 {
		problems = append(problems, "numeric scan has no labelled non-exempt field")
	}
	sort.Strings(problems)
	return problems
}

func TestServedNumericFieldsHaveSourceLabels(t *testing.T) {
	require.Empty(t, scanNumericLabels(SchemaContent, numericLabelExemptions))
}

func TestNumericLabelScannerReportsUnlabelledFields(t *testing.T) {
	for _, tc := range []struct{ name, sdl, coordinate string }{
		{"Int", `type Query { count: Int }`, "Query.count"},
		{"Float", `type Query { count: Float }`, "Query.count"},
		{"list", `type Query { count: [Int!]! }`, "Query.count"},
		{"non-null", `type Query { count: Int! }`, "Query.count"},
		{"input", `type Query { read(criteria: Criteria): String } input Criteria { count: Int! }`, "Criteria.count"},
		{"argument", `type Query { read(count: Int!): String }`, "Query.read(count:)"},
		{"nested Float input", `type Query { read(criteria: Criteria): String } input Criteria { count: [[Float!]!]! }`, "Criteria.count"},
		{"wrapped Float argument", `type Query { read(count: [Float!]!): String }`, "Query.read(count:)"},
		{"paraphrase", `type Query { "Counted from the desired record: the configuration DeviceChain keeps for each device, not what the device has reported." count: Int }`, "Query.count"},
		{"comment", `type Query {
# Counted from the desired record: the configuration DeviceChain holds for each device, not what the device has reported.
count: Int }`, "Query.count"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Contains(t, scanNumericLabels(tc.sdl, nil), tc.coordinate+": missing fixed desired-record phrase")
		})
	}
}

func TestNumericLabelScannerRefusesVacuousCoverage(t *testing.T) {
	require.Equal(t, []string{"empty numeric scan"}, scanNumericLabels(`type Query { name: String }`, nil))
	require.Equal(t, []string{"numeric scan has no labelled non-exempt field"},
		scanNumericLabels(`type Query { limit: Int }`, map[string]string{"Query.limit": "Platform ceiling."}))
	labelled := `type Query { "` + desiredRecordPhrase + `" count: Int }`
	require.Empty(t, scanNumericLabels(labelled, nil))
	require.Equal(t, []string{"Query.gone: stale exemption names no numeric field"},
		scanNumericLabels(labelled, map[string]string{"Query.gone": "Removed field."}))
	require.Contains(t, scanNumericLabels(labelled, map[string]string{"Query.count": "  "}),
		"Query.count: exemption needs a written reason")
}

func TestNumericLabelScannerAcceptsLabelledWrappersInputsAndArguments(t *testing.T) {
	sdl := `type Query {
"Preview. ` + desiredRecordPhrase + ` Requires intent:read." count: [[Int!]!]!
read("` + desiredRecordPhrase + `" count: [Float!]!, criteria: Criteria): String
}
input Criteria { "` + desiredRecordPhrase + `" count: Float! }`
	require.Empty(t, scanNumericLabels(sdl, nil))
}
