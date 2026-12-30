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
	"frontend/apps/console/src/gql/automation-packages/graphql.ts#ExportAutomationPackage": {
		Probe:  "frontend/apps/console/src/lib/api/automation-packages.ts",
		Symbol: "packagesOffered",
		Why:    "The Console asks with this operation before it offers anything. An older pod's refusal, recognised by packageProblem, reads as an upgrade in progress: the import page says so and a profile's versions show no export.",
	},
	"frontend/apps/console/src/gql/automation-packages/graphql.ts#PlanAutomationPackage": {
		Probe:  "frontend/apps/console/src/lib/api/automation-packages.ts",
		Symbol: "packageProblem",
		Why:    "Sent only after the offer check. When it still reaches an older pod, packageProblem turns the refusal into the upgrade message and the person checks again later. It writes nothing.",
	},
	"frontend/apps/console/src/gql/automation-packages/graphql.ts#ApplyAutomationPackageRule": {
		Probe:  "frontend/apps/console/src/lib/api/automation-packages.ts",
		Symbol: "packageProblem",
		Why:    "An older pod runs nothing and packageProblem says that the upgrade is in progress. The first try returns to the comparison; a repeat after a lost answer keeps its request ID, so it can never add a second rule.",
	},
	"frontend/apps/console/src/gql/event-management/graphql.ts#LocalDwellGrid": {
		Probe:  "frontend/apps/console/src/lib/api/local-dwell.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "The heat map is offered only where geoFenceKinds lists prisms, which an older release never does. While event-management still upgrades, servedAfterUpgrade recognises the older pod's refusal and the tab says it is available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/dashboard-management/graphql.ts#Dashboards": {
		Probe:          "frontend/apps/console/src/lib/api/dashboard-list.ts",
		Symbol:         "listDashboards",
		Why:            "Only the lookup of pinned dashboards passes ids: getFavouriteRecords in lib/api/favourites.ts recognises an older pod's refusal of it, leaves those dashboards out and says they are available after the upgrade. Every other caller sends pageNumber, pageSize and name only.",
		OnlyInputField: "DashboardSearchCriteria.ids",
	},
	"frontend/apps/console/src/gql/dashboard-management/graphql.ts#PublishedDashboard": {
		Probe:  "frontend/apps/console/src/lib/api/dashboards.ts",
		Symbol: "getPublishedDashboard",
		Why:    "An older pod does not serve the id of a published dashboard and refuses the document. getPublishedDashboard recognises exactly that refusal and reads the board again without it, so the board opens; it only cannot be pinned.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#CreateBuilding": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Sent only by the building pages, after their reads were served. An older pod refuses the missing field before anything runs, and the page says the upgrade is not finished.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#SaveBuildingDraft": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Sent only by the building pages, after their reads were served. An older pod refuses the missing field before anything runs, and the page says the upgrade is not finished.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#PublishBuilding": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Sent only by the building pages, after their reads were served. An older pod refuses the missing field before anything runs, and the page says the upgrade is not finished.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#RuleRooms": {
		Probe:  "frontend/apps/console/src/lib/api/room-fences.ts",
		Symbol: "refusedAsUnserved",
		Why:    "A read. An older pod's refusal, recognised by exactly the missing field, hides everything about rooms in alarm rules, and the building pages work without it.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#RoomRules": {
		Probe:  "frontend/apps/console/src/lib/api/room-fences.ts",
		Symbol: "refusedAsUnserved",
		Why:    "A read, sent only by the building editor after RuleRooms was served. On an older pod's refusal, recognised by exactly the missing field, the kinds of zones it serves tell whether a room is offered, as before.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#RefreshBuildingFrame": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Sent only after PreviewBuildingPublication said that the frame moved. An older pod refuses the missing field before anything runs, and the page says the upgrade is not finished.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#RoomOwner": {
		Probe:  "frontend/apps/console/src/routes/geofences/resource.tsx",
		Symbol: "roomOwnerOf",
		Why:    "A read beside the geofence's own. Any refusal, an older pod's too, leaves the geofence on its page as an ordinary one, and the server still refuses a change of it.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#PreviewBuildingPublication": {
		Probe:  "frontend/apps/console/src/lib/api/room-fences.ts",
		Symbol: "refusedAsUnserved",
		Why:    "A read, sent only when RuleRooms named a room used in rules. An older pod's refusal, which writeProblem of buildings.ts recognises, reads as an upgrade in progress, and nothing is published.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#PublishBuildingRooms": {
		Probe:  "frontend/apps/console/src/lib/api/room-fences.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Sent only after PreviewBuildingPublication named a changed room. An older pod refuses the unknown argument before anything runs; writeProblem of buildings.ts recognises that, and the page says the upgrade is not finished.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#BindRoomFence": {
		Probe:  "frontend/apps/console/src/lib/api/room-fences.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Sent only from the building editor, for a room RuleRooms was served for. An older pod refuses the missing field before anything runs, and the dialog says that this is available after the upgrade.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#RetireRoomFence": {
		Probe:  "frontend/apps/console/src/lib/api/room-fences.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Sent only from the building editor, for a room RuleRooms was served for. An older pod refuses the missing field before anything runs, and the dialog says that this is available after the upgrade.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#BuildingReportedPositions": {
		Probe:  "frontend/apps/console/src/lib/api/reported-positions.ts",
		Symbol: "refusedAsUnserved",
		Why:    "A read. An older pod's refusal, recognised by exactly the missing field, hides everything about reported positions, and the building pages work without it.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#RollbackBuilding": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Sent only by the building pages, after their reads were served. An older pod refuses the missing field before anything runs, and the page says the upgrade is not finished.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#DeleteBuilding": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Sent only by the building pages, after their reads were served. An older pod refuses the missing field before anything runs, and the page says the upgrade is not finished.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#PlaceDevice": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Sent only by the building pages, after their reads were served. An older pod refuses the missing field before anything runs, and the page says the upgrade is not finished.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#UnplaceDevice": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Sent only by the building pages, after their reads were served. An older pod refuses the missing field before anything runs, and the page says the upgrade is not finished.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#BuildingVersions": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "A read, sent only by the building editor, which opens after BuildingDraft was served.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#Buildings": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Only the building pages send it. An older pod's refusal, recognised by exactly the missing field, reads there as an upgrade in progress. It is a read, so nothing ran.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#BuildingDraft": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Only the building pages send it. An older pod's refusal, recognised by exactly the missing field, reads there as an upgrade in progress. It is a read, so nothing ran.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#BuildingByToken": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Only the building pages send it. An older pod's refusal, recognised by exactly the missing field, reads there as an upgrade in progress. It is a read, so nothing ran.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#PublishedBuilding": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "refusedAsUnserved",
		Why:    "Only the building pages send it. An older pod's refusal, recognised by exactly the missing field, reads there as an upgrade in progress. It is a read, so nothing ran.",
	},
	"frontend/apps/console/src/gql/buildings/graphql.ts#BuildingView": {
		Probe:  "frontend/apps/console/src/lib/api/buildings.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Only the building page of a member limited to some customers sends it. servedAfterUpgrade recognises an older pod's refusal and the page says it is available after the upgrade. It is a read, so nothing ran.",
	},
	"frontend/apps/console/src/gql/favourites/graphql.ts#MyFavourites": {
		Probe:  "frontend/apps/console/src/lib/api/favourites.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Favourites are new in this release and an older pod serves neither operation. servedAfterUpgrade recognises that refusal and the list says it is available after the upgrade; nothing can be pinned until it was read.",
	},
	"frontend/apps/console/src/gql/favourites/graphql.ts#SetFavourite": {
		Probe:  "frontend/apps/console/src/lib/api/favourites.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Favourites are new in this release and an older pod serves neither operation. servedAfterUpgrade recognises that refusal and the person is told that it is available after the upgrade; the pins stay as they were and nothing ran on the older pod.",
	},
	"frontend/apps/dashboard/src/queries.ts#Dashboards": {
		Probe:          "frontend/apps/dashboard/src/load.ts",
		Symbol:         "listOpenableDashboards",
		Why:            "listOpenableDashboards constructs pagination-only criteria, so the viewer never sends ids to an older pod.",
		OnlyInputField: "DashboardSearchCriteria.ids",
	},
	"frontend/apps/console/src/gql/approvals-inbox/graphql.ts#AutomationApprovalsWaiting": {
		Probe:  "frontend/apps/console/src/lib/api/approvals-inbox.ts",
		Symbol: "getAutomationApprovalsWaiting",
		Why:    "Only the approvals inbox sends it, each area on its own. An older pod's refusal reads there as that area not having answered, never as nothing waiting; the other areas are listed as usual and the next poll asks again.",
	},
	"frontend/apps/console/src/gql/automation/graphql.ts#IntentApprovalsWaiting": {
		Probe:  "frontend/apps/console/src/lib/api/intent-approvals.ts",
		Symbol: "getIntentApprovalsWaiting",
		Why:    "Only the approvals inbox sends it, each area on its own. An older pod's refusal reads there as that area not having answered, never as nothing waiting; the other areas are listed as usual and the next poll asks again.",
	},
	"frontend/apps/console/src/gql/event-management/graphql.ts#FailedEventReplayAvailable": {
		Probe:  "frontend/apps/console/src/lib/api/ingest-failures.ts",
		Symbol: "getReplayAvailable",
		Why:    "An older pod refuses the whole document because it does not serve failedEventReplayAvailable. getReplayAvailable recognises that refusal and answers no, so the page shows the failure list as before, without replay controls.",
	},
	"frontend/apps/console/src/gql/event-management/graphql.ts#FailedEventReplays": {
		Probe:  "frontend/apps/console/src/lib/api/ingest-failures.ts",
		Symbol: "listReplays",
		Why:    "Sent only by the replay panel, which is rendered after a pod answered failedEventReplayAvailable with yes. If an older pod refuses this read during the upgrade, listReplays returns no jobs and the rest of the panel works.",
	},
	"frontend/apps/console/src/gql/approval-standing/graphql.ts#ApprovalStanding": {
		Probe:  "frontend/apps/console/src/lib/api/approval-standing.ts",
		Symbol: "getApprovalStanding",
		Why:    "An older pod refuses the document because it does not serve canApproveKinds and mayConfirmOwn. getApprovalStanding recognises that refusal and asks for the two fields it does serve; the other two stay unknown, and unknown offers no approval.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#GeoFenceKinds": {
		Probe:  "frontend/apps/console/src/lib/api/geofences.ts",
		Symbol: "GEO_FENCE_KINDS_REFUSAL",
		Why:    "An older pod does not serve geoFenceKinds. getGeoFenceKinds recognises exactly that refusal and answers the flat polygon, the only kind that pod stores, so the ordinary fence form works as before.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#ReviewZone": {
		Probe:  "frontend/apps/console/src/lib/api/zones.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Prisms and corridors are offered only where geoFenceKinds lists them, which an older pod never does. A request that still reaches one is refused whole, servedAfterUpgrade recognises that refusal and the page says they are available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#CreateZone": {
		Probe:  "frontend/apps/console/src/lib/api/zones.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Prisms and corridors are offered only where geoFenceKinds lists them, which an older pod never does. A request that still reaches one is refused whole, servedAfterUpgrade recognises that refusal and the page says they are available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#UpdateZone": {
		Probe:  "frontend/apps/console/src/lib/api/zones.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Prisms and corridors are offered only where geoFenceKinds lists them, which an older pod never does. A request that still reaches one is refused whole, servedAfterUpgrade recognises that refusal and the page says they are available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#LocalFrames": {
		Probe:  "frontend/apps/console/src/lib/api/local-frames.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Local frames are new in this release and an older pod serves none of their operations. servedAfterUpgrade recognises that refusal and the page says local frames are available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#LocalFrameByToken": {
		Probe:  "frontend/apps/console/src/lib/api/local-frames.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Local frames are new in this release and an older pod serves none of their operations. servedAfterUpgrade recognises that refusal and the page says local frames are available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#LocalFrameRevisions": {
		Probe:  "frontend/apps/console/src/lib/api/local-frames.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Local frames are new in this release and an older pod serves none of their operations. servedAfterUpgrade recognises that refusal and the page says local frames are available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#CreateLocalFrame": {
		Probe:  "frontend/apps/console/src/lib/api/local-frames.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Local frames are new in this release and an older pod serves none of their operations. servedAfterUpgrade recognises that refusal and the page says local frames are available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#UpdateLocalFrame": {
		Probe:  "frontend/apps/console/src/lib/api/local-frames.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Local frames are new in this release and an older pod serves none of their operations. servedAfterUpgrade recognises that refusal and the page says local frames are available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#DeleteLocalFrame": {
		Probe:  "frontend/apps/console/src/lib/api/local-frames.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "Local frames are new in this release and an older pod serves none of their operations. servedAfterUpgrade recognises that refusal and the page says local frames are available after the upgrade; nothing ran on the older pod.",
	},
	"frontend/apps/console/src/gql/event-processing/graphql.ts#GateCrossings": {
		Probe:  "frontend/apps/console/src/lib/api/event-processing.ts",
		Symbol: "servedAfterUpgrade",
		Why:    "An older pod does not serve gateCrossings. servedAfterUpgrade recognises that refusal and the crossings tab says it is available after the upgrade.",
	},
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
	"frontend/apps/console/src/gql/automation/graphql.ts#IntentAgentProposals": {
		Probe:  "frontend/apps/console/src/lib/api/intent-proposals.ts",
		Symbol: "INTENT_PROPOSALS_UNSERVED",
		Why:    "An older automation pod serves no agent proposals and refuses the whole document. orStillUpgrading recognises exactly that refusal, so the tab says the service is still upgrading rather than reading as an empty inbox.",
	},
	"frontend/apps/console/src/gql/automation/graphql.ts#IntentAgentProposalDetail": {
		Probe:  "frontend/apps/console/src/lib/api/intent-proposals.ts",
		Symbol: "INTENT_PROPOSALS_UNSERVED",
		Why:    "An older automation pod serves no agent proposals and refuses the whole document. orStillUpgrading recognises exactly that refusal, so the page says the service is still upgrading.",
	},
	"frontend/apps/console/src/gql/automation/graphql.ts#ApproveIntentAgentProposal": {
		Probe:  "frontend/apps/console/src/lib/api/intent-proposals.ts",
		Symbol: "INTENT_PROPOSALS_UNSERVED",
		Why:    "An older automation pod serves no agent proposals and refuses the whole document. orStillUpgrading recognises exactly that refusal, so the person is told to approve again after the upgrade; nothing was approved on the old pod.",
	},
	"frontend/apps/console/src/gql/automation/graphql.ts#RejectIntentAgentProposal": {
		Probe:  "frontend/apps/console/src/lib/api/intent-proposals.ts",
		Symbol: "INTENT_PROPOSALS_UNSERVED",
		Why:    "An older automation pod serves no agent proposals and refuses the whole document. orStillUpgrading recognises exactly that refusal, so the person is told to reject again after the upgrade; nothing was decided on the old pod.",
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
	"frontend/packages/dashboards/src/building.ts#DashboardBuildingView": {
		Probe:  "frontend/packages/dashboards/src/building.ts",
		Symbol: "NOT_SERVED",
		Why:    "Sent only by a building widget, which no older board holds. readBuilding recognises an older pod's refusal of the field, and the widget says that the upgrade is not finished. It is a read, so nothing ran.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#BuildingsOn": {
		Probe:  "frontend/apps/console/src/lib/buildings-here.ts",
		Symbol: "buildingsHere",
		Why:    "It is the probe itself: a read with no tokens. A pod that refuses it answers unknown, and the Console offers no entry to buildings.",
	},
	"frontend/packages/dashboards/src/building.ts#DashboardBuildingsOn": {
		Probe:  "frontend/packages/dashboards/src/building.ts",
		Symbol: "readBuilding",
		Why:    "A read, sent only after DashboardBuildingView was served and answered nothing. A pod that refuses it leaves the widget saying that the building is not available.",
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
	"frontend/apps/console/src/gql/device-management/graphql.ts#ProvisioningProfileRenewalKeyChange": {
		Probe:  "frontend/apps/console/src/lib/api/provisioning.ts",
		Symbol: "getRenewalKeyChange",
		Why:    "An older pod refuses the whole document because it does not serve x509RenewalKeyChange. getRenewalKeyChange recognises that refusal and answers null, and the form then does not offer the setting; the profile itself is read by its own query.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#SetProvisioningProfileRenewal": {
		Probe:          "frontend/apps/console/src/lib/api/provisioning.ts",
		Symbol:         "getRenewalKeyChange",
		Why:            "X509RenewalPolicyInput gained the optional allowKeyChange. The form sends it only after getRenewalKeyChange has read the setting, and only when it was changed; an older pod that still gets it refuses the save and changes nothing.",
		OnlyInputField: "X509RenewalPolicyInput.allowKeyChange",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#EdgeAgents": {
		Probe:  "frontend/apps/console/src/lib/api/edge-agents.ts",
		Symbol: "listEdgeAgents",
		Why:    "An older pod refuses the whole document because it does not serve edgeAgents. listEdgeAgents recognises that refusal and answers null, and the page says the platform is still being upgraded and asks again every 30 seconds.",
	},
	"frontend/apps/console/src/gql/device-management/graphql.ts#AgentProposals": {
		Probe:  "frontend/apps/console/src/lib/api/agent-proposals.ts",
		Symbol: "listAgentProposals",
		Why:    "AgentProposalKind gained BULK_CHANGE, which this document could only carry as a filter. listAgentProposals refuses that filter and the inbox asks with none, so an older pod is never sent the value.",
	},
	"frontend/apps/console/src/gql/board-reports/graphql.ts#BoardReports": {
		Probe:  "frontend/apps/console/src/lib/api/board-reports.ts",
		Symbol: "refusedAsUnserved",
		Why:    "An older pod refuses the whole document because it does not serve boardReports. listBoardReports recognises that refusal and answers null, and the page says the platform is still being upgraded.",
	},
	"frontend/apps/console/src/gql/board-reports/graphql.ts#BoardReportRuns": {
		Probe:  "frontend/apps/console/src/lib/api/board-reports.ts",
		Symbol: "listBoardReports",
		Why:    boardReportSkew,
	},
	"frontend/apps/console/src/gql/board-reports/graphql.ts#SaveBoardReport": {
		Probe:  "frontend/apps/console/src/lib/api/board-reports.ts",
		Symbol: "listBoardReports",
		Why:    boardReportSkew,
	},
	"frontend/apps/console/src/gql/board-reports/graphql.ts#PauseBoardReport": {
		Probe:  "frontend/apps/console/src/lib/api/board-reports.ts",
		Symbol: "listBoardReports",
		Why:    boardReportSkew,
	},
	"frontend/apps/console/src/gql/board-reports/graphql.ts#DeleteBoardReport": {
		Probe:  "frontend/apps/console/src/lib/api/board-reports.ts",
		Symbol: "listBoardReports",
		Why:    boardReportSkew,
	},
	"frontend/apps/console/src/gql/board-reports/graphql.ts#SetBoardReportDelivery": {
		Probe:  "frontend/apps/console/src/lib/api/board-reports.ts",
		Symbol: "listBoardReports",
		Why:    boardReportSkew,
	},
	"frontend/apps/console/src/gql/board-reports/graphql.ts#TestBoardReport": {
		Probe:  "frontend/apps/console/src/lib/api/board-reports.ts",
		Symbol: "listBoardReports",
		Why:    boardReportSkew,
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#BulkChangeCommandLines": {
		Probe:  "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol: "OTA_UNSERVED_REFUSALS",
		Why:    "Only a commands.send change, offered when the server reports protocol 5, sends the command references. An older pod refuses the document before running it, and the console says the lines are unavailable until the upgrade completes; other changes use their own query.",
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#PlanBulkChange": {
		Probe:          "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol:         "planBulkChange",
		Why:            commandsSendSkew,
		OnlyInputField: "BulkChangeCreateRequest.commandsSend",
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#PlanOTABulkChange": {
		Probe:          "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol:         "planBulkChange",
		Why:            commandsSendSkew,
		OnlyInputField: "BulkChangeCreateRequest.commandsSend",
	},
	"frontend/apps/console/src/gql/bulk-changes/graphql.ts#CreateBulkChange": {
		Probe:          "frontend/apps/console/src/lib/api/bulk-changes.ts",
		Symbol:         "createBulkChange",
		Why:            commandsSendSkew,
		OnlyInputField: "BulkChangeCreateRequest.commandsSend",
	},
	"frontend/apps/console/src/gql/outcome-intents/graphql.ts#OutcomeIntents": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-intents.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-intents/graphql.ts#CheckOutcomeIntent": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-intents.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-intents/graphql.ts#PublishOutcomeIntent": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-intents.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-intents/graphql.ts#RetireOutcomeIntent": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-intents.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-intents/graphql.ts#DeclineOutcomeReview": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-intents.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-intents/graphql.ts#PrepareOutcomeExecution": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-intents.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-intents/graphql.ts#OutcomeReviewsWaiting": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-intents.ts",
		Symbol: "getOutcomeReviewsWaiting",
		Why:    "An older pod does not serve waiting outcome reviews. getOutcomeReviewsWaiting recognises exactly that refusal and answers that it is served after the upgrade, so the inbox shows its other reviews.",
	},
	"frontend/apps/console/src/gql/outcome-runs/graphql.ts#OutcomeExecutions": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-runs.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-runs/graphql.ts#OutcomeStopTargets": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-runs.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-runs/graphql.ts#StopOutcomeExecution": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-runs.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-runs/graphql.ts#ProfileOutcome": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-equipment.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-runs/graphql.ts#SetDeviceProfileOutcome": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-equipment.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-runs/graphql.ts#ClearDeviceProfileOutcome": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-equipment.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
	},
	"frontend/apps/console/src/gql/outcome-runs/graphql.ts#OutcomeDevice": {
		Probe:  "frontend/apps/console/src/lib/api/outcome-equipment.ts",
		Symbol: "servedAfterUpgrade",
		Why:    outcomeSkew,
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

// outcomeSkew is why every operation of an outcome intent may meet an older pod.
const outcomeSkew = "Outcome intents are new in this release and an older pod serves none of their operations. servedAfterUpgrade recognises that refusal and the page says that it is available after the upgrade; nothing ran on the older pod."

const commandsSendSkew = "The console names commandsSend only for a commands.send change, which it offers only when the server reports that kind available on protocol 5. An older pod that still receives one refuses the request before it runs anything."

const boardReportSkew = "The page offers this only after listBoardReports was answered by a service that serves board reports; the answer of an older pod is null and offers nothing. notification-management stops its old pod before it starts the new one, so no older pod can answer after that."

const rolloutScheduleSkew = "gqlWithSchedule (lib/api/rollout-schedule-support.ts) recognises an older pod's refusal of the start time and maintenance window fields, which executed nothing, and sends the same operation without them: the pages then show no schedule. A new rollout that has a schedule is still refused by that pod, because its request carries input fields the pod does not define, so none is created without its window."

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
