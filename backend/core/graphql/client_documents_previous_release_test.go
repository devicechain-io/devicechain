// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/graph-gophers/graphql-go/ast"
)

// EVERY FRONTEND OPERATION MUST WORK AGAINST THE PREVIOUS RELEASE'S SERVICES, OR SAY HOW
// IT COPES WHEN IT DOES NOT.
//
// An upgrade is in place and rolling: old and new pods run side by side, and the frontend
// Deployment rolls on its own schedule, so a console of this release can send its
// operations to a service pod of the last one. graphql-go refuses, before any resolver
// runs, a document that selects a field or passes an argument the schema does not define,
// and a variable carrying an input field or an enum value it does not define. An operation
// that uses what this release added therefore fails until the rollout finishes, and
// nothing else in CI notices: every other check validates against the CURRENT schemas.
//
// So every document the frontend sends (the console's, as codegen writes them out; the
// dashboard viewer's and the npm packages'; frontendDocuments) is validated against the
// served schemas of the previous release, checked in under testdata/previous-release by
// hack/previous-release-sdl.sh, with the serving validator. Its variables are checked too:
// an input type it declares whose fields or enum values grew since that release can carry
// something the old pod refuses.
//
// An operation that does not pass is allowed only on previousReleaseExemptions, naming
// the shipped code that probes for the new shape and falls back (the console's pattern is
// lib/api/rolling-upgrade.ts: try, recognise the refusal, retry without what is new). The
// entry is checked: the file exists, is not a test, contains the named symbol and names the
// operation. An entry its operation no longer needs fails too, so the list cannot fill
// with exemptions kept for nothing.
//
// 🔴 IT READS FILES OUTSIDE THIS MODULE, which Go's test cache does not track. Run it
// with -count=1 (CI does) or a cached PASS survives a frontend edit that must fail.

const previousReleaseDir = "testdata/previous-release"

// previousReleaseExemption is an operation that is refused by the previous release's
// services, and the code that copes with that. Probe is a repository-relative source file;
// Symbol an identifier it defines or uses that does the probing or the fallback.
type previousReleaseExemption struct {
	Probe, Symbol, Why string
	// When set, the exemption covers only these input-field differences, space separated
	// and in the order the failure lists them (alphabetical).
	OnlyInputField string
}

// previousReleaseExemptions are keyed "<document file>#<operation>", the document file
// as the failure prints it.
var previousReleaseExemptions = map[string]previousReleaseExemption{
	"frontend/apps/console/src/gql/update-management/graphql.ts#UpdateRollouts": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#UpdateRollout": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#UpdateRolloutTargets": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/event-processing/graphql.ts#CompileSolution": {
		Probe:  "frontend/apps/console/src/lib/api/solution-setup.ts",
		Symbol: "setupNotServedYet",
		Why:    "An older pod refuses the whole document because it does not serve compileSolution. The page recognises that refusal with setupNotServedYet and says the upgrade has not finished; the form is kept and nothing was created.",
	},
	"frontend/apps/console/src/gql/event-processing/graphql.ts#DraftSolutionFromText": {
		Probe:  "frontend/apps/console/src/lib/api/solution-setup.ts",
		Symbol: "setupNotServedYet",
		Why:    "An older pod refuses the whole document because it does not serve draftSolutionFromText. The page recognises that refusal with setupNotServedYet and says the upgrade has not finished; the description is kept and the templates still work.",
	},
	"frontend/apps/console/src/gql/solution-devices/graphql.ts#StageSolutionDevices": {
		Probe:  "frontend/apps/console/src/lib/api/solution-devices.ts",
		Symbol: "STAGE_UNSERVED",
		Why:    "An older pod refuses the whole document because it does not serve stageSolutionDevices. The page recognises that refusal with setupNotServedYet and says the upgrade has not finished; nothing was created, and sending the same request again after the upgrade creates it once.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#ApproveShownAgentProposal": {
		Probe:  "frontend/apps/console/src/lib/api/agent-proposals.ts",
		Symbol: "SHOWN_UNSERVED",
		Why:    "An older pod does not take what the page showed and refuses the document before it decides anything. approveDeviceProposal recognises exactly that refusal and sends ApproveAgentProposal, as the previous console does.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#BulkChangeProposal": {
		Probe:  "frontend/apps/console/src/lib/api/change-proposals.ts",
		Symbol: "BULK_UNSERVED",
		Why:    "Sent only for a BULK_CHANGE proposal. An older pod refuses the document; orStillUpgrading recognises that and the page says the service is still upgrading, with no decision offered beside a missing plan.",
	},
	"frontend/apps/console/src/gql/user-management/graphql.ts#AgentApprovalKinds": {
		Probe:  "frontend/apps/console/src/lib/api/agent-policy.ts",
		Symbol: "KINDS_UNSERVED",
		Why:    "An older pod does not serve canApproveKinds. getApprovableKinds recognises that refusal and reads as no kinds, so a bulk change or intent stays read-only until the upgrade completes; alarm approvals use their own query.",
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#CreateUpdateRollout": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#StartUpdateRollout": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#PauseUpdateRollout": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#ResumeUpdateRollout": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#PromoteUpdateRollout": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#ResumeHaltedUpdateRollout": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#AbortUpdateRollout": {
		Probe:  "frontend/apps/console/src/lib/api/update-management.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#DeviceUpdateAssignments": {
		Probe:  "frontend/apps/console/src/lib/api/device-updates.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/update-management/graphql.ts#DeviceUpdateAssignmentsScoped": {
		Probe:  "frontend/apps/console/src/lib/api/device-updates.ts",
		Symbol: "gqlWithSchedule",
		Why:    rolloutScheduleSkew,
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#DeviceReplacementOperation": {
		Probe:  "frontend/apps/console/src/lib/api/replacements.ts",
		Symbol: "getDeviceReplacementOperation",
		Why:    "An older pod refuses the whole document because it does not serve deviceReplacementOperation. getDeviceReplacementOperation recognises that refusal and reads as no unfinished swap until the upgrade completes.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#ResumeDeviceReplacement": {
		Probe:  "frontend/apps/console/src/lib/api/replacements.ts",
		Symbol: "resumeDeviceReplacement",
		Why:    "An older pod refuses the whole document because it does not serve resumeDeviceReplacement. resumeDeviceReplacement recognises that refusal and reports that the service is still upgrading; nothing runs on the old pod, so a retry after the upgrade resumes the swap once.",
	},
	"frontend/apps/console/src/gql/command-delivery/graphql.ts#CommandReissueDetails": {
		Probe:  "frontend/apps/console/src/lib/api/command-delivery.ts",
		Symbol: "REISSUE_UNSERVED",
		Why:    "An older pod refuses the whole document because it does not serve canReissue or reissuedFromId. getCommandReissueDetails recognises exactly that refusal and returns no details, so the history and deep links (which use their own queries) work as before and no reissue action or original-command link is offered until the upgrade completes. Any other failure is rethrown.",
	},
	"frontend/apps/console/src/gql/command-delivery/graphql.ts#ReissueCommand": {
		Probe:  "frontend/apps/console/src/lib/api/command-delivery.ts",
		Symbol: "REISSUE_UNSERVED",
		Why:    "An older pod does not serve reissueCommand. The only sender is the reissue dialog, which is rendered only when the details query answers canReissue true, a field an older pod cannot answer, so the mutation is never sent to a pod that lacks it.",
	},
	"frontend/apps/console/src/gql/command-delivery/graphql.ts#CreateCommand": {
		Probe:          "frontend/apps/console/src/lib/api/command-delivery.ts",
		Symbol:         "createCommand",
		Why:            "CommandCreateRequest gained the optional sourceUnit and CommandCauseInput the optional triggeredAt, which only a platform service sends; the console never sets either, so an older pod is never sent them and this document is refused by the check only because the input types grew fields.",
		OnlyInputField: "CommandCauseInput.triggeredAt CommandCreateRequest.sourceUnit",
	},
	"frontend/packages/dashboards/src/chart-notes.ts#DashboardChartNotes": {
		Probe:  "frontend/packages/dashboards/src/chart-notes.ts",
		Symbol: "NOTES_UNSERVED",
		Why:    "An older pod refuses the whole document because it does not serve dashboardNotes. createChartNotes recognises that refusal and answers null, and the chart draws everything else and says that notes are not available until the server is updated.",
	},
	"frontend/packages/dashboards/src/chart-notes.ts#CreateDashboardChartNote": {
		Probe:  "frontend/packages/dashboards/src/chart-notes.ts",
		Symbol: "canCreate",
		Why:    "An older pod does not serve createDashboardNote. CreateDashboardChartNote is sent only from the dialog behind Add note, which is offered only when dashboardNotes answered canCreate true, a field an older pod cannot answer. A pod that is still old when the write arrives refuses it, and the dialog keeps the text and says the change was not confirmed.",
	},
	"frontend/packages/dashboards/src/chart-notes.ts#UpdateDashboardChartNote": {
		Probe:  "frontend/packages/dashboards/src/chart-notes.ts",
		Symbol: "canEdit",
		Why:    "An older pod does not serve updateDashboardNote. UpdateDashboardChartNote is sent only from the dialog behind a note whose canEdit was true, which an older pod cannot answer.",
	},
	"frontend/packages/dashboards/src/chart-notes.ts#DeleteDashboardChartNote": {
		Probe:  "frontend/packages/dashboards/src/chart-notes.ts",
		Symbol: "canDelete",
		Why:    "An older pod does not serve deleteDashboardNote. DeleteDashboardChartNote is sent only from the dialog behind a note whose canDelete was true, which an older pod cannot answer.",
	},
	"frontend/packages/dashboards/src/internal/command-doc.ts#DashboardCreateCommand": {
		Probe:          "frontend/packages/dashboards/src/internal/command-doc.ts",
		Symbol:         "CREATE_COMMAND",
		Why:            "CommandCreateRequest gained the optional sourceUnit and CommandCauseInput the optional triggeredAt, which only a platform service sends; the console never sets either, so an older pod is never sent them and this document is refused by the check only because the input types grew fields.",
		OnlyInputField: "CommandCauseInput.triggeredAt CommandCreateRequest.sourceUnit",
	},
	"frontend/packages/dashboards/src/queries.ts#DashboardTypeDevices": {
		Probe:          "frontend/packages/dashboards/src/queries.ts",
		Symbol:         "TYPE_DEVICES",
		Why:            "DeviceSearchCriteria gained optional eSIM filters. readFleetPage (resolver.ts) sends only pageNumber, pageSize and deviceType, which the previous release serves, so an older pod is never sent them and this document is refused by the check only because the input type grew fields.",
		OnlyInputField: "DeviceSearchCriteria.hasEsim DeviceSearchCriteria.esimProvider DeviceSearchCriteria.eid DeviceSearchCriteria.iccid",
	},
	"frontend/apps/dashboard/src/queries.ts#IdentityMembershipNames": {
		Probe:  "frontend/apps/dashboard/src/queries.ts",
		Symbol: "readMembershipNames",
		Why:    "An older pod refuses the whole document because it does not serve tenantName. The names are read by this one query, apart from sign-in, and readMembershipNames catches any failure and returns no names, so the tenant chooser shows IDs until the upgrade completes. The sign-in, MFA and SSO documents do not select the field.",
	},
	"frontend/apps/console/src/gql/user-management/graphql.ts#IdentityMembershipNames": {
		Probe:  "frontend/apps/console/src/lib/api/user-management.ts",
		Symbol: "getIdentityMembershipNames",
		Why:    "An older pod refuses the whole document because it does not serve tenantName. The names are read by this one query, apart from sign-in, and getIdentityMembershipNames catches any failure and returns no names, so every tenant list shows IDs until the upgrade completes. Sign-in, MFA, SSO and invitation documents do not select the field.",
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#BulkChangeOTALines": {
		Probe:  "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol: "OTA_UNSERVED_REFUSALS",
		Why:    "Only a firmware rollout, offered when the server reports protocol 4, sends the OTA line references. An older pod refuses the document before running it, and the console answers OtaBulkChangeUnavailable so the operator retries after the upgrade; no rollout is shown from nothing.",
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#PlanOTABulkChange": {
		Probe:  "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol: "OTA_UNSERVED_REFUSALS",
		Why:    "Only a firmware rollout names otaContract. An older pod refuses the plan before running it, and the console answers OtaBulkChangeUnavailable so nothing is created from a plan the pod could not make.",
	},
	"frontend/apps/console/src/gql/dashboard-management/graphql.ts#UpdateDashboardWithClearSettings": {
		Probe:  "frontend/apps/console/src/lib/api/dashboards.ts",
		Symbol: "CLEAR_SETTINGS_UNSERVED",
		Why:    "An older pod refuses the clearSettings argument or DashboardSetting type before execution. The console retries the same versioned definition replacement using UpdateDashboard, which already permits the requested removal on that release.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#Devices": {
		Probe:  "frontend/apps/console/src/lib/api/device-management.ts",
		Symbol: "listDevices",
		Why:    "Unfiltered lists omit the new criteria. An older pod's refusal of an applied eSIM filter leaves the selected filters in place and tells the caller to clear them or retry. The export cannot silently broaden the criteria.",
	},
	"frontend/apps/console/src/gql/device-state/graphql.ts#DeviceStateCount": {
		Probe:  "frontend/apps/console/src/lib/api/device-state.ts",
		Symbol: "countDeviceStates",
		Why:    "The count names only pageNumber, pageSize and active, which every pod serves; it never sends presenceSource. The document shares the criteria type the new argument was added to, which is all the gate sees.",
	},
	"frontend/apps/console/src/gql/device-state/graphql.ts#DeviceStatesPage": {
		Probe:  "frontend/apps/console/src/lib/api/device-state.ts",
		Symbol: "PRESENCE_SOURCE_REFUSAL",
		Why:    "Only the Disconnected filter names presenceSource; Online and Offline send the older criteria and work against any pod. An older pod's refusal of that one input field becomes PresenceFilterUnavailable, and the list tells the user to retry once the upgrade completes rather than showing an unfiltered list.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#DeviceESIM": {
		Probe:  "frontend/apps/console/src/lib/api/device-management.ts",
		Symbol: "DEVICE_ESIM_REFUSALS",
		Why:    "The standalone inventory read recognises the old schema's missing Device.esim field. The base device read still works and the eSIM tab stays hidden.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#DeviceReplacements": {
		Probe:  "frontend/apps/console/src/lib/api/replacements.ts",
		Symbol: "GUARANTEE_REFUSALS",
		Why:    "An older pod refuses the whole document because it does not record guarantee, confirmationReason or openUpdates. listDeviceReplacements recognises exactly that refusal and reads the same page with DeviceReplacementsPrevious, whose rows show as not recorded.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#ReplaceDevicePrevious": {
		Probe:          "frontend/apps/console/src/lib/api/replacements.ts",
		Symbol:         "ReplaceDeviceRequest",
		Why:            "DeviceReplaceRequest gained the optional confirmation, which the console sends only after it showed the refusal of a server that asks for one. An older pod asks for none, and refuses the whole request if it is sent one, so nothing is replaced without the confirmation.",
		OnlyInputField: "DeviceReplaceRequest.confirmation",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#ReplaceDevice": {
		Probe:  "frontend/apps/console/src/lib/api/replacements.ts",
		Symbol: "REPLACE_DEVICE_REFUSALS",
		Why:    "An older pod refuses the new sessionsEnded field before running anything, so the console resends the previous shape. That pod failed the whole mutation when sessions could not be ended, so its result means they were.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#EdgeAgents": {
		Probe:  "frontend/apps/console/src/lib/api/edge-agents.ts",
		Symbol: "listEdgeAgents",
		Why:    "An older pod refuses the whole document because it does not serve edgeAgents. listEdgeAgents recognises that refusal and answers null, and the page says the platform is still being upgraded and asks again every 30 seconds.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#SeedDeviceEsim": {
		Probe:  "frontend/apps/console/src/lib/api/device-management.ts",
		Symbol: "SEED_ESIM_REFUSALS",
		Why:    "The action is shown after a successful inventory read. A write may still reach an older pod, so an unserved mutation is reported as unavailable.",
	},
	"frontend/packages/dashboards/src/queries.ts#DashboardListDevices": {
		Probe:  "frontend/packages/dashboards/src/queries.ts",
		Symbol: "LIST_DEVICES",
		Why:    esimFilterSkew,
	},
	"frontend/packages/dashboards/src/inventory.ts#DashboardInventoryDevices": {
		Probe:  "frontend/packages/dashboards/src/inventory.ts",
		Symbol: "INVENTORY_DEVICES",
		Why:    esimFilterSkew,
	},
	"frontend/packages/dashboards/src/internal/fleet-latest-doc.ts#DashboardFleetLatestMeasurement": {
		Probe:  "frontend/packages/dashboards/src/fleet-latest.ts",
		Symbol: "fleetRefusalCode",
		Why:    "Older Device State pods lack the query and its target input type. The reader recognises these validation errors or a schema negotiation refusal and the card shows an unsupported status without retrying or displaying a number.",
	},
	"frontend/packages/dashboards/src/internal/alarm-doc.ts#DashboardAlarms": {
		Probe:  "frontend/packages/dashboards/src/internal/alarm-read.ts",
		Symbol: "refusesDisplayFields",
		Why:    "DashboardAlarms asks for alarmName, lastValueMetricKey, unit and originatorName. On an older pod's refusal of exactly those fields, readAlarmPage sends DashboardAlarmsBase (the same page without them) and remembers; the widgets then show the alarm key, the device token and a bare number.",
	},
	"frontend/packages/dashboards/src/internal/alarm-doc.ts#DashboardAlarmCycles": {
		Probe:  "frontend/packages/dashboards/src/internal/incident-reads.ts",
		Symbol: "ALARM_CURSOR_REFUSAL",
		Why:    "When a pod refuses after, endCursor or hasMore, readAlarmCycles restarts at the first offset page. The alarm reader separately handles older pods that lack the display fields.",
	},
	"frontend/packages/dashboards/src/internal/alarm-doc.ts#DashboardAlarmCyclesBase": {
		Probe:  "frontend/packages/dashboards/src/internal/incident-reads.ts",
		Symbol: "ALARM_CURSOR_REFUSAL",
		Why:    "The cursor read without display fields uses the same offset restart when an older pod refuses after, endCursor or hasMore.",
	},
	"frontend/packages/dashboards/src/internal/incident-reads.ts#DashboardPresenceCursor": {
		Probe:  "frontend/packages/dashboards/src/internal/incident-reads.ts",
		Symbol: "PRESENCE_CURSOR_REFUSAL",
		Why:    "When a pod refuses after, endCursor or hasMore, readPresenceTransitions restarts at the first offset page.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#AlarmNames": {
		Probe:  "frontend/apps/console/src/lib/api/alarms.ts",
		Symbol: "ALARM_NAME_REFUSALS",
		Why:    "readAlarmNames asks for alarmName and originatorName through the shared SchemaFallback and refusedAsUnserved; on an older pod's refusal of exactly those fields it answers with no names and remembers, so the Alarms page and the device tab show the alarm key and the device token",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#AlarmsNamed": {
		Probe:  "frontend/apps/console/src/lib/api/alarms.ts",
		Symbol: "ALARM_NAME_REFUSALS",
		Why:    "listAlarmsWithNames asks for alarmName and originatorName, and on an older pod's refusal of exactly those fields repeats the read as Alarms and remembers; the home page then shows the alarm key and the device token",
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#BulkChange": {
		Probe:  "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol: "RETRY_DIAGNOSTICS_REFUSALS",
		Why:    "getBulkChange asks for lastErrorAt and progress.retrying, and on an older pod's refusal of exactly those fields sends BulkChangeWithoutRetryDiagnostics; the page then shows the error unlabelled",
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#BulkChangeLines": {
		Probe:  "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol: "LINE_ERROR_TIME_REFUSALS",
		Why:    "listBulkChangeLines asks for each line's lastErrorAt, and on an older pod's refusal of exactly that field sends BulkChangeLinesWithoutErrorTime; the lines then show no error time",
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#PlanBulkChange": {
		Probe:          "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol:         "planBulkChange",
		Why:            otaAssignSkew,
		OnlyInputField: "BulkChangeCreateRequest.otaAssign",
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#CreateBulkChange": {
		Probe:          "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol:         "createBulkChange",
		Why:            otaAssignSkew,
		OnlyInputField: "BulkChangeCreateRequest.otaAssign",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#AgentProposals": {
		Probe:  "frontend/apps/console/src/lib/api/agent-proposals.ts",
		Symbol: "listAgentProposals",
		Why:    "AgentProposalKind gained BULK_CHANGE, which this document could only carry as a filter. listAgentProposals refuses that filter and the inbox asks with none, so an older pod is never sent the value.",
	},
}

// undefinedInputFields is what the check reports for a release that lacks exactly fields.
func undefinedInputFields(fields string) []string {
	var out []string
	for _, f := range strings.Fields(fields) {
		out = append(out, "input field "+f+" is not defined")
	}
	return out
}

const otaAssignSkew = "The console's only caller (routes/bulk-changes/StartChange.tsx) builds config.set requests and never sends otaAssign, so its request also works on older device-management pods. The document shares the request input type the new field was added to, which is all the gate sees."

const rolloutScheduleSkew = "gqlWithSchedule (lib/api/rollout-schedule-support.ts) recognises an older pod's refusal of the start time and maintenance window fields, which executed nothing, and sends the same operation without them: the pages then show no schedule. A new rollout that has a schedule is still refused by that pod, because its request carries input fields the pod does not define, so none is created without its window."

const esimFilterSkew = "The shipped caller builds criteria without the new eSIM filters, so its request also works on older device-management pods."

// skewSchemas are the served schemas of one release, keyed "<area>/<file>" (the file's
// base name under backend/services/<area>/graphql).
type skewSchemas map[string]*Schema

// previousReleaseSchemas parses the checked-in snapshot, as a service parses its schema.
func previousReleaseSchemas(t *testing.T) (string, skewSchemas) {
	t.Helper()
	release, err := os.ReadFile(filepath.Join(previousReleaseDir, "RELEASE"))
	if err != nil {
		t.Fatalf("%v: refresh the snapshot with hack/previous-release-sdl.sh", err)
	}
	files, err := filepath.Glob(filepath.Join(previousReleaseDir, "*", "*.graphql"))
	if err != nil {
		t.Fatal(err)
	}
	out := skewSchemas{}
	for _, f := range files {
		sdl, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(filepath.Dir(f))+"/"+filepath.Base(f)] = MustParseSchema(string(sdl), nil)
	}
	// The last release served sixteen schemas; a snapshot with a fraction of them would
	// pass every operation it cannot find a schema for as "new".
	if len(out) < 10 {
		t.Fatalf("the previous-release snapshot holds only %d schemas; refresh it with hack/previous-release-sdl.sh", len(out))
	}
	return strings.TrimSpace(string(release)), out
}

// currentSchemas are servedSchemas, keyed as skewSchemas.
func currentSchemas(t *testing.T) skewSchemas {
	t.Helper()
	out := skewSchemas{}
	for _, s := range servedSchemas(t) {
		out[schemaKey(s.path)] = s.schema
	}
	return out
}

// schemaKey is "<area>/<file>" for backend/services/<area>/graphql/<file>.
func schemaKey(path string) string {
	path = filepath.ToSlash(path)
	return filepath.Base(filepath.Dir(filepath.Dir(path))) + "/" + filepath.Base(path)
}

// codegenTarget reads the console's codegen config: generated directory -> schema key.
// Each console document is checked against exactly the schema it was generated from.
var codegenTarget = regexp.MustCompile(`'\./src/gql/([^/']+)/'\s*:\s*\{\s*schema:\s*'[./]*backend/services/([^/']+)/graphql/([^/']+)'`)

func consoleCodegenTargets(t *testing.T) map[string]string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(repoRoot, "frontend", "apps", "console", "codegen.ts"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range codegenTarget.FindAllStringSubmatch(string(src), -1) {
		out[m[1]] = m[2] + "/" + m[3]
	}
	if len(out) < 10 {
		t.Fatalf("read only %d generated clients from the console's codegen.ts; the pattern has stopped matching it", len(out))
	}
	return out
}

// skewDocument is one frontend document and the schemas it may be sent to: for a
// console document, the one it was generated from; for a hand-written one, every
// current schema it is valid against.
type skewDocument struct {
	file, op, text string
	targets        []string
}

func (d skewDocument) key() string { return d.file + "#" + d.op }

// variableDefinition is `$name: Type` in an operation's header; a use of a variable is
// never followed by a colon.
var variableDefinition = regexp.MustCompile(`\$(\w+)\s*:\s*([\[\]\w!\s]+)`)

// grownInputs lists what an operation's variables may carry that the previous release
// does not define: an input field or an enum value of a type reachable from a declared
// variable type. A type the previous release lacks entirely is the validator's to
// report, so it is not followed.
func grownInputs(doc string, cur, prev *ast.Schema) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(name string)
	walk = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		switch c := cur.Types[name].(type) {
		case *ast.InputObject:
			p, ok := prev.Types[name].(*ast.InputObject)
			if !ok {
				return
			}
			for _, f := range c.Values {
				if p.Values.Get(f.Name.Name) == nil {
					out = append(out, fmt.Sprintf("input field %s.%s is not defined", name, f.Name.Name))
					continue
				}
				walk(namedType(f.Type.String()))
			}
		case *ast.EnumTypeDefinition:
			p, ok := prev.Types[name].(*ast.EnumTypeDefinition)
			if !ok {
				return
			}
			had := map[string]bool{}
			for _, v := range p.EnumValuesDefinition {
				had[v.EnumValue] = true
			}
			for _, v := range c.EnumValuesDefinition {
				if !had[v.EnumValue] {
					out = append(out, fmt.Sprintf("enum value %s.%s is not defined", name, v.EnumValue))
				}
			}
		}
	}
	for _, m := range variableDefinition.FindAllStringSubmatch(doc, -1) {
		walk(namedType(m[2]))
	}
	return out
}

func namedType(t string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '[' || r == ']' || r == '!' {
			return -1
		}
		return r
	}, t))
}

// skewProblems is why one document would be refused by the previous release's schema
// key, or nothing.
func skewProblems(doc, key string, cur, prev skewSchemas) []string {
	p, ok := prev[key]
	if !ok {
		return []string{fmt.Sprintf("%s is not served by the previous release at all", key)}
	}
	if errs := validationErrors(p, doc); len(errs) > 0 {
		return errs
	}
	c, ok := cur[key]
	if !ok {
		return []string{fmt.Sprintf("%s is not a current served schema", key)}
	}
	return grownInputs(doc, c.inner.AST(), p.inner.AST())
}

// judgeSkew checks every document against the previous release and the exemptions, and
// returns every failure: an operation refused and not exempted, an exemption whose probe
// is not there, and an exemption nothing needs.
func judgeSkew(docs []skewDocument, cur, prev skewSchemas, exemptions map[string]previousReleaseExemption, read func(string) ([]byte, error)) (failures []string, exempted int) {
	needed := map[string]bool{}
	for _, d := range docs {
		// A document is fine if ANY schema it may be sent to accepts it; a console document
		// has exactly one.
		var fewest []string
		ok := false
		for _, k := range d.targets {
			probs := skewProblems(d.text, k, cur, prev)
			if len(probs) == 0 {
				ok = true
				break
			}
			if fewest == nil || len(probs) < len(fewest) {
				fewest = probs
			}
		}
		if ok {
			continue
		}
		if e, listed := exemptions[d.key()]; listed {
			needed[d.key()] = true
			if e.OnlyInputField != "" && !slices.Equal(fewest, undefinedInputFields(e.OnlyInputField)) {
				failures = append(failures, fmt.Sprintf("%s exempts only %s, got: %s", d.key(), e.OnlyInputField, strings.Join(fewest, ", ")))
				continue
			}
			exempted++
			continue
		}
		failures = append(failures, fmt.Sprintf("%s (%s) is refused by the previous release's %s, so it fails while a rolling upgrade still runs an old pod:\n\t%s\n"+
			"Probe for the new shape and fall back (see frontend/apps/console/src/lib/api/rolling-upgrade.ts), then add %q to previousReleaseExemptions naming that code.",
			d.op, d.file, strings.Join(d.targets, " or "), strings.Join(fewest, "\n\t"), d.key()))
	}
	keys := make([]string, 0, len(exemptions))
	for k := range exemptions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e := exemptions[k]
		_, op, _ := strings.Cut(k, "#")
		if !needed[k] {
			failures = append(failures, fmt.Sprintf("previousReleaseExemptions lists %s, which the previous release no longer refuses (or no frontend sends): remove the entry", k))
			continue
		}
		if e.Probe == "" || e.Symbol == "" || e.Why == "" {
			failures = append(failures, fmt.Sprintf("previousReleaseExemptions[%s] must name its Probe file, its Symbol and Why", k))
			continue
		}
		if isTest(e.Probe) {
			failures = append(failures, fmt.Sprintf("previousReleaseExemptions[%s]: the probe %s is a test; the fallback must be shipped code", k, e.Probe))
			continue
		}
		src, err := read(e.Probe)
		if err != nil {
			failures = append(failures, fmt.Sprintf("previousReleaseExemptions[%s]: the probe %s cannot be read: %v", k, e.Probe, err))
			continue
		}
		if !regexp.MustCompile(`\b` + regexp.QuoteMeta(e.Symbol) + `\b`).Match(src) {
			failures = append(failures, fmt.Sprintf("previousReleaseExemptions[%s]: the probe %s has no %s", k, e.Probe, e.Symbol))
			continue
		}
		if !strings.Contains(string(src), op) {
			failures = append(failures, fmt.Sprintf("previousReleaseExemptions[%s]: the probe %s never names the operation %s, so it is not the code that sends it", k, e.Probe, op))
		}
	}
	return failures, exempted
}

// skewDocuments gathers the frontend documents with the schemas each may be sent to.
func skewDocuments(t *testing.T, cur skewSchemas) (docs []skewDocument, unmatched int) {
	t.Helper()
	targets := consoleCodegenTargets(t)
	keys := make([]string, 0, len(cur))
	for k := range cur {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, d := range frontendDocuments(t) {
		file := strings.TrimPrefix(d.where, repoRoot+"/")
		if _, _, qerr := readDocument(d.text, DefaultGraphQLMaxQueryLength); qerr != nil {
			continue // a piece a program completes at run time
		}
		sd := skewDocument{file: file, op: opName(d.text), text: d.text}
		if rest, ok := strings.CutPrefix(file, "frontend/apps/console/src/gql/"); ok {
			dir, _, _ := strings.Cut(rest, "/")
			k, ok := targets[dir]
			if !ok {
				t.Fatalf("%s: generated directory %q has no schema in the console's codegen.ts", file, dir)
			}
			sd.targets = []string{k}
		} else {
			for _, k := range keys {
				if len(validationErrors(cur[k], d.text)) == 0 {
					sd.targets = append(sd.targets, k)
				}
			}
			sd.targets = narrowToNamedService(t, d, sd.targets)
			if len(sd.targets) == 0 {
				// Valid against no current schema: TestRealClientDocumentsAreWithinTheCostCeiling
				// fails it; here there is nothing to compare.
				unmatched++
				continue
			}
		}
		docs = append(docs, sd)
	}
	return docs, unmatched
}

func TestFrontendOperationsWorkAgainstThePreviousRelease(t *testing.T) {
	release, prev := previousReleaseSchemas(t)
	cur := currentSchemas(t)
	docs, unmatched := skewDocuments(t, cur)
	console := 0
	for _, d := range docs {
		if strings.HasPrefix(d.file, "frontend/apps/console/") {
			console++
		}
	}
	// Floors: an extraction that quietly found nothing would make this a gate that cannot fail.
	if console < 300 || len(docs)-console < 20 {
		t.Fatalf("found %d console and %d other frontend documents; the extraction has stopped finding them", console, len(docs)-console)
	}
	failures, exempted := judgeSkew(docs, cur, prev, previousReleaseExemptions, func(p string) ([]byte, error) {
		return os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(p)))
	})
	for _, f := range failures {
		t.Error(f)
	}
	t.Logf("%d frontend documents (%d console) checked against %s; %d exempted with a probe; %d valid against no current schema",
		len(docs), console, release, exempted, unmatched)
}

// The controls: the judgement above, on planted schemas, must fail each way it claims to.
func TestPreviousReleaseSkewControls(t *testing.T) {
	const prevSDL = `
schema { query: Query mutation: Mutation }
type Query { thing(token: String!): Thing }
type Mutation { save(request: SaveRequest!): Thing }
type Thing { token: String! }
input SaveRequest { token: String! kind: Kind }
enum Kind { A }
`
	const curSDL = `
schema { query: Query mutation: Mutation }
type Query { thing(token: String!, deep: Boolean): Thing }
type Mutation { save(request: SaveRequest!): Thing }
type Thing { token: String! added: String }
input SaveRequest { token: String! kind: Kind note: String }
enum Kind { A B }
`
	prev := skewSchemas{"area/schema.graphql": MustParseSchema(prevSDL, nil)}
	cur := skewSchemas{"area/schema.graphql": MustParseSchema(curSDL, nil)}
	doc := func(op, text string) skewDocument {
		return skewDocument{file: "frontend/apps/console/src/gql/area/graphql.ts", op: op, text: text, targets: []string{"area/schema.graphql"}}
	}
	probe := map[string][]byte{"frontend/apps/console/src/lib/api/area.ts": []byte("const SAVE_REFUSAL = 1; // SaveThing\n")}
	read := func(p string) ([]byte, error) {
		if b, ok := probe[p]; ok {
			return b, nil
		}
		return nil, os.ErrNotExist
	}
	plain := doc("Thing", "query Thing($token: String!) { thing(token: $token) { token } }")
	saveDoc := doc("SaveThing", "mutation SaveThing($request: SaveRequest!) { save(request: $request) { token } }")
	exempt := previousReleaseExemption{Probe: "frontend/apps/console/src/lib/api/area.ts", Symbol: "SAVE_REFUSAL", Why: "w"}

	cases := []struct {
		name       string
		docs       []skewDocument
		exemptions map[string]previousReleaseExemption
		want       string // "" = passes
	}{
		{"an operation the previous release serves passes", []skewDocument{plain}, nil, ""},
		{"a field new in this release fails",
			[]skewDocument{doc("Added", "query Added($token: String!) { thing(token: $token) { token added } }")}, nil, `Cannot query field "added"`},
		{"an argument new in this release fails",
			[]skewDocument{doc("Deep", "query Deep($token: String!) { thing(token: $token, deep: true) { token } }")}, nil, `Unknown argument "deep"`},
		{"a variable whose input type grew fails, naming the field and the enum value",
			[]skewDocument{saveDoc}, nil, "input field SaveRequest.note is not defined"},
		{"an operation on a schema the previous release did not serve fails",
			[]skewDocument{{file: "frontend/x.ts", op: "Thing", text: plain.text, targets: []string{"new-area/schema.graphql"}}}, nil, "not served by the previous release at all"},
		{"an exemption with its probe passes",
			[]skewDocument{saveDoc}, map[string]previousReleaseExemption{saveDoc.key(): exempt}, ""},
		{"an exemption whose probe file is missing fails",
			[]skewDocument{saveDoc}, map[string]previousReleaseExemption{saveDoc.key(): {Probe: "frontend/apps/console/src/lib/api/gone.ts", Symbol: "SAVE_REFUSAL", Why: "w"}}, "cannot be read"},
		{"an exemption whose probe lacks the symbol fails",
			[]skewDocument{saveDoc}, map[string]previousReleaseExemption{saveDoc.key(): {Probe: exempt.Probe, Symbol: "NO_SUCH_FALLBACK", Why: "w"}}, "has no NO_SUCH_FALLBACK"},
		{"an exemption whose probe is a test fails",
			[]skewDocument{saveDoc}, map[string]previousReleaseExemption{saveDoc.key(): {Probe: "frontend/apps/console/src/lib/api/area.test.ts", Symbol: "SAVE_REFUSAL", Why: "w"}}, "is a test"},
		{"an exemption with no reason fails",
			[]skewDocument{saveDoc}, map[string]previousReleaseExemption{saveDoc.key(): {Probe: exempt.Probe, Symbol: exempt.Symbol}}, "must name"},
		{"an exemption nothing needs fails",
			[]skewDocument{plain}, map[string]previousReleaseExemption{plain.key(): exempt}, "no longer refuses"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			failures, _ := judgeSkew(c.docs, cur, prev, c.exemptions, read)
			got := strings.Join(failures, "\n")
			if c.want == "" {
				if got != "" {
					t.Fatalf("want a pass, got:\n%s", got)
				}
				return
			}
			if !strings.Contains(got, c.want) {
				t.Fatalf("want a failure saying %q, got:\n%s", c.want, got)
			}
		})
	}
	// The enum half of a grown input, on its own.
	if got := grownInputs(saveDoc.text, cur["area/schema.graphql"].inner.AST(), prev["area/schema.graphql"].inner.AST()); !strings.Contains(strings.Join(got, ";"), "enum value Kind.B is not defined") {
		t.Fatalf("a grown enum was not reported: %v", got)
	}
}

func TestOTAAssignExemptionsRejectOtherSkew(t *testing.T) {
	const file = "frontend/apps/console/src/gql/bulk-changes/graphql.ts"
	const key = "device-management/schema.graphql"
	const old = `schema { query: Query mutation: Mutation }
type Query { planBulkChange(request: BulkChangeCreateRequest!): Plan }
type Mutation { createBulkChange(request: BulkChangeCreateRequest!): Plan }
type Plan { token: String }
input BulkChangeCreateRequest { token: String! }`
	prev := skewSchemas{key: MustParseSchema(old, nil)}
	for _, op := range []string{"PlanBulkChange", "CreateBulkChange"} {
		verb, field := "query", "planBulkChange"
		if op == "CreateBulkChange" {
			verb, field = "mutation", "createBulkChange"
		}
		d := skewDocument{file: file, op: op, targets: []string{key}}
		e := previousReleaseExemptions[d.key()]
		for _, tc := range []struct{ extra, selection, want string }{
			{"", "token", ""},
			{"other: String", "token", "BulkChangeCreateRequest.other"},
			{"", "token added", `Cannot query field "added"`},
		} {
			sdl := strings.Replace(old, "token: String!", "token: String! otaAssign: String "+tc.extra, 1)
			cur := skewSchemas{key: MustParseSchema(strings.Replace(sdl, "type Plan {", "type Plan { added: String", 1), nil)}
			d.text = fmt.Sprintf("%s %s($request: BulkChangeCreateRequest!) { %s(request: $request) { %s } }", verb, op, field, tc.selection)
			failures, n := judgeSkew([]skewDocument{d}, cur, prev, map[string]previousReleaseExemption{d.key(): e},
				func(string) ([]byte, error) { return []byte(field + " " + op), nil })
			if tc.want == "" {
				if n != 1 || len(failures) != 0 {
					t.Errorf("%s: otaAssign alone should be exempt: %v", op, failures)
				}
			} else if n != 0 || !strings.Contains(strings.Join(failures, "\n"), tc.want) {
				t.Errorf("%s: expected refusal for %s, got %v (%d exempted)", op, tc.want, failures, n)
			}
		}
	}
}

// gqlCall is a call that names its service: gql('user-management', LOGIN, ...).
var gqlCall = regexp.MustCompile(`\bgql(?:<[^>]*>)?\(\s*'([\w-]+)'\s*,\s*([A-Z][A-Z0-9_]*)\b`)

// namedServices maps a hand-written document's constant to the services its call sites name.
func namedServices(t *testing.T) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	for _, dir := range []string{"frontend/apps", "frontend/packages"} {
		walkFiles(t, filepath.Join(repoRoot, dir), func(p string) bool {
			return (strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".tsx")) && !isTest(p) && !strings.Contains(filepath.ToSlash(p), "/apps/console/")
		}, func(_, src string) {
			for _, m := range gqlCall.FindAllStringSubmatch(src, -1) {
				if out[m[2]] == nil {
					out[m[2]] = map[string]bool{}
				}
				out[m[2]][m[1]] = true
			}
		})
	}
	return out
}

var documentConst = regexp.MustCompile("(?:const|let)\\s+([A-Z][A-Z0-9_]*)\\s*=\\s*`([^`]*)`")

// narrowToNamedService keeps, for a hand-written document whose every call site names a
// service, only that service's data-plane schema: a document sent to user-management is
// judged against user-management's previous schema, not accepted because some other
// service's schema (an admin plane that shares a type) happens to take it.
func narrowToNamedService(t *testing.T, d clientDocument, targets []string) []string {
	t.Helper()
	src, err := os.ReadFile(filepath.FromSlash(d.where))
	if err != nil {
		return targets
	}
	var name string
	for _, m := range documentConst.FindAllStringSubmatch(string(src), -1) {
		if strings.Contains(m[2], opName(d.text)+"(") || strings.Contains(m[2], opName(d.text)+" {") {
			name = m[1]
		}
	}
	svcs := namedServices(t)[name]
	if name == "" || len(svcs) == 0 {
		return targets
	}
	var kept []string
	for _, k := range targets {
		for svc := range svcs {
			if k == svc+"/schema.graphql" {
				kept = append(kept, k)
			}
		}
	}
	if len(kept) == 0 {
		return targets
	}
	return kept
}
