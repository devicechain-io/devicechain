// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Each entry describes one source call or an exception with a reviewed count.
// The inventory includes forwarding edges where the gate lives in a different
// function, service or transaction. Watching their callees also catches a new
// caller of a low-level writer.
type claimsPath struct {
	file, caller, effect, before string
	exception                    *claimsException
}

type claimsException struct {
	count  int
	reason string
}

const (
	claimsDM  = "services/device-management/"
	claimsCD  = "services/command-delivery/"
	claimsEP  = "services/event-processing/"
	claimsLW  = "services/lwm2m-ingest/"
	claimsSP  = "services/sparkplug-ingest/"
	claimsOC  = "services/outbound-connectors/"
	claimsES  = "services/event-sources/"
	claimsOTA = "services/update-management/"
	claimsDL  = "core/cmddownlink/"
	claimsMSG = "core/messaging/"
	claimsED  = "edge/dc-edge-agent/"
)

var claimsPaths = []claimsPath{
	// Settings. All five patch entries share the transaction-local gate.
	{claimsDM + "model/api_attributes.go", "Api.SetEntityAttribute", "applyAttributePatchTx", "", nil},
	{claimsDM + "model/api_attributes.go", "Api.DeleteEntityAttribute", "applyAttributePatchTx", "", nil},
	{claimsDM + "model/api_configuration_restore.go", "Api.RestoreDeviceConfiguration", "applyConfigurationDocument", "", nil},
	{claimsDM + "model/api_configuration_restore.go", "Api.CopyDeviceConfiguration", "applyConfigurationDocument", "", nil},
	{claimsDM + "model/api_configuration_restore.go", "Api.applyConfigurationDocument", "applyAttributePatchTx", "", nil},
	{claimsDM + "model/api_facet_import.go", "Api.ImportFacetValues", "importFacetValue", "", nil},
	{claimsDM + "model/api_facet_import.go", "Api.importFacetValue", "applyAttributePatchTx", "", nil},
	{claimsDM + "model/api_fleet_operation_post.go", "Api.PostFleetLine", "applyAttributePatchTx", "", nil},
	{claimsDM + "model/api_attribute_owner.go", "Api.applyAttributePatchTx", "delete EntityAttribute", "admitAttributeKeys", nil},
	{claimsDM + "model/api_attribute_owner.go", "Api.applyAttributePatchTx", "upsertAttributeOnTx", "admitAttributeKeys", nil},
	{claimsDM + "model/api_attribute_owner.go", "Api.applyAttributePatchTx", "bumpAttributeGenerationTx", "admitAttributeKeys", nil},
	{claimsDM + "model/api_attribute_owner.go", "upsertAttributeOnTx", "write EntityAttribute", "", nil},
	{claimsDM + "model/api_attribute_generation.go", "bumpAttributeGenerationTx", "write AttributeGeneration", "", nil},
	{claimsDM + "model/api_delete.go", "Api.deleteEntityAttributesOnTx", "delete EntityAttribute", "", &claimsException{1, "Device/entity cascade deletes its owned data during teardown."}},
	{claimsDM + "model/api_delete.go", "Api.deleteEntityAttributesOnTx", "delete AttributeGeneration", "", &claimsException{1, "Device cascade deletes the generation heads of the deleted owner."}},
	{claimsDM + "model/api_attribute_orphans.go", "Api.deleteAttributeOrphanBatch", "delete EntityAttribute", "", &claimsException{1, "Orphan sweep rechecks owner absence before removing unreachable attributes."}},
	{claimsDM + "model/api_attribute_orphans.go", "Api.deleteAttributeOrphanBatch", "delete AttributeGeneration", "", &claimsException{1, "Orphan sweep deletes the generation heads of the missing owner."}},
	{claimsDM + "model/api_configuration.go", "mintConfigurationRevision", "write DeviceConfigurationRevision", "", nil},
	{claimsDM + "model/api_configuration_restore.go", "Api.applyConfigurationDocument", "mintConfigurationRevision", "admit", nil},
	{claimsDM + "model/api_configuration.go", "reconcileDeclaredConfiguration", "mintConfigurationRevision", "admit", nil},
	// Sync and repair can apply a changed profile declaration to stored SHARED values. Both admit
	// the changed keys: sync before it mints, repair inside reconcileDeclaredConfiguration.
	{claimsDM + "model/api_configuration_delivery.go", "Api.SyncDeviceConfiguration", "mintConfigurationRevision", "admit", nil},
	{claimsDM + "model/api_attributes.go", "Api.DeleteEntityAttribute", "reconcileDeviceConfigurationOnTx", "prepareConfigurationAdmission", nil},
	{claimsDM + "model/api_fleet_operation_post.go", "Api.PostFleetLine", "reconcileAttributePatchOnTx", "applyAttributePatchTx", nil},
	{claimsDM + "model/api_facet_import.go", "Api.importFacetValue", "reconcileAttributeWriteOnTx", "applyAttributePatchTx", nil},
	{claimsDM + "model/api_group_scoping.go", "Api.writeAttrThenRecompute", "reconcileAttributeWriteOnTx", "write", nil},
	{claimsDM + "model/api_group_scoping.go", "Api.reconcileAttributeWriteOnTx", "reconcileAttributePatchOnTx", "", nil},
	{claimsDM + "model/api_group_scoping.go", "Api.reconcileAttributePatchOnTx", "reconcileDeviceConfigurationOnTx", "prepareConfigurationAdmission", nil},
	{claimsDM + "model/api_group_scoping.go", "Api.reconcileAttributePatchOnTx", "reconcileDeclaredConfiguration", "prepareConfigurationAdmission", nil},
	{claimsDM + "model/api_configuration.go", "Api.reconcileDeviceConfigurationOnTx", "reconcileDeclaredConfiguration", "", nil},
	{claimsDM + "model/api_attribute_repairs.go", "Api.repairAttribute", "reconcileDeviceConfigurationOnTx", "prepareConfigurationAdmission", nil},
	{claimsDM + "model/api_configuration_delivery.go", "Api.publishMintedConfiguration", "sendDesiredConfiguration", "", nil},
	{claimsDM + "model/api_configuration_delivery.go", "Api.publishLatestConfiguration", "sendDesiredConfiguration", "", nil},
	{claimsDM + "model/api_configuration_delivery.go", "Api.SyncDeviceConfiguration", "sendDesiredConfiguration", "", nil},
	{claimsDM + "model/api_configuration_delivery.go", "Api.sendDesiredConfiguration", "PublishDesiredConfiguration", "",
		&claimsException{2, "One dormant fast path and one verified SHADOW delivery under the owner lock."}},
	{claimsDM + "processor/desired_publisher.go", "DesiredConfigurationWriter.PublishDesiredConfiguration", "WriteTracked", "", nil},
	{claimsMSG + "device_publish.go", "WriteTracked", "WriteToDevice", "", nil},
	// Command enqueue, including the rule client and the shared batch writer.
	{claimsCD + "graphql/mutations.go", "SchemaResolver.CreateCommand", "CreateCommand", "", nil},
	{claimsCD + "model/api.go", "Api.CreateCommand", "write Command", "admitEnqueue", nil},
	{claimsEP + "internal/react/dispatcher.go", "Dispatcher.dispatchAction", "commands.Send", "", nil},
	{claimsEP + "main.go", "wireReactDispatcher", "NewCommandClient", "", nil},
	{claimsEP + "processor/react_command_client.go", "commandClient.create", "Query:createCommandMutation", "", nil},
	{claimsCD + "model/api_batch.go", "Api.CreateCommandBatch", "decideCommandBatch", "", nil},
	{claimsCD + "model/api_batch_retry.go", "Api.RetryCommandBatch", "decideRetry", "", nil},
	{claimsCD + "model/api_batch_retry.go", "Api.decideRetry", "decideCommandBatch", "", nil},
	{claimsCD + "model/api_campaign.go", "Api.dispatchCampaignBatch", "decideCommandBatch", "", nil},
	{claimsCD + "model/api_batch.go", "Api.decideCommandBatch", "insertBatchCommands", "admitEnqueue", nil},
	{claimsCD + "model/api_batch.go", "insertBatchCommands", "write Command", "", nil},
	{claimsCD + "model/agent_execution.go", "Api.executeCommandProposalAttempt", "insertProposalCommandTx", "", nil},
	// The one caller admits the enqueue in the same transaction.
	{claimsCD + "model/agent_execution.go", "Api.insertProposalCommandTx", "write Command", "admitEnqueue", nil},
	// Counted broker publish: sweep, nudge, and re-enable all converge here.
	{claimsCD + "main.go", "createNatsComponents", "NewWriter:DeviceCommands", "", nil},
	{claimsDM + "main.go", "createNatsComponents", "NewWriter:DeviceDesired", "", nil},
	{claimsOTA + "main.go", "createNatsComponents", "NewWriter:DeviceDesired", "", nil},
	{claimsLW + "main.go", "newCommandReader", "NewReader:DeviceCommands", "", nil},
	{claimsSP + "main.go", "newCommandReader", "NewReader:DeviceCommands", "", nil},
	{claimsOC + "main.go", "buildLpwan", "NewReader:DeviceCommands", "", nil},
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverPendingCommands", "deliverTenantBatch", "", nil},
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.DrainDevice", "deliverTenantBatch", "", nil},
	{claimsCD + "processor/DisabledGate.go", "CommandDeliveryProcessor.ResumeDevice", "deliverTenantBatch", "", nil},
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverTenantBatch", "deliverCommand", "", nil},
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverCommand", "EnterShadowSend", "", nil},
	{claimsCD + "processor/broker_handoff.go", "CommandDeliveryProcessor.deliverReservedCommand", "PrepareDeviceSend", "Reserve", nil},
	{claimsCD + "processor/broker_handoff.go", "CommandDeliveryProcessor.deliverReservedCommand", "reservation.Send", "PrepareDeviceSend", nil},
	{claimsDL + "reservations.go", "ReservationClient.Reserve", "ReserveDispatch", "", nil},
	{claimsDL + "reservations.go", "ReservedDispatch.Send", "BeginSend", "", nil},
	{claimsDL + "reservations.go", "ReservedDispatch.Send", "grant.Consume", "BeginSend", nil},
	{claimsCD + "model/api_pull_handoff.go", "PullHandoffClient.sendPull", "once.Consume", "BeginSend", nil},
	{claimsLW + "downlink/reservations.go", "Dispatcher.dispatchReserved", "grant.Consume", "BeginSend", nil},
	{claimsLW + "downlink/reservations.go", "Dispatcher.dispatchReserved", "wire.exchange", "", nil},
	{claimsLW + "downlink/reservations.go", "coapDatagrams.exchange", "conn.Do", "", nil},
	{claimsOC + "lpwan/reservation.go", "Adapter.enqueueReserved", "once.Consume", "BeginSend", nil},
	{claimsSP + "host/commands.go", "Client.putOnWire", "permit.Consume", "", nil},
	{claimsSP + "downlink/handoff.go", "sparkplugPermit.Consume", "SendOnce.Consume", "", nil},
	// Only MQTT qualifies. Adapter sites are refused at reserve AND begin,
	// including reservations surviving from a more permissive build.
	{claimsCD + "model/dispatch_reserve.go", "DispatchStore.ReserveDispatch", "validSite", "", nil},
	{claimsCD + "model/dispatch_send.go", "DispatchStore.BeginSend", "validSite", "", nil},
	{claimsCD + "model/api_pull_handoff.go", "PullHandoffClient.sendPull", "BeginSend", "", nil},
	{claimsCD + "model/api_pull_handoff.go", "PullHandoffClient.sendPull", "w.Write", "", nil},
	{claimsLW + "downlink/reservations.go", "Dispatcher.dispatchReserved", "ReserveDispatch", "", nil},
	{claimsLW + "downlink/reservations.go", "Dispatcher.dispatchReserved", "BeginSend", "ReserveDispatch", nil},
	{claimsOC + "lpwan/reservation.go", "Adapter.enqueueReserved", "ReserveDispatch", "", nil},
	{claimsOC + "lpwan/reservation.go", "Adapter.enqueueReserved", "BeginSend", "", nil},
	{claimsSP + "downlink/handoff.go", "Dispatcher.reserveHandoff", "ReserveDispatch", "", nil},
	{claimsSP + "downlink/handoff.go", "Dispatcher.beginHandoff", "BeginSend", "", nil},
	{claimsSP + "downlink/handoff.go", "Dispatcher.claimLive", "claimer.ClaimDispatch", "", nil},
	{claimsSP + "downlink/handoff.go", "Dispatcher.claimWake", "claimer.Claim", "", nil},
	{claimsSP + "host/commands.go", "Client.putOnWire", "sendCommand", "", &claimsException{2, "Legacy confirmation and single-use reservation publication."}},
	// The independent MQTT 5 session queue also sends on PUBACK.
	{claimsES + "mqtt5frontend/downlink.go", "conn.deliver", "sendDownlink", "", nil},
	{claimsES + "mqtt5frontend/downlink.go", "conn.onDownlinkAck", "sendDownlink", "", nil},
	{claimsES + "mqtt5frontend/downlink.go", "conn.sendDownlink", "bw.Write", "", &claimsException{2, "Prefix and payload are one policy-checked packet."}},
	{claimsES + "mqtt5frontend/downlink.go", "conn.sendDownlink", "mayDownlink", "", nil},
	// The remaining per-device writers are responses and reports flowing upstream.
	{claimsES + "processor/store_forwarder.go", "StoreForwarder.forward", "WriteToDevice", "", &claimsException{1, "Forwards reports and responses from the MQTT store."}},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.publishResponse", "WriteToDevice", "", &claimsException{1, "Returns a device result."}},
	{claimsDL + "wire.go", "PublishResponseContext", "WriteToDevice", "", &claimsException{1, "Returns a device result."}},
	// Broker publish and HTTP pull/re-pull.
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverCommand", "WriteTracked", "CheckDispatchHandoff", nil},
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverCommand", "MarkSent", "EnterShadowSend", nil},
	{claimsCD + "model/api.go", "Api.MarkSent", "applyDispatch", "", nil},
	// pullCommands appends only what its claim callback won; each caller supplies a callback that
	// reaches the claim (PullCommands: claimForPull -> applyDispatch; the HTTP handoff: ReserveDispatch).
	{claimsCD + "model/api_pull.go", "Api.pullCommands", "append PulledCommand", "claim", nil},
	{claimsCD + "model/api_pull.go", "Api.PullCommands", "claimForPull", "", nil},
	{claimsCD + "model/api_pull_handoff.go", "Api.serveReservedPull", "ReserveDispatch", "", nil},
	// sendPull only serializes commands the handoff callback already won and reserved; it builds the
	// wire body, and the send itself is the begin-checked right (checkBegin). Not an actuation.
	// The scanner matches three appends here, including the reservation bookkeeping.
	{claimsCD + "model/api_pull_handoff.go", "PullHandoffClient.sendPull", "append PulledCommand", "",
		&claimsException{3, "Serializes commands already won through ReserveDispatch; the send runs only under the begin-checked authorization."}},
	{claimsCD + "model/api_pull.go", "Api.claimForPull", "applyDispatch", "", nil},
	{claimsCD + "graphql/mutations_pull.go", "SchemaResolver.PullCommands", "PullCommands", "", nil},
	{claimsES + "commandpull/backend.go", "Backend.Pull", "Query:pullMutation", "", nil},
	{claimsES + "processor/http_command_pull.go", "HttpEventSource.handleCommandPoll", "toWire", "Backend.Pull", nil},
	// A nonce confirmation (live) or mark-sent claim (wake) runs the same
	// dispatch admission transaction before the adapter can proceed.
	{claimsCD + "graphql/mutations.go", "SchemaResolver.ConfirmCommandDispatch", "ConfirmDispatch", "", nil},
	{claimsCD + "model/api.go", "Api.ConfirmDispatch", "rotateDispatch", "", nil},
	{claimsCD + "model/api.go", "Api.rotateDispatch", "applyDispatch", "", nil},
	{claimsCD + "graphql/mutations.go", "SchemaResolver.MarkCommandSent", "MarkSentByToken", "", nil},
	{claimsCD + "model/api.go", "Api.MarkSentByToken", "applyDispatch", "", nil},
	{claimsCD + "model/control_dispatch.go", "Api.applyDispatch", "dispatchAdmission", "", nil},
	{claimsCD + "model/control_dispatch.go", "Api.applyDispatch", "claim.Updates", "dispatchAdmission", nil},
	// applyDispatch reaches claimRow only when no activation check or route fence applies, so there is
	// no admission to require. Its second attempt must hold the row and have decided it again.
	{claimsCD + "model/control_dispatch.go", "Api.claimRow", "claim.Updates", "lockClaim", nil},
	{claimsCD + "model/control_dispatch.go", "Api.CheckDispatchHandoff", "dispatchAdmission", "", nil},
	// The reservation wins the nonce through applyDispatch, which runs the claim's lock and observation
	// and the dispatch admission in one transaction with the update; an unverified activation defers it.
	{claimsCD + "model/dispatch_reserve.go", "DispatchStore.ReserveDispatch", "applyDispatch", "", nil},
	// Begin re-runs the dispatch admission in the transaction that moves the attempt to in-flight, and
	// refuses unless it matches the admission the reservation recorded.
	{claimsCD + "model/dispatch_send.go", "DispatchStore.checkBegin", "dispatchAdmission", "", nil},
	{claimsDL + "claimer.go", "Claimer.ClaimDispatch", "Query:ConfirmDispatchMutation", "", nil},
	{claimsDL + "confirm.go", "ConfirmOnce", "c.ClaimDispatch", "", nil},
	{claimsDL + "confirm.go", "ConfirmedDispatch.Send", "send", "used.CompareAndSwap", nil},
	{claimsDL + "claimer.go", "Claimer.Claim", "Query:ClaimMutation", "", nil},
	{claimsLW + "main.go", "buildPresenceLayer", "NewCommandClaimer", "", nil},
	{claimsSP + "main.go", "buildDispatcher", "NewClaimer", "", nil},
	{claimsOC + "main.go", "buildLpwan", "NewClaimer", "", nil},
	{claimsLW + "downlink/claimer.go", "CommandClaimer.ClaimDispatch", "Query:confirmDispatchMutation", "", nil},
	{claimsLW + "downlink/claimer.go", "CommandClaimer.Claim", "Query:claimMutation", "", nil},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.claimLive", "claimer.ClaimDispatch", "", nil},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.claim", "claimer.Claim", "", nil},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.dispatch", "executeAndReport", "claimLive", nil},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.drain", "executeAndReport", "claim", nil},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.executeAndReport", "exec.Execute", "", nil},
	// In a fence-capable build the live claim covers one NON datagram.
	// Wake and every later exchange rotate the nonce through CD again.
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.dispatch", "sendFenced", "", nil},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.drain", "sendFenced", "claim", nil},
	{claimsLW + "downlink/route_fence.go", "Dispatcher.confirmOperation", "claimer.ClaimDispatch", "", nil},
	{claimsLW + "downlink/route_fence.go", "Dispatcher.sendFenced", "transport.WriteMessage", "confirmOperation", nil},
	// Ops.Execute is the legacy exchange, reached only through executeAndReport after the claim
	// above. The reservation path sends through the CD-granted Consume callback in
	// downlink/reservations.go, never through these three calls.
	// A read is a command too: GET carries lwm2m.read and lwm2m.readDeviceInfo to the device.
	{claimsLW + "downlink/ops.go", "Ops.Execute", "conn.Get", "", nil},
	{claimsLW + "downlink/ops.go", "Ops.Execute", "conn.Put", "", nil},
	{claimsLW + "downlink/ops.go", "Ops.Execute", "conn.Post", "", nil},
	{claimsSP + "downlink/dispatcher.go", "Dispatcher.live", "send", "claimLive", nil},
	{claimsSP + "downlink/dispatcher.go", "Dispatcher.drain", "send", "claimWake", nil},
	{claimsSP + "downlink/dispatcher.go", "Dispatcher.send", "PublishMetric", "", nil},
	{claimsSP + "downlink/dispatcher.go", "Dispatcher.send", "PublishRebirth", "", nil},
	{claimsSP + "host/commands.go", "Client.PublishMetric", "putOnWire", "", nil},
	{claimsSP + "host/commands.go", "Client.PublishRebirth", "putOnWire", "", nil},
	{claimsSP + "host/commands.go", "Client.sendCommand", "publishCommand", "", nil},
	{claimsSP + "host/host.go", "writeCommand", "Publish:commandQoS", "", nil},
	// CD admits legacy claims only for SHADOW. Wake rotates its mark through
	// the live confirmation in an enforcing build. Both paths consume once.
	{claimsSP + "downlink/handoff.go", "shadowPermit.Consume", "send", "stillLocated", nil},
	// A wired reservation client signs the Send envelope for BeginSend, then
	// publishes only inside the SendOnce.Consume callback.
	{claimsSP + "downlink/handoff.go", "Dispatcher.beginHandoff", "send", "", nil},
	{claimsSP + "downlink/handoff.go", "sparkplugPermit.Consume", "send", "", nil},
	{claimsSP + "host/host.go", "Client.publishRebirth", "publishCommand", "",
		&claimsException{1, "Automatic Sparkplug session repair requests a fresh BIRTH declaration using Node Control/Rebirth."}},
	{claimsOC + "lpwan/adapter.go", "Adapter.handle", "Enqueue", "claimer.ClaimDispatch", nil},
	{claimsOC + "lpwan/adapter.go", "Adapter.handle", "confirmed.Send", "cmddownlink.ConfirmOnce", nil},
	{claimsOC + "lpwan/adapter.go", "Adapter.handle", "request.send", "confirmed.Send", nil},
	{claimsOC + "lpwan/tts.go", "Router.Enqueue", "Enqueue", "", nil},
	// The fenced adapter sends the prepared request directly. The off build
	// uses Enqueue after its claim. Draft reservations send only in Consume.
	{claimsOC + "lpwan/chirpstack.go", "ChirpStack.Enqueue", "request.send", "", nil},
	{claimsOC + "lpwan/tts.go", "TTS.Enqueue", "request.send", "", nil},
	{claimsOC + "lpwan/webhook.go", "Webhook.Enqueue", "request.send", "", nil},
	{claimsOC + "lpwan/reservation.go", "Adapter.enqueueReserved", "request.send", "", nil},
	{claimsOC + "lpwan/enqueue.go", "preparedEnqueue.send", "client.Do", "", nil},
	{claimsOTA + "model/api_updates.go", "Api.publishAssignment", "api.publish", "admitUpdate", nil},
	{claimsOTA + "model/api_updates.go", "Api.publishCancel", "api.publish", "", &claimsException{1, "Cancellation must remain available during a fence."}},
	{claimsOTA + "model/api_updates.go", "Api.publish", "PublishDesired", "", nil},
	{claimsOTA + "model/api_updates.go", "Api.PublishGrant", "PublishDesired", "admitUpdate", nil},
	{claimsOTA + "model/api_updates.go", "Api.publishCurrentAssignment", "publishAssignment", "", nil},
	{claimsOTA + "model/api_updates.go", "Api.publishSyncAnswer", "publishAssignment", "", nil},
	{claimsOTA + "processor/reports_consumer.go", "ReportsConsumer.grant", "GrantDownload", "", nil},
	{claimsOTA + "processor/reports_consumer.go", "ReportsConsumer.grant", "PublishGrant", "GrantDownload", nil},
	{claimsOTA + "download/download.go", "Handler.resolveDownload", "ResolveDownload", "", nil},
	// TODO(OTA assignment): wire firmware claim admission in v2.1.
	{claimsOTA + "model/api_updates.go", "Api.assignInTx", "write UpdateAssignment", "",
		&claimsException{1, "OTA assignment is deferred to v2.1. Both assignment paths call admitUpdate, whose reader exists only in activation fixtures."}},
	{claimsOTA + "model/api_updates.go", "Api.AssignArtifact", "assignInTx", "admitUpdate", nil},
	{claimsOTA + "model/api_rollouts.go", "Api.dispatchOne", "assignInTx", "admitUpdate", nil},
	{claimsOTA + "model/api_ota_assignment_receipts.go", "Api.assignOTAInTx", "assignInTx", "admitUpdate", nil},
	{claimsLW + "observe/manager.go", "Manager.observeOne", "conn.DoObserve", "",
		&claimsException{1, "Telemetry subscription the platform opens itself. It carries no operator command and changes nothing on the device."}},
	// The edge agent redelivers commands from its own durable inbox, where no cloud fence reaches.
	// Reviewed exemption: no cloud service publishes on a gateway's command subject, so the inbox
	// stays empty. The GatewayDeviceSubject entries hold that premise. Routing commands to devices
	// behind a gateway has to add a route exclusion for the inbox first.
	{claimsED + "agent/commands.go", "Agent.deliverCommand", "adapter.Deliver", "", &claimsException{1, "Gateway command routing is not available in the cloud yet."}},
	{claimsED + "agent/commands.go", "mqttChildAdapter.Deliver", "client.Publish", "", &claimsException{1, "Gateway command routing is not available in the cloud yet."}},
	{claimsED + "agent/commands.go", "Agent.sealedPublish", "js.PublishMsg", "", &claimsException{1, "Stores a message in the agent's own inbox or answer stream."}},
	{claimsED + "agent/commands.go", "Agent.emitReplay", "js.PublishMsg", "", &claimsException{1, "Repeats a stored device answer to the cloud."}},
	{claimsED + "agent/uplink.go", "Uplink.Begin", "c.Publish", "", &claimsException{1, "Forwards events and answers from the agent to the cloud."}},
	{claimsED + "agent/uplink.go", "Uplink.childTopic", "GatewayDeviceSubject", "", &claimsException{1, "Builds the agent's own uplink topics."}},
	{claimsMSG + "messaging.go", "GatewayEventsSubject", "GatewayDeviceSubject", "", &claimsException{1, "Builds the events subject, which flows to the cloud."}},
	{claimsMSG + "messaging.go", "GatewayLeafWildcard", "GatewayDeviceSubject", "", &claimsException{1, "Builds a wildcard for grants and subscriptions. Nothing can publish on it."}},
	{claimsOTA + "processor/desired_writer.go", "DesiredWriter.PublishDesired", "WriteToDevice", "",
		&claimsException{1, "OTA desired publication carries assignment, grant and cancel frames for the v2.1 firmware path."}},
}

// claimsPassed names the calls that must be given the caller's admission check, as admit.
// The shared configuration mint can only run the check it is given.
var claimsPassed = map[string]bool{
	"reconcileDeviceConfigurationOnTx": true,
	"reconcileDeclaredConfiguration":   true,
}

// This is a source guard over the production Go effect APIs and their current
// forwarding shapes. Before checks source order within one function/closure.
// It does not prove runtime dominance, policy outcomes or atomic wire handoff.
func TestEveryActuationPathConsultsControlClaims(t *testing.T) {
	type site struct{ file, caller, effect string }
	expected := make(map[site]claimsPath)
	watched := make(map[string]map[string]bool)
	for _, path := range claimsPaths {
		key := site{path.file, path.caller, path.effect}
		if _, exists := expected[key]; exists {
			t.Fatalf("duplicate reviewed actuation site: %+v", path)
		}
		if exception := path.exception; exception != nil && (exception.count < 1 || exception.reason == "") {
			t.Fatalf("backend/%s: exception for %s in %s needs a positive count and a reason", path.file, path.effect, path.caller)
		}
		expected[key] = path
		domain := claimsDomain(path.file)
		if watched[domain] == nil {
			watched[domain] = make(map[string]bool)
		}
		watched[domain][path.effect] = true
	}
	seen := make(map[site][]token.Position)
	// Command wire rows still to add, named by their entry calls in this scan.
	pendingRows := map[string]string{
		"conn.deliver":                      "MQTT 5 immediate write under the current lease",
		"conn.onDownlinkAck":                "MQTT 5 dequeue rechecks the reusable lease",
		"HttpEventSource.handleCommandPoll": "HTTP pull and bounded reclaim issue separate attempts",
		"PullHandoffClient.sendPull":        "HTTP reserved response consumes one grant",
		"Dispatcher.live":                   "Sparkplug live confirmation and BIRTH pin",
		"Dispatcher.claimWake":              "Sparkplug wake claims only after a fresh BIRTH",
		"Client.publishRebirth":             "Sparkplug automatic repair refuses NCMD during a fence",
		"Api.publishAssignment":             "OTA assignment checks the current incarnation",
		"Api.publishSyncAnswer":             "OTA resync may republish the current assignment",
		"Api.PublishGrant":                  "OTA download grant retry is independent of assignment",
		"Api.publishCancel":                 "OTA cancel remains available during a fence",
		"Adapter.enqueueReserved":           "LoRaWAN dormant reservation uses one prepared HTTP request",
		"Dispatcher.dispatchReserved":       "LwM2M dormant reservation pins the connection",
	}
	type matchedPath struct {
		path     claimsPath
		position token.Position
		admitted bool
	}
	var matched []matchedPath
	admittedAt := make(map[site]bool)
	otaReaderWired := false
	fset := token.NewFileSet()
	root := filepath.Join("..", "..", "..")
	var files, examined int
	coap := claimsCoAPDomains(t, root)
	seenEdge, seenCoAP := false, false
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" || entry.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		file := filepath.ToSlash(rel)
		domain := claimsDomain(file)
		targets := watched[domain]
		// A new service is precisely where an unclassified sender can hide.
		// Watch transport and claim APIs across domains, including new ones.
		if targets == nil && !strings.HasPrefix(file, "services/") && !strings.HasPrefix(file, "core/") && !strings.HasPrefix(file, "edge/") {
			return nil
		}
		body, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		src, err := parser.ParseFile(fset, "backend/"+file, body, 0)
		if err != nil {
			return err
		}
		if domain == claimsOTA && !otaReaderWired {
			otaReaderWired = claimsOTAReaderWired(src)
		}
		files++
		for _, decl := range src.Decls {
			caller := "<package>"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				caller = fn.Name.Name
				if fn.Recv != nil {
					receiver := ast.Unparen(fn.Recv.List[0].Type)
					if ptr, ok := receiver.(*ast.StarExpr); ok {
						receiver = ptr.X
					}
					if id, ok := receiver.(*ast.Ident); ok {
						caller = id.Name + "." + caller
					}
				}
			}
			calls := claimsCalls(decl)
			for _, call := range calls {
				effect := claimsWireSend(call, coap[domain], strings.HasPrefix(file, "edge/"))
				if effect == "" {
					effect = claimsEffect(call, targets)
				} else {
					seenCoAP = seenCoAP || coap[domain]
					seenEdge = seenEdge || strings.HasPrefix(file, "edge/")
				}
				if effect == "" {
					continue
				}
				examined++
				position := fset.Position(call.Pos())
				key := site{file, caller, effect}
				path, ok := expected[key]
				if !ok {
					t.Errorf("%s: unreviewed actuation call %s in %s (new command entry points need a conformance row)", position, effect, caller)
					continue
				}
				if pending := pendingRows[caller]; pending != "" {
					t.Logf("%s: pending command wire row: %s", position, pending)
					delete(pendingRows, caller)
				}
				seen[key] = append(seen[key], position)
				if len(seen[key]) > 1 && path.exception == nil {
					t.Errorf("%s: additional actuation call %s in %s needs its own review", position, effect, caller)
				}
				if claimsPassed[effect] && !slices.ContainsFunc(call.Args, func(e ast.Expr) bool { return claimsName(e) == "admit" }) {
					t.Errorf("%s: %s reaches %s without passing admit", position, caller, effect)
				}
				gate := path.before
				switch path.effect {
				case "insertProposalCommandTx":
					gate = "admitEnqueue"
				}
				admitted := claimsBefore(calls, call, gate)
				admittedAt[key] = admitted
				matched = append(matched, matchedPath{path, position, admitted})
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for caller := range pendingRows {
		t.Errorf("pending command wire row %s matched no entry point", caller)
	}
	t.Logf("examined %d actuation calls in %d production Go files", examined, files)
	if examined == 0 || !seenCoAP || !seenEdge {
		t.Errorf("the scan missed a whole area: %d calls, CoAP %t, edge %t", examined, seenCoAP, seenEdge)
	}
	for _, path := range claimsPaths {
		positions := seen[site{path.file, path.caller, path.effect}]
		if exception := path.exception; exception != nil {
			if err := claimsExceptionCountError(exception.count, positions); err != nil {
				t.Errorf("backend/%s: exception for %s in %s %v", path.file, path.effect, path.caller, err)
			}
		} else if len(positions) == 0 {
			t.Errorf("backend/%s: required actuation call %s in %s matched no calls", path.file, path.effect, path.caller)
		}
	}
	for _, m := range matched {
		path := m.path
		admitted := m.admitted
		switch {
		case path.caller == "Api.insertProposalCommandTx":
			admitted = admitted || admittedAt[site{path.file, "Api.executeCommandProposalAttempt", "insertProposalCommandTx"}]
		case path.caller == "Api.assignInTx" || path.caller == "DesiredWriter.PublishDesired":
			admitted = otaReaderWired
		}
		if exception := path.exception; exception != nil {
			if admitted {
				t.Errorf("%s: stale exception for %s now that it passes admission: %s", m.position, path.caller, exception.reason)
			} else {
				t.Logf("%s: exception for %s: %s", m.position, path.caller, exception.reason)
			}
		} else if path.before != "" && !admitted {
			t.Errorf("%s: %s reaches %s without first calling %s", m.position, path.caller, path.effect, path.before)
		}
	}
}

func claimsExceptionCountError(want int, positions []token.Position) error {
	if len(positions) == want {
		return nil
	}
	return fmt.Errorf("matched %d calls, want %d (call sites: %v)", len(positions), want, positions)
}

func claimsOTAReaderWired(file *ast.File) bool {
	for node := range ast.Preorder(file) {
		switch n := node.(type) {
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "updateControl" {
					return true
				}
			}
		case *ast.KeyValueExpr:
			if claimsName(n.Key) == "updateControl" {
				return true
			}
		}
	}
	return false
}

func claimsDomain(file string) string {
	parts := strings.SplitN(file, "/", 3)
	if len(parts) < 3 {
		return ""
	}
	return parts[0] + "/" + parts[1] + "/"
}

type claimsCall struct {
	*ast.CallExpr
	closure *ast.FuncLit
	checked bool
}

func claimsCalls(decl ast.Decl) []claimsCall {
	var calls []claimsCall
	ast.PreorderStack(decl, nil, func(node ast.Node, stack []ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		entry := claimsCall{CallExpr: call, checked: true}
		switch stack[len(stack)-1].(type) {
		case *ast.GoStmt, *ast.DeferStmt, *ast.ExprStmt:
			entry.checked = false
		}
		if assign, ok := stack[len(stack)-1].(*ast.AssignStmt); ok {
			entry.checked = false
			for _, lhs := range assign.Lhs {
				id, blank := lhs.(*ast.Ident)
				entry.checked = entry.checked || !blank || id.Name != "_"
			}
		}
		for i := len(stack) - 1; i >= 0; i-- {
			if closure, ok := stack[i].(*ast.FuncLit); ok {
				entry.closure = closure
				break
			}
		}
		calls = append(calls, entry)
		return true
	})
	return calls
}

func claimsName(expr ast.Expr) string {
	switch expr := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return expr.Name
	case *ast.SelectorExpr:
		return expr.Sel.Name
	}
	return ""
}

func claimsQualifiedName(call claimsCall) string {
	if sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
		return claimsName(sel.X) + "." + sel.Sel.Name
	}
	return ""
}

func claimsBefore(calls []claimsCall, effect claimsCall, gate string) bool {
	if gate == "" {
		return false
	}
	for _, call := range calls {
		// The guarded POST must be inside the synchronous Send callback.
		if gate == "confirmed.Send" {
			if call.checked && claimsQualifiedName(call) == gate && len(call.Args) == 2 && call.Args[1] == effect.closure {
				return true
			}
			continue
		}
		if call.End() <= effect.Pos() && call.closure == effect.closure && call.checked &&
			(gate == claimsName(call.Fun) || gate == claimsQualifiedName(call)) {
			return true
		}
	}
	return false
}

var claimsTables = map[string]string{
	"Command": "commands", "EntityAttribute": "entity_attributes",
	"AttributeGeneration": "entity_attribute_generations", "UpdateAssignment": "update_assignments",
	"DeviceConfigurationRevision": "device_configuration_revisions",
}

var claimsSQLWrite = regexp.MustCompile(`(?i)\b(insert\s+into|update|delete\s+from)\s+(?:[\w"-]+\.)?"?(commands|entity_attributes|entity_attribute_generations|update_assignments|device_configuration_revisions)"?\b`)

// claimsCoAPDomains names the services that use the CoAP library in any file. A connection can be
// passed to a file that does not import it, so the whole service is watched.
func claimsCoAPDomains(t *testing.T, root string) map[string]bool {
	t.Helper()
	domains := make(map[string]bool)
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return err
		}
		src, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		for _, spec := range src.Imports {
			if strings.Contains(spec.Path.Value, "/go-coap/") {
				domains[claimsDomain(filepath.ToSlash(rel))] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return domains
}

// claimsWireSend recognises a direct send on a device connection by its method, whatever the
// receiver is called: every CoAP exchange in a service that speaks CoAP, and every publish or
// child delivery in the edge tree.
func claimsWireSend(call claimsCall, coap, edge bool) string {
	qualified := claimsQualifiedName(call)
	if qualified == "" {
		return ""
	}
	_, method, _ := strings.Cut(qualified, ".")
	if coap {
		switch method {
		case "Get", "Put", "Post", "Delete", "Do", "Observe", "DoObserve", "WriteMessage":
			switch qualified {
			case "slices.Delete", "once.Do", "stopOnce.Do":
				return ""
			}
			return qualified
		}
	}
	if edge {
		switch method {
		case "Publish", "PublishMsg", "PublishRequest", "PublishAsync", "PublishMsgAsync", "Request", "RequestMsg", "Respond", "RespondMsg", "Deliver":
			return qualified
		}
	}
	return ""
}

func claimsEffect(call claimsCall, watched map[string]bool) string {
	name := claimsName(call.Fun)
	if qualified := claimsQualifiedName(call); watched[qualified] {
		return qualified
	}
	switch name {
	case "WriteToDevice", "WriteTracked", "PrepareDeviceSend", "ReserveDispatch", "BeginSend", "MarkSent", "MarkSentByToken", "ConfirmDispatch", "PullCommands", "PublishDesiredConfiguration", "PublishDesired", "PublishMetric", "PublishRebirth", "sendDownlink", "GatewayDeviceSubject":
		return name
	case "NewReader", "NewWriter":
		if len(call.Args) > 0 {
			switch subject := claimsName(call.Args[0]); subject {
			case "DeviceCommands", "DeviceDesired", "SubjectDeviceCommands", "SubjectDeviceDesired", "SegmentCommands":
				return name + ":" + subject
			}
		}
	}
	if watched[name] {
		return name
	}
	switch name {
	case "Query", "Publish":
		for _, arg := range call.Args {
			if target := name + ":" + claimsName(arg); watched[target] {
				return target
			}
		}
	case "append":
		if watched["append PulledCommand"] && claimsMentions(call.CallExpr, "PulledCommand", "") {
			return "append PulledCommand"
		}
	case "Create", "CreateInBatches", "Save", "FirstOrCreate", "Updates", "Update", "UpdateColumn", "UpdateColumns", "Delete":
		verb := "write "
		if name == "Delete" {
			verb = "delete "
		}
		for typ, table := range claimsTables {
			// Command and OTA records enter this inventory at insertion.
			if (typ == "Command" || typ == "UpdateAssignment" || typ == "DeviceConfigurationRevision") &&
				name != "Create" && name != "CreateInBatches" && name != "Save" && name != "FirstOrCreate" {
				continue
			}
			if target := verb + typ; watched[target] && claimsMentions(call.CallExpr, typ, table) {
				return target
			}
		}
	case "Exec", "Raw", "ExecContext", "QueryContext", "QueryRowContext":
		for _, arg := range call.Args {
			lit, ok := arg.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			sql, _ := strconv.Unquote(lit.Value)
			match := claimsSQLWrite.FindStringSubmatch(sql)
			if match == nil {
				continue
			}
			for typ, table := range claimsTables {
				if (typ == "Command" || typ == "UpdateAssignment") && !strings.HasPrefix(strings.ToLower(match[1]), "insert") {
					continue
				}
				if strings.EqualFold(table, match[2]) && (watched["write "+typ] || watched["delete "+typ]) {
					// SQL needs its own entry, even inside a reviewed GORM writer.
					return "SQL " + strings.ToLower(match[1]) + " " + table
				}
			}
		}
	}
	return ""
}

// Follow local declarations through variables and composite literals. Inspect
// the receiver as well as the arguments so Model/Table-scoped writes count.
func claimsMentions(node ast.Node, typ, table string) bool {
	seen := make(map[*ast.Object]bool)
	found := false
	var visit func(ast.Node) bool
	visit = func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			// A foreign key in a row initializer does not make that row
			// an instance of the referenced model.
			if n.Type != nil {
				ast.Inspect(n.Type, visit)
			}
			return false
		case *ast.Ident:
			found = found || n.Name == typ
			if !found && n.Obj != nil && !seen[n.Obj] {
				seen[n.Obj] = true
				if decl, ok := n.Obj.Decl.(ast.Node); ok {
					ast.Inspect(decl, visit)
				}
			}
		case *ast.BasicLit:
			if table != "" && n.Kind == token.STRING {
				value, _ := strconv.Unquote(n.Value)
				found = found || strings.Trim(value, `"`) == table || strings.HasSuffix(value, "."+table)
			}
		case *ast.FuncLit:
			return false
		}
		return !found
	}
	ast.Inspect(node, visit)
	return found
}

// Plant a sender in a service with no reviewed paths. Domain-local watches
// alone would silently skip all of these.
func TestUnknownCommandSendersNeedReview(t *testing.T) {
	src, err := parser.ParseFile(token.NewFileSet(), "newservice.go", `package newservice
	func deliver() {
		m.NewWriter(streams.DeviceCommands)
		m.NewReader(streams.DeviceDesired)
		w.WriteToDevice(ctx, token, msg)
		a.MarkSentByToken(ctx, token)
		a.ConfirmDispatch(ctx, token, nonce)
		a.PullCommands(ctx, device, limit)
		c.BeginSend(ctx, req)
		c.sendDownlink(packet)
	}`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range claimsCalls(src.Decls[0]) {
		if claimsEffect(call, nil) == "" {
			t.Errorf("unclassified command sender %s escaped review", claimsName(call.Fun))
		}
	}
	wire, err := parser.ParseFile(token.NewFileSet(), "wire.go", `package wire
	func send() {
		conn.Get(ctx, path)
		s.device.Put(ctx, path, media, body)
		peer.Post(ctx, path, media, body)
		peer.Delete(ctx, path)
		peer.Do(req)
		peer.Observe(ctx, path, handler)
		peer.WriteMessage(msg)
	}`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range claimsCalls(wire.Decls[0]) {
		if claimsWireSend(call, true, false) == "" {
			t.Errorf("unclassified CoAP send %s escaped review", claimsQualifiedName(call))
		}
	}
	edge, err := parser.ParseFile(token.NewFileSet(), "edge.go", `package edge
	func send() {
		local.Publish(topic, 1, false, body)
		nc.PublishMsg(msg)
		nc.Request(subject, body, wait)
		adapter.Deliver(ctx, child, body)
	}`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range claimsCalls(edge.Decls[0]) {
		if claimsWireSend(call, false, true) == "" {
			t.Errorf("unclassified edge send %s escaped review", claimsQualifiedName(call))
		}
	}
}

// A new handoff site needs a decision even before anyone wires its sender.
func TestCommandHandoffSiteInventory(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "core", "handoff")
	want := []string{"SiteHTTPPull", "SiteLPWAN", "SiteLwM2MLive", "SiteLwM2MWake", "SiteMQTT", "SiteSparkplugLive", "SiteSparkplugWake"}
	var got []string
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range src.Decls {
			group, ok := decl.(*ast.GenDecl)
			if !ok || group.Tok != token.CONST {
				continue
			}
			site := false
			for _, spec := range group.Specs {
				values := spec.(*ast.ValueSpec)
				if values.Type != nil || len(values.Values) > 0 {
					site = claimsName(values.Type) == "Site"
				}
				for _, id := range values.Names {
					if site || strings.HasPrefix(id.Name, "Site") {
						got = append(got, id.Name)
					}
				}
			}
		}
	}
	slices.Sort(got)
	if !slices.Equal(want, got) {
		t.Fatalf("review reserve, begin and exclusion for each site: got %v, want %v", got, want)
	}
}
