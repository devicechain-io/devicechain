// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type ao4Entry struct {
	// via is a direct call to an evidence hook or a classified forwarding path.
	via string
	// excluded explains why this effect does not take an observation of its own.
	excluded string
}

// Generic component lifecycle names identify unrelated methods too. The
// component-specific callbacks they register are still discovered and checked.
func ao4WatchName(name string) bool {
	switch name {
	case "main", "afterMicroserviceInitialized", "ExecuteStart", "Start", "NewApi", "handle", "run":
		return false
	}
	return true
}

func ao4EntryName(id string) string {
	return id[strings.LastIndexByte(id, '.')+1:]
}

// Discover callers of the lower-level effect primitives and of the classified
// effect paths. A new resolver, worker callback or API that forwards to a
// protected path requires a classification even when it inherits its evidence.
func TestAO4EffectEntryPointCoverage(t *testing.T) {
	for _, service := range []struct {
		name    string
		sinks   []string
		hooks   []string
		entries map[string]ao4Entry
	}{
		{"command-delivery", []string{
			"insertBatchCommands", "stampControlEvidence", "controlEvidenceFor", "MarkSent",
			"MarkSentByToken", "ConfirmDispatch", "claimForPull", "DrainableCommands",
		}, []string{"stampControlEvidence", "controlEvidenceFor"}, ao4CommandEntries},
		{"device-management", []string{
			"applyAttributePatchTx", "observeControlEffect", "observeControlAttributeEffect",
			"SyncDeviceConfiguration", "PublishDesiredConfiguration",
		}, []string{"observeControlEffect", "observeControlAttributeEffect"}, ao4ConfigurationEntries},
	} {
		t.Run(service.name, func(t *testing.T) {
			decls := ao4SourceReferences(t, filepath.Join("..", "..", service.name))
			watched := make(map[string]bool)
			for _, sink := range service.sinks {
				watched[sink] = true
			}
			for id := range service.entries {
				name := ao4EntryName(id)
				if ao4WatchName(name) {
					watched[name] = true
				}
			}
			for id, refs := range decls {
				if _, classified := service.entries[id]; classified {
					continue
				}
				for _, sink := range service.sinks {
					if ao4EntryName(id) == sink && !refs[sink] {
						// Evidence helpers and the transactional attribute
						// primitive are infrastructure called by the entries.
						switch sink {
						case "controlEvidenceFor", "stampControlEvidence", "observeControlEffect", "applyAttributePatchTx", "PublishDesiredConfiguration":
						default:
							t.Errorf("unclassified effect entry point %s", id)
						}
					}
				}
				for name := range refs {
					if watched[name] {
						t.Errorf("unclassified effect entry point %s (references %s)", id, name)
						break
					}
				}
			}
			proven := make(map[string]bool)
			for _, hook := range service.hooks {
				proven[hook] = true
			}
			for id, entry := range service.entries {
				refs, exists := decls[id]
				if !exists {
					t.Errorf("classified effect entry point %s no longer exists", id)
					continue
				}
				if (entry.via == "") == (entry.excluded == "") {
					t.Errorf("%s needs exactly one evidence route or reason for exclusion", id)
				}
				if entry.via != "" && !refs[entry.via] {
					t.Errorf("%s no longer reaches %s", id, entry.via)
				}
			}
			for range service.entries {
				for id, entry := range service.entries {
					if proven[entry.via] && !strings.HasPrefix(id, "graphql/") {
						proven[ao4EntryName(id)] = true
					}
				}
			}
			for id, entry := range service.entries {
				if entry.via != "" && !proven[entry.via] {
					t.Errorf("%s has no route to an evidence hook through %s", id, entry.via)
				}
			}
		})
	}
}

func ao4SourceReferences(t *testing.T, root string) map[string]map[string]bool {
	t.Helper()
	decls := make(map[string]map[string]bool)
	fset := token.NewFileSet()
	require.NoError(t, filepath.WalkDir(root, func(path string, file fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		src, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, declaration := range src.Decls {
			fn, ok := declaration.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			receiver := ""
			if fn.Recv != nil {
				expr := fn.Recv.List[0].Type
				if ptr, ok := expr.(*ast.StarExpr); ok {
					expr = ptr.X
				}
				if typ, ok := expr.(*ast.Ident); ok {
					receiver = typ.Name
				}
			}
			id := filepath.ToSlash(rel) + ":" + receiver + "." + fn.Name.Name
			refs := make(map[string]bool)
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				switch expr := node.(type) {
				case *ast.SelectorExpr:
					refs[expr.Sel.Name] = true // includes method values registered as callbacks
				case *ast.CallExpr:
					if name, ok := expr.Fun.(*ast.Ident); ok {
						refs[name.Name] = true
					}
				}
				return true
			})
			decls[id] = refs
		}
		return nil
	}))
	return decls
}

var ao4CommandEntries = map[string]ao4Entry{
	"model/api.go:Api.CreateCommand":                                                        {via: "controlEvidenceFor"},
	"graphql/mutations.go:SchemaResolver.CreateCommand":                                     {via: "CreateCommand"},
	"model/bulk_command_receipts.go:Api.sendBulkCommand":                                    {via: "CreateCommand"},
	"model/bulk_command_receipts.go:Api.DecideBulkCommand":                                  {via: "sendBulkCommand"},
	"graphql/bulk_commands.go:SchemaResolver.DecideBulkCommand":                             {via: "DecideBulkCommand"},
	"model/api_reissue.go:Api.ReissueCommand":                                               {via: "CreateCommand"},
	"graphql/mutations.go:SchemaResolver.ReissueCommand":                                    {via: "ReissueCommand"},
	"model/api_batch.go:Api.CreateCommandBatch":                                             {via: "decideCommandBatch"},
	"model/api_batch.go:Api.decideCommandBatch":                                             {via: "controlEvidenceFor"},
	"model/api_batch.go:.insertBatchCommands":                                               {via: "stampControlEvidence"},
	"graphql/mutations_batch.go:SchemaResolver.CreateCommandBatch":                          {via: "CreateCommandBatch"},
	"model/api_batch_retry.go:Api.RetryCommandBatch":                                        {via: "decideRetry"},
	"model/api_batch_retry.go:Api.decideRetry":                                              {via: "decideCommandBatch"},
	"graphql/mutations_batch.go:SchemaResolver.RetryCommandBatch":                           {via: "RetryCommandBatch"},
	"model/api_campaign_track.go:Api.retryCampaignBatch":                                    {via: "RetryCommandBatch"},
	"model/api_campaign_track.go:Api.RetryCampaignFailed":                                   {via: "retryCampaignBatch"},
	"graphql/campaigns.go:SchemaResolver.RetryCampaignFailed":                               {via: "RetryCampaignFailed"},
	"model/api_campaign.go:Api.dispatchCampaignBatch":                                       {via: "decideCommandBatch"},
	"model/api_campaign.go:Api.fireCampaign":                                                {via: "dispatchCampaignBatch"},
	"model/api_campaign.go:Api.tickTenant":                                                  {via: "fireCampaign"},
	"model/api_campaign.go:Api.TickCampaigns":                                               {via: "tickTenant"},
	"processor/CampaignScheduler.go:CampaignScheduler.runOnce":                              {via: "TickCampaigns"},
	"processor/CampaignScheduler.go:.NewCampaignScheduler":                                  {via: "runOnce"},
	"model/agent_execution.go:Api.executeCommandProposalAttempt":                            {via: "controlEvidenceFor"},
	"model/agent_execution.go:Api.executeCommandProposal":                                   {via: "executeCommandProposalAttempt"},
	"model/agent_approval.go:Api.ApproveAgentProposal":                                      {via: "executeCommandProposal"},
	"graphql/agent_proposals.go:SchemaResolver.ApproveAgentProposal":                        {via: "ApproveAgentProposal"},
	"model/api.go:Api.MarkSent":                                                             {excluded: "Sweep, nudge and re-enabled-device push claim. AO-4 observes enqueue only."},
	"model/api.go:Api.DrainableCommands":                                                    {excluded: "Transport backlog selection ahead of the transport claim."},
	"model/api.go:Api.MarkSentByToken":                                                      {excluded: "Transport wake-drain claim of a queued command."},
	"model/api.go:Api.ConfirmDispatch":                                                      {excluded: "Final nonce confirmation of an already claimed push."},
	"model/api_pull.go:Api.PullCommands":                                                    {excluded: "Pull selects and hands out existing commands, including redelivery."},
	"model/api_pull.go:Api.claimForPull":                                                    {excluded: "Pull CAS for the first handout and SENT reclaims."},
	"graphql/mutations.go:SchemaResolver.ConfirmCommandDispatch":                            {excluded: "GraphQL adapter to the final push confirmation."},
	"graphql/mutations.go:SchemaResolver.MarkCommandSent":                                   {excluded: "GraphQL adapter to the transport drain claim."},
	"graphql/mutations_pull.go:SchemaResolver.PullCommands":                                 {excluded: "GraphQL adapter to device pull."},
	"graphql/queries.go:SchemaResolver.DrainableCommands":                                   {excluded: "GraphQL adapter to the transport backlog read."},
	"processor/CommandDeliveryProcessor.go:CommandDeliveryProcessor.deliverCommand":         {excluded: "Broker publish of an existing command after MarkSent wins."},
	"processor/CommandDeliveryProcessor.go:CommandDeliveryProcessor.deliverTenantBatch":     {excluded: "Routes already queued commands through the push claim."},
	"processor/CommandDeliveryProcessor.go:CommandDeliveryProcessor.deliverPendingCommands": {excluded: "Sweeps already queued commands in dispatch order."},
	"processor/CommandDeliveryProcessor.go:CommandDeliveryProcessor.DrainDevice":            {excluded: "Nudge reuses the push claim for the sole queued command."},
	"processor/CommandDeliveryProcessor.go:CommandDeliveryProcessor.sweepLocked":            {excluded: "Locked expiry and push pass over existing rows."},
	"processor/CommandDeliveryProcessor.go:CommandDeliveryProcessor.ExecuteStart":           {excluded: "Startup/reconnect schedules the ordinary locked push pass."},
	"processor/CommandDeliveryProcessor.go:CommandDeliveryProcessor.runSweepTicker":         {excluded: "Ticker schedules the ordinary locked push pass."},
	"processor/DispatchNudger.go:dispatchNudger.run":                                        {excluded: "The nudge worker hands requests to DrainDevice."},
	"processor/DisabledGate.go:CommandDeliveryProcessor.ResumeDevice":                       {excluded: "Re-enabled device releases and dispatches existing backlog."},
	"processor/DisabledGate.go:CommandDeliveryProcessor.syncTenant":                         {excluded: "Roster reconciliation can resume the device backlog."},
	"processor/DisabledGate.go:CommandDeliveryProcessor.EnsureTenantSynced":                 {excluded: "Initial disabled-gate sync can resume the device backlog."},
	"processor/DisabledGate.go:CommandDeliveryProcessor.syncDisabledGate":                   {excluded: "Periodic roster reconciliation forwards to the resume path."},
	"processor/DisabledGate.go:CommandDeliveryProcessor.runGateSyncTicker":                  {excluded: "Ticker invokes the existing roster reconciliation."},
	"processor/RosterConsumer.go:RosterConsumer.handle":                                     {excluded: "Enable events invoke the existing resume path."},
	"main.go:.afterMicroserviceInitialized":                                                 {via: "NewCampaignScheduler"},
}

var ao4ConfigurationEntries = map[string]ao4Entry{
	"model/api_attributes.go:Api.SetEntityAttribute":                               {via: "observeControlAttributeEffect"},
	"model/api_attributes.go:Api.DeleteEntityAttribute":                            {via: "observeControlAttributeEffect"},
	"graphql/mutations_attributes.go:SchemaResolver.SetEntityAttribute":            {via: "SetEntityAttribute"},
	"graphql/mutations_attributes.go:SchemaResolver.DeleteEntityAttribute":         {via: "DeleteEntityAttribute"},
	"model/api_control_observation.go:Api.observeControlAttributeEffect":           {via: "observeControlEffect"},
	"model/api_configuration_restore.go:Api.applyConfigurationDocument":            {via: "observeControlAttributeEffect"},
	"model/api_configuration_restore.go:Api.RestoreDeviceConfiguration":            {via: "applyConfigurationDocument"},
	"model/api_configuration_restore.go:Api.CopyDeviceConfiguration":               {via: "applyConfigurationDocument"},
	"graphql/resolvers_configuration.go:SchemaResolver.RestoreDeviceConfiguration": {via: "RestoreDeviceConfiguration"},
	"graphql/resolvers_configuration.go:SchemaResolver.CopyDeviceConfiguration":    {via: "CopyDeviceConfiguration"},
	"model/api_facet_import.go:Api.importFacetValue":                               {via: "observeControlAttributeEffect"},
	"model/api_facet_import.go:Api.ImportFacetValues":                              {via: "importFacetValue"},
	"graphql/resolvers_facet_import.go:SchemaResolver.ImportFacetValues":           {via: "ImportFacetValues"},
	"model/api_fleet_operation_post.go:Api.PostFleetLine":                          {via: "observeControlEffect"},
	"model/api_fleet_operation_drive.go:Api.DriveFleetOperation":                   {via: "PostFleetLine"},
	"model/outcome.go:Api.runOutcomeStep":                                          {via: "DriveFleetOperation"},
	"model/outcome.go:Api.driveOutcome":                                            {via: "runOutcomeStep"},
	"model/outcome.go:Api.ConfirmOutcomePermit":                                    {via: "driveOutcome"},
	"model/api_fleet_expiry_sweep.go:Api.sweepOutcomeResponses":                    {excluded: "Judges device answers. It drives with acting off, which never posts a step."},
	"model/api_fleet_expiry_sweep.go:Api.SweepExpiredFleetOperations":              {excluded: "Expires operations and judges device answers. It posts nothing."},
	"graphql/outcomes.go:SchemaResolver.ConfirmOutcomePermit":                      {via: "ConfirmOutcomePermit"},
	"fleet_expiry_sweep.go:.initFleetExpirySweep":                                  {excluded: "Schedules the expiry sweep, which posts nothing."},
	"model/api_fleet_driver_loop.go:Api.RunFleetDriver":                            {via: "DriveFleetOperation"},
	"fleet_driver.go:.initFleetDriver":                                             {via: "RunFleetDriver"},
	"main.go:.afterMicroserviceInitialized":                                        {via: "initFleetDriver"},
	"model/api.go:Api.evictFenceSetVersion":                                        {excluded: "Writes the tenant-server geofence cache version."},
	"model/api_geofences.go:Api.announceMintedGeoFenceSet":                         {excluded: "Publishes a geofence set version and updates tenant cache metadata."},
	"model/api_geofences.go:Api.CreateGeoFence":                                    {excluded: "Creates tenant geofence data."},
	"model/api_geofences.go:Api.createGeoFence":                                    {excluded: "Creates tenant geofence data, a room's included."},
	"model/api_geofences.go:Api.deleteGeoFence":                                    {excluded: "Removes tenant geofence data, a room's included."},
	"model/building_versions.go:Api.PublishBuilding":                               {excluded: "Publishes a building plan without room confirmations."},
	"model/room_fence.go:Api.bindRoomFence":                                        {excluded: "Creates the geofence a building room owns."},
	"model/room_fence.go:Api.retireRoomFence":                                      {excluded: "Removes the geofence a building room owns."},
	"model/room_fence.go:Api.BindRoomFence":                                        {excluded: "Creates the geofence a building room owns."},
	"model/room_fence.go:Api.RetireRoomFence":                                      {excluded: "Removes the geofence a building room owns."},
	"graphql/buildings.go:SchemaResolver.PublishBuilding":                          {excluded: "GraphQL adapter to publishing a building plan."},
	"graphql/room_fences.go:SchemaResolver.BindRoomFence":                          {excluded: "GraphQL adapter to a room's geofence."},
	"graphql/room_fences.go:SchemaResolver.RetireRoomFence":                        {excluded: "GraphQL adapter to a room's geofence."},
	"model/building_versions.go:Api.publishBuilding":                               {excluded: "Publishes a building plan and the geofences its rooms own."},
	"model/api_geofences.go:Api.DeleteGeoFence":                                    {excluded: "Removes tenant geofence data."},
	"model/api_geofences.go:Api.UpdateGeoFence":                                    {excluded: "Updates tenant geofence data."},
	"graphql/mutations_delete.go:SchemaResolver.DeleteGeoFence":                    {excluded: "GraphQL adapter to tenant geofence deletion."},
	"graphql/mutations_geofences.go:SchemaResolver.CreateGeoFence":                 {excluded: "GraphQL adapter to tenant geofence creation."},
	"graphql/mutations_geofences.go:SchemaResolver.UpdateGeoFence":                 {excluded: "GraphQL adapter to tenant geofence updates."},
	"model/api_configuration_delivery.go:Api.sendDesiredConfiguration":             {excluded: "Checks the current owner before delivering an already committed revision."},
	"model/desired_publish.go:Api.sendObligatedDesired":                            {excluded: "Delivers an already committed revision after its attempt row is stored."},
	"model/api_configuration_delivery.go:Api.publishMintedConfiguration":           {excluded: "Publishes a previously committed desired revision to its device."},
	"model/api_configuration_delivery.go:Api.publishLatestConfiguration":           {excluded: "Replays the latest already committed desired revision."},
	"model/control_route_request.go:Api.controlRoutes":                             {excluded: "Reopening a route replays committed revisions; it admits nothing new."},
	"model/control_route_request.go:Api.AnswerRoutes":                              {excluded: "Owner adapter to the route operation above."},
	"model/api_configuration_delivery.go:Api.redeliverConfiguration":               {excluded: "Replays already committed revisions after a route reopens."},
	"model/api_configuration_delivery.go:Api.SyncDeviceConfiguration":              {excluded: "Refreshes desired state from committed configuration on device sync."},
	"model/api_configuration_delivery.go:Api.syncDeviceConfiguration":              {excluded: "Refreshes from committed attributes and offers the revision through the fenced writer in Preview."},
	"model/gateway_reports.go:Api.recordGatewayReport":                             {excluded: "Records a binding or verdict, or forwards a bound sync to the shared configuration path."},
	"model/gateway_reports.go:Api.HandleGatewayReport":                             {excluded: "Validates gateway reports and replies only with a challenge or the exact settled report."},
	"main.go:.createNatsComponents":                                                {excluded: "Registers the Preview report handler and publishes its report-only replies."},
	"model/api_attribute_repairs.go:Api.repairAttribute":                           {excluded: "Recomputes desired state from already stored attribute values after repair."},
	"model/api_devices.go:Api.UpdateDeviceWithBreakGlass":                          {excluded: "Device/profile lifecycle refresh republishes derived configuration."},
	"model/api_group_scoping.go:Api.writeAttrThenRecompute":                        {excluded: "Runs the caller's transaction and publishes the committed revision. The caller supplies the evidence hook."},
	"processor/device_reports_consumer.go:DeviceReportsConsumer.handle":            {excluded: "Replies to sync requests with an already committed desired revision."},
	"model/api_devices.go:Api.UpdateDevice":                                        {excluded: "Device lifecycle adapter can refresh configuration derived from the profile."},
	"model/api_devices.go:Api.updateDevice":                                        {excluded: "Shared body of UpdateDevice and UpdateDeviceWithBreakGlass, run under the replay lifecycle lock; refreshes configuration derived from the profile."},
	"graphql/mutations_devices.go:SchemaResolver.UpdateDevice":                     {excluded: "GraphQL adapter to the device lifecycle update."},
	"model/api_attribute_repairs.go:Api.DrainAttributeRepairs":                     {excluded: "Repairs derived configuration for committed attribute writes."},
	"main.go:.initOwnershipDrain":                                                  {excluded: "Schedules the repair drain for writes already committed."},
}
