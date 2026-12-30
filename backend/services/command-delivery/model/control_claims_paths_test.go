// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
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
	{claimsDM + "model/api_configuration.go", "Api.mintConfigurationRevision", "write DeviceConfigurationRevision", "", nil},
	{claimsDM + "model/api_configuration_restore.go", "Api.applyConfigurationDocument", "mintConfigurationRevision", "admit", nil},
	{claimsDM + "model/api_configuration.go", "Api.reconcileDeclaredConfiguration", "mintConfigurationRevision", "admit", nil},
	// Sync and repair can apply a changed profile declaration to stored SHARED values. Both admit
	// the changed keys: sync before it mints, repair inside reconcileDeclaredConfiguration.
	{claimsDM + "model/api_configuration_delivery.go", "Api.syncDeviceConfiguration", "mintConfigurationRevision", "admit", nil},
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
	{claimsDM + "model/api_configuration_delivery.go", "Api.syncDeviceConfiguration", "sendDesiredConfiguration", "", nil},
	{claimsDM + "model/api_configuration_delivery.go", "Api.sendDesiredConfiguration", "PublishDesiredConfiguration", "",
		&claimsException{2, "One dormant fast path and one verified SHADOW delivery under the owner lock."}},
	{claimsDM + "model/desired_publish.go", "Api.sendObligatedDesired", "PublishDesiredConfiguration", "requireShadowRoute", nil},
	{claimsDM + "model/gateway_reports.go", "Api.HandleGatewayReport", "GatewayDesiredSubject", "", &claimsException{1, "Only a sync challenge or an exact decoded report echo, never a configuration document."}},
	{claimsDM + "model/gateway_delivery.go", "desiredRoute.pin", "GatewayDesiredSubject", "", nil},
	{claimsDM + "main.go", "createNatsComponents", "NewWriter:GatewayDesired", "", nil},
	{claimsDM + "processor/desired_publisher.go", "DesiredConfigurationWriter.PublishDesiredConfiguration", "WriteGatewayDesiredTracked", "", nil},
	{claimsDM + "processor/desired_publisher.go", "DesiredConfigurationWriter.PublishDesiredConfiguration", "WriteTracked", "", nil},
	{claimsMSG + "device_publish.go", "WriteTracked", "WriteToDevice", "", nil},
	// Command enqueue, including the rule client and the shared batch writer.
	{claimsCD + "graphql/mutations.go", "SchemaResolver.CreateCommand", "CreateCommand", "", nil},
	{claimsCD + "graphql/mutations.go", "SchemaResolver.ReissueCommand", "ReissueCommand", "", nil},
	{claimsCD + "model/api_reissue.go", "Api.ReissueCommand", "CreateCommand", "", nil},
	{claimsCD + "model/bulk_command_receipts.go", "Api.sendBulkCommand", "CreateCommand", "", nil},
	{claimsCD + "model/unit_closure.go", "closeReplacedCommands", "write Command", "",
		&claimsException{1, "Terminalizes existing commands under the closed replacement gate."}},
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
	{claimsCD + "processor/broker_handoff.go", "CommandDeliveryProcessor.deliverReservedCommand", "EnterShadowSend", "", nil},
	{claimsCD + "processor/broker_handoff.go", "CommandDeliveryProcessor.deliverReservedCommand", "PrepareDeviceSend", "Reserve", nil},
	{claimsCD + "processor/broker_handoff.go", "CommandDeliveryProcessor.deliverReservedCommand", "reservation.Send", "PrepareDeviceSend", nil},
	{claimsDL + "reservations.go", "ReservationClient.Reserve", "ReserveDispatch", "", nil},
	{claimsDL + "reservations.go", "ReservedDispatch.Send", "BeginSend", "", nil},
	{claimsDL + "reservations.go", "ReservedDispatch.Send", "grant.Consume", "BeginSend", nil},
	{claimsCD + "model/api_pull_handoff.go", "PullHandoffClient.sendPull", "once.Consume", "BeginSend", nil},
	{claimsLW + "downlink/reservations.go", "Dispatcher.dispatchReserved", "grant.Consume", "BeginSend", nil},
	{claimsLW + "downlink/reservations.go", "Dispatcher.dispatchReserved", "wire.exchange", "", nil},
	{claimsOC + "lpwan/reservation.go", "Adapter.enqueueReserved", "once.Consume", "BeginSend", nil},
	{claimsSP + "host/commands.go", "Client.putOnWire", "permit.Consume", "", nil},
	{claimsSP + "host/commands.go", "repairPermit.Consume", "send", "used.Swap", nil},
	{claimsSP + "downlink/handoff.go", "sparkplugPermit.Consume", "SendOnce.Consume", "", nil},
	// Only MQTT qualifies. Adapter sites are refused at reserve AND begin,
	// including reservations surviving from a more permissive build.
	{claimsCD + "model/dispatch_reserve.go", "DispatchStore.reserveDispatch", "validSite", "", nil},
	{claimsCD + "model/dispatch_send.go", "DispatchStore.BeginSend", "validSite", "", nil},
	{claimsCD + "model/api_pull_handoff.go", "PullHandoffClient.sendPull", "BeginSend", "", nil},
	{claimsLW + "downlink/reservations.go", "Dispatcher.dispatchReserved", "ReserveDispatch", "", nil},
	{claimsLW + "downlink/reservations.go", "Dispatcher.dispatchReserved", "BeginSend", "ReserveDispatch", nil},
	{claimsOC + "lpwan/reservation.go", "Adapter.enqueueReserved", "ReserveDispatch", "", nil},
	{claimsOC + "lpwan/reservation.go", "Adapter.enqueueReserved", "BeginSend", "", nil},
	{claimsSP + "downlink/handoff.go", "Dispatcher.reserveHandoff", "ReserveDispatch", "", nil},
	{claimsSP + "downlink/handoff.go", "Dispatcher.beginHandoff", "BeginSend", "", nil},
	{claimsSP + "downlink/handoff.go", "Dispatcher.claimLive", "claimer.ClaimDispatch", "", nil},
	{claimsSP + "downlink/handoff.go", "Dispatcher.claimWake", "claimer.Claim", "", nil},
	{claimsSP + "host/commands.go", "Client.putOnWire", "sendCommand", "", &claimsException{2, "The off-build send follows the dispatcher claim. The guarded send consumes a one-shot SHADOW or reservation permit."}},
	// The independent MQTT 5 session queue also sends on PUBACK.
	{claimsES + "mqtt5frontend/downlink.go", "conn.deliver", "sendDownlink", "", nil},
	{claimsES + "mqtt5frontend/downlink.go", "conn.onDownlinkAck", "sendDownlink", "", nil},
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
	{claimsCD + "model/dispatch_reserve.go", "DispatchStore.reserveDispatch", "applyDispatch", "", nil},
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
	// SHADOW covers a whole exchange. Other confirmations cover one NON datagram.
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.dispatch", "sendFenced", "", nil},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.drain", "sendFenced", "claim", nil},
	{claimsLW + "downlink/route_fence.go", "Dispatcher.sendFenced", "transport.WriteMessage", "confirmed.Send", nil},
	{claimsLW + "downlink/route_fence.go", "Dispatcher.sendFenced", "executeAndReport", "confirmed.Send", nil},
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
	// Enforcing automatic repair takes one single-use permit through the guarded publish.
	{claimsSP + "host/host.go", "Client.publishRebirth", "PublishRebirth", "", nil},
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
	{claimsOTA + "model/api_updates.go", "Api.assignInTx", "write UpdateAssignment", "", nil},
	{claimsOTA + "model/api_updates.go", "Api.AssignArtifact", "assignInTx", "admitUpdate", nil},
	{claimsOTA + "model/api_rollouts.go", "Api.dispatchOne", "assignInTx", "admitUpdate", nil},
	// The receipt path admits in prepareOTAReceiptAssignment, which ends in admitUpdate so that the
	// lookup is made before the receipt takes its locks. TestClaimsV20OTAReceiptPreflightPostgres
	// holds that call; these rows hold that it comes before the write.
	{claimsOTA + "model/api_ota_assignment_receipts.go", "Api.assignOTAInTx", "assignInTx", "", nil},
	{claimsOTA + "model/api_ota_assignment_receipts.go", "Api.AssignWithOTAReceipt", "assignOTAInTx", "prepareOTAReceiptAssignment", nil},
	// The edge agent redelivers commands from its own durable inbox, where no cloud fence reaches.
	// Reviewed exemption: the inbox is filled only by claims made WithGatewayDispatch. Those take
	// the legacy MARK_COMMAND_SENT route, which an enforcing tenant has closed, and each records an
	// external grant, so a tenant that ever filled an inbox cannot start enforcing.
	{claimsED + "agent/commands.go", "Agent.deliverCommand", "adapter.Deliver", "", &claimsException{1, "Only commands claimed on a route that enforcement closes reach the inbox."}},
	{claimsED + "agent/commands.go", "mqttChildAdapter.Deliver", "client.Publish", "", &claimsException{1, "Only commands claimed on a route that enforcement closes reach the inbox."}},
	{claimsED + "agent/commands.go", "Agent.sealedPublish", "js.PublishMsg", "", &claimsException{1, "Stores a message in the agent's own inbox or answer stream."}},
	{claimsED + "agent/commands.go", "Agent.emitReplay", "js.PublishMsg", "", &claimsException{1, "Repeats a stored device answer to the cloud."}},
	{claimsED + "agent/uplink.go", "Uplink.Begin", "c.Publish", "", &claimsException{1, "Forwards events and answers from the agent to the cloud."}},
	{claimsED + "agent/uplink.go", "Uplink.reportStore", "client.Publish", "", &claimsException{1, "Sends the agent's report about itself to the cloud."}},
	{claimsED + "agent/uplink.go", "Uplink.childTopic", "GatewayDeviceSubject", "", &claimsException{1, "Builds the agent's own uplink topics."}},
	{claimsED + "agent/uplink.go", "Uplink.waitUntilDisconnected", "GatewayDesiredSubject", "", &claimsException{1, "Builds a subscription filter. It sends nothing."}},
	{claimsED + "agent/child_config.go", "configBridge.retry", "client.Publish", "", &claimsException{1, "Sends a child's configuration report to the cloud."}},
	{claimsED + "agent/child_config.go", "configBridge.desired", "nc.Publish", "", &claimsException{1, "Hands on, at once and under the live binding, a document device-management admitted. Nothing is stored or repeated."}},
	{claimsED + "agent/industrial.go", "Agent.captureReadings", "js.Publish", "", &claimsException{1, "Stores readings of equipment in the agent's own event spool, bound to that stream. It sends nothing to a device."}},
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverCommand", "sendThroughGateway", "CheckDispatchHandoff", nil},
	{claimsCD + "processor/gateway_commands.go", "CommandDeliveryProcessor.sendThroughGateway", "PublishGatewayCommand", "", nil},
	{claimsCD + "processor/gateway_commands.go", "CommandDeliveryProcessor.repeatGatewayCommand", "PublishGatewayCommand", "BrokerDispatchEnforced", nil},
	{claimsMSG + "gateway_command.go", "GatewayCommandPublisher.PublishGatewayCommand", "GatewayDeviceSubject", "", nil},
	{claimsMSG + "gateway_command.go", "GatewayCommandsWildcard", "GatewayDeviceSubject", "", &claimsException{1, "Builds a wildcard for grants. Nothing can publish on it."}},
	{claimsMSG + "gateway_command.go", "GatewayResponsesWildcard", "GatewayDeviceSubject", "", &claimsException{1, "Builds a wildcard for grants and subscriptions. Nothing can publish on it."}},
	{claimsMSG + "gateway_config.go", "GatewayReportsSubject", "GatewayDeviceSubject", "", &claimsException{1, "Builds the configuration report subject, which flows to the cloud."}},
	{claimsMSG + "gateway_config.go", "WriteGatewayDesiredTracked", "GatewayDesiredSubject", "", nil},
	{claimsMSG + "messaging.go", "ConcreteSubjectFor", "GatewayDesiredSubject", "", &claimsException{1, "Builds inventory samples and the tenant purge filter."}},
	{claimsMSG + "gateway_config.go", "GatewayDesiredSubject", "GatewayDeviceSubject", "", &claimsException{1, "Builds the desired subject. Each caller is reviewed here."}},
	{claimsMSG + "gateway_config.go", "GatewayDesiredWildcard", "GatewayDesiredSubject", "", &claimsException{1, "Builds a wildcard for grants. Nothing can publish on it."}},
	{claimsMSG + "gateway_config.go", "MatchesGatewayDesiredSubject", "GatewayDesiredSubject", "", &claimsException{1, "Compares a received subject on the agent's side. It sends nothing."}},
	{claimsMSG + "messaging.go", "GatewayEventsSubject", "GatewayDeviceSubject", "", &claimsException{1, "Builds the events subject, which flows to the cloud."}},
	{claimsMSG + "messaging.go", "GatewayLeafWildcard", "GatewayDeviceSubject", "", &claimsException{1, "Builds a wildcard for grants and subscriptions. Nothing can publish on it."}},
	{claimsOTA + "processor/desired_writer.go", "DesiredWriter.PublishDesired", "WriteTracked", "", nil},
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
	sources := make(map[string]*ast.File)
	callers := make(map[ast.Decl]string)
	seenEdge := false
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
		sources[file] = src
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
			callers[decl] = caller
			calls := claimsCalls(decl)
			for _, call := range calls {
				effect := claimsEdgeSend(call, strings.HasPrefix(file, "edge/"))
				if effect == "" {
					effect = claimsEffect(call, targets)
				} else {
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
				admitted := claimsBefore(calls, call, gate, strings.HasPrefix(path.file, claimsOTA))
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
	if examined == 0 || !seenEdge {
		t.Errorf("the scan missed a whole area: %d calls, edge %t", examined, seenEdge)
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
	checkClaimsSinks(t, root, fset, sources, callers)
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

// claimsEncloses reports whether code in outer runs before, or around, code in inner. A nil closure
// is the function body itself.
func claimsEncloses(outer, inner *ast.FuncLit) bool {
	return outer == nil || outer == inner ||
		(inner != nil && outer.Pos() <= inner.Pos() && inner.End() <= outer.End())
}

// enclosing admits a gate in the function body or in a closure around the effect's closure. Only
// update-management rows get it: OTA admits before its database transaction, whose callback holds the
// effect. Every other row, command-delivery's included, must have the gate inside the very closure
// that holds the effect, so a gate moved out of its transaction turns the scan red.
func claimsBefore(calls []claimsCall, effect claimsCall, gate string, enclosing bool) bool {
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
		scope := call.closure == effect.closure
		if enclosing {
			scope = claimsEncloses(call.closure, effect.closure)
		}
		if call.End() <= effect.Pos() && scope && call.checked &&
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

func claimsEdgeSend(call claimsCall, edge bool) string {
	if !edge {
		return ""
	}
	qualified := claimsQualifiedName(call)
	_, method, _ := strings.Cut(qualified, ".")
	switch method {
	case "Publish", "PublishMsg", "PublishRequest", "PublishAsync", "PublishMsgAsync", "Request", "RequestMsg", "Respond", "RespondMsg", "Deliver":
		return qualified
	}
	return ""
}

func claimsEffect(call claimsCall, watched map[string]bool) string {
	name := claimsName(call.Fun)
	if qualified := claimsQualifiedName(call); watched[qualified] {
		return qualified
	}
	switch name {
	case "WriteToDevice", "WriteTracked", "WriteGatewayDesiredTracked", "PrepareDeviceSend", "ReserveDispatch", "BeginSend", "MarkSent", "MarkSentByToken", "ConfirmDispatch", "PullCommands", "PublishDesiredConfiguration", "PublishDesired", "PublishMetric", "PublishRebirth", "sendDownlink", "GatewayDeviceSubject", "GatewayDesiredSubject":
		return name
	case "NewReader", "NewWriter":
		if len(call.Args) > 0 {
			switch subject := claimsName(call.Args[0]); subject {
			case "DeviceCommands", "DeviceDesired", "GatewayDesired", "SubjectDeviceCommands", "SubjectDeviceDesired", "SegmentCommands":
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
		m.NewWriter(streams.GatewayDesired)
		messaging.WriteGatewayDesiredTracked(ctx, w, gw, child, msg)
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
		if claimsEdgeSend(call, true) == "" {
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

const claimsMQTT5 = claimsES + "mqtt5frontend/"

type claimsSinkSite struct{ file, caller, sink string }

// The second count is the subset that must be inside a typed send permit's
// callback. The other sends use the reviewed legacy or protocol path.
var claimsSinks = map[claimsSinkSite][2]int{
	// A verified one-shot Begin permits this body. The poll frontend instead
	// encodes a page returned by the legacy pull claim.
	{claimsCD + "model/api_pull_handoff.go", "PullHandoffClient.sendPull", "http.Write"}:              {1, 1},
	{claimsES + "processor/http_command_pull.go", "HttpEventSource.handleCommandPoll", "json.Encode"}: {1, 0},
	// Ingest rejection bodies carry no commands.
	{claimsES + "processor/ingest_checks.go", "writeUnauthorized", "http.Write"}:   {1, 0},
	{claimsES + "processor/ingest_checks.go", "writeUnprocessable", "json.Encode"}: {1, 0},
	// Legacy CoAP commands include GET. Observe opens a telemetry subscription.
	{claimsLW + "downlink/ops.go", "Ops.Execute", "coap.Get"}:                               {1, 0},
	{claimsLW + "downlink/ops.go", "Ops.Execute", "coap.Put"}:                               {1, 0},
	{claimsLW + "downlink/ops.go", "Ops.Execute", "coap.Post"}:                              {1, 0},
	{claimsLW + "downlink/reservations.go", "coapDatagrams.exchange", "coap.Do"}:            {1, 0},
	{claimsLW + "downlink/reservations.go", "Dispatcher.dispatchReserved", "coap.exchange"}: {1, 1},
	// The first datagram uses the live or wake confirmation. Each later one
	// rotates that nonce before writing directly to the pinned session.
	{claimsLW + "downlink/route_fence.go", "Dispatcher.sendFenced", "coap.WriteMessage"}: {1, 0},
	{claimsLW + "downlink/deviceinfo.go", "ReadDeviceInfo", "coap.Get"}:                  {1, 0},
	// The certificate rig's own device: it posts its registration to the service.
	{claimsLW + "interop/certdevice/main.go", "post", "coap.Post"}:            {1, 0},
	{claimsLW + "observe/manager.go", "Manager.observeOne", "coap.DoObserve"}: {1, 0},
	// The LoRaWAN POST is shared by legacy confirmations, rotated confirmations
	// and the draft reservation. Only that last route uses SendOnce.
	{claimsOC + "lpwan/enqueue.go", "preparedEnqueue.send", "http.Do"}:           {1, 0},
	{claimsOC + "lpwan/reservation.go", "Adapter.enqueueReserved", "lpwan.send"}: {1, 1},
	{claimsOC + "lpwan/adapter.go", "Adapter.handle", "lpwan.send"}:              {1, 0},
	{claimsOC + "lpwan/chirpstack.go", "ChirpStack.Enqueue", "lpwan.send"}:       {1, 0},
	{claimsOC + "lpwan/tts.go", "TTS.Enqueue", "lpwan.send"}:                     {1, 0},
	{claimsOC + "lpwan/webhook.go", "Webhook.Enqueue", "lpwan.send"}:             {1, 0},
	{claimsOC + "publish/aws.go", "bodyCap.RoundTrip", "http.RoundTrip"}:         {1, 0},
	// MQTT 5 writes a prefix and body under one SHADOW lease. Other writes
	// are protocol control packets, including an unsupported CONNECT reply.
	{claimsMQTT5 + "downlink.go", "conn.sendDownlink", "bufio.Write"}:       {2, 0},
	{claimsMQTT5 + "downlink.go", "conn.sendDownlink", "mqtt5.flushLocked"}: {1, 0},
	{claimsMQTT5 + "conn.go", "conn.flushLocked", "bufio.Flush"}:            {1, 0},
	{claimsMQTT5 + "conn.go", "conn.connect", "net.Write"}:                  {1, 0},
	{claimsMQTT5 + "conn.go", "conn.writeLocked", "mqtt5.WriteTo"}:          {1, 0},
	{claimsMQTT5 + "conn.go", "conn.writeLocked", "mqtt5.flushLocked"}:      {1, 0},
	// The guarded branch uses CommandPermit for SHADOW or the draft reservation.
	// The direct call follows the legacy claim and is reachable only with enforcement off.
	{claimsSP + "host/commands.go", "Client.putOnWire", "sparkplug.sendCommand"}: {2, 1},
	{claimsSP + "host/host.go", "writeCommand", "mqtt.Publish"}:                  {1, 0},
	// Command and desired broker publications converge on these transports.
	{claimsMSG + "nats.go", "natsWriter.publishOne", "nats.PublishMsg"}:                              {1, 0},
	{claimsMSG + "command_publish.go", "natsWriter.PrepareDeviceSend", "nats.RequestMsgWithContext"}: {1, 0},
	// The broker callback travels from preparation to ReservedDispatch.Send;
	// it is invoked by the shared reservation inside a SendOnce callback.
	{claimsDL + "reservations.go", "ReservedDispatch.Send", "broker.publish"}: {1, 1},
	// Desired configuration has an off path and a SHADOW transaction. OTA
	// assignment/cancel and grant use the separate firmware writer.
	{claimsDM + "model/api_configuration_delivery.go", "Api.sendDesiredConfiguration", "desired.PublishDesiredConfiguration"}: {2, 0},
	// The obligated path publishes inside its handoff transaction after the pending attempt is committed.
	{claimsDM + "model/desired_publish.go", "Api.sendObligatedDesired", "desired.PublishDesiredConfiguration"}: {1, 0},
	{claimsOTA + "model/api_updates.go", "Api.publish", "desired.PublishDesired"}:                              {1, 0},
	{claimsOTA + "model/api_updates.go", "Api.PublishGrant", "desired.PublishDesired"}:                         {1, 0},
	// Host state and integration MQTT; edge ingress and replay.
	{claimsSP + "host/host.go", "Client.runLoop", "mqtt.Publish"}:                {1, 0},
	{claimsSP + "host/host.go", "Client.onConnected", "mqtt.Publish"}:            {1, 0},
	{claimsSP + "host/host.go", "Client.Stop", "mqtt.Publish"}:                   {1, 0},
	{claimsOC + "publish/mqtt.go", "Sender.sendMQTT", "mqtt.Publish"}:            {1, 0},
	{claimsED + "agent/commands.go", "mqttChildAdapter.Deliver", "mqtt.Publish"}: {1, 0},
	{claimsED + "agent/commands.go", "Agent.sealedPublish", "nats.PublishMsg"}:   {1, 0},
	{claimsED + "agent/commands.go", "Agent.emitReplay", "nats.PublishMsg"}:      {1, 0},
	{claimsED + "agent/uplink.go", "Uplink.Begin", "mqtt.Publish"}:               {1, 0},
	{claimsED + "agent/uplink.go", "Uplink.reportStore", "mqtt.Publish"}:         {1, 0},
	{claimsED + "agent/child_config.go", "configBridge.retry", "mqtt.Publish"}:   {1, 0},
	{claimsED + "agent/child_config.go", "configBridge.desired", "nats.Publish"}: {1, 0},
	{claimsED + "agent/industrial.go", "Agent.captureReadings", "nats.Publish"}:  {1, 0},
	// Broker control, uplink persistence, replay and qualification fixtures.
	{claimsMSG + "affinity.go", "affinity.answerCensus", "nats.Publish"}:              {1, 0},
	{claimsMSG + "affinity.go", "affinity.census", "nats.PublishRequest"}:             {1, 0},
	{claimsMSG + "cache_evict.go", "EvictionBroadcast.Publish", "nats.Publish"}:       {1, 0},
	{claimsMSG + "cache_evict.go", "EvictionBroadcast.PublishTenant", "nats.Publish"}: {1, 0},
	{claimsMSG + "envelope_publish.go", "roundPublisher.Publish", "nats.PublishMsg"}:  {1, 0},
	// The gateway claim is a legacy route: refused by enforcement, recorded as an external grant.
	{claimsMSG + "gateway_command.go", "GatewayCommandPublisher.PublishGatewayCommand", "nats.PublishRequest"}:             {1, 0},
	{claimsMSG + "gateway_notice.go", "GatewayNoticePublisher.Notice", "nats.Publish"}:                                     {1, 0},
	{claimsMSG + "gateway_notice.go", "GatewayNoticePublisher.Accept", "nats.Publish"}:                                     {1, 0},
	{claimsMSG + "mqtt5_sessions.go", "previewRequest", "nats.PublishRequest"}:                                             {1, 0},
	{claimsMSG + "ordered.go", "orderedWriter.publishGuardedAck", "nats.PublishMsgAsync"}:                                  {1, 0},
	{claimsMSG + "ordered.go", "orderedWriter.settle", "nats.PublishMsgAsync"}:                                             {1, 0},
	{claimsMSG + "projection_bucket_fence.go", "purgeProjectionBucket", "nats.Publish"}:                                    {1, 0},
	{claimsMSG + "projection_purge.go", "saveProjectionProof", "nats.Publish"}:                                             {1, 0},
	{claimsMSG + "recorder.go", "maxDeliveryHandler.enqueue", "nats.Publish"}:                                              {1, 0},
	{claimsMSG + "sequence_reader.go", "directGetBatch", "nats.PublishRequest"}:                                            {1, 0},
	{claimsMSG + "tenant_purge_detect.go", "PurgeTenantDetect", "nats.PublishRequest"}:                                     {1, 0},
	{"core/natsauth/cmd/calloutfixture/main.go", "controlHandler", "nats.Publish"}:                                         {1, 0},
	{"core/test/handoffqual/wire.go", "SparkplugCapture.Finish", "mqtt.Publish"}:                                           {1, 0},
	{claimsDM + "main.go", "createNatsComponents", "nats.Publish"}:                                                         {1, 0},
	{claimsDM + "processor/callout.go", "CalloutResponder.publishAuthResponse", "nats.Publish"}:                            {1, 0},
	{claimsDM + "processor/callout_frontend.go", "CalloutResponder.dispatchFrontend", "nats.Publish"}:                      {1, 0},
	{claimsDM + "processor/callout_issuer_pin.go", "newSystemGather", "nats.PublishRequest"}:                               {1, 0},
	{claimsDM + "processor/failed_replay.go", "ServeFailedReplay", "nats.PublishMsg"}:                                      {2, 0},
	{"services/device-state/affinity/relay.go", "Relay.relayMember", "nats.PublishMsg"}:                                    {1, 0},
	{"services/event-management/processor/replay_resolver_client.go", "ReplayResolver", "nats.RequestMsgWithContext"}:      {1, 0},
	{"services/event-management/processor/replay_resolver_client.go", "ProbeReplayResolver", "nats.RequestMsgWithContext"}: {1, 0},
	{claimsEP + "processor/tenant_purge.go", "TenantPurgeResponder.handle", "nats.Publish"}:                                {1, 0},
	{claimsES + "presence/connz.go", "natsRequester.Gather", "nats.PublishRequest"}:                                        {1, 0},
	{claimsMQTT5 + "auth.go", "CalloutAuthorizer.ask", "nats.PublishRequest"}:                                              {1, 0},
	{claimsMQTT5 + "conn.go", "conn.onPublish", "nats.PublishMsg"}:                                                         {1, 0},
	{claimsMQTT5 + "handoff.go", "handoffQoS1", "nats.PublishMsg"}:                                                         {1, 0},
	{claimsMQTT5 + "handoff_runtime.go", "publishHandoffHeartbeat", "nats.Publish"}:                                        {1, 0},
	{claimsMQTT5 + "qos1.go", "conn.commitQoS1", "nats.PublishMsg"}:                                                        {3, 0},
	{claimsMQTT5 + "sessions.go", "Server.renewMembership", "nats.Publish"}:                                                {2, 0},
	{claimsMQTT5 + "sessions.go", "Server.publishPresence", "nats.Publish"}:                                                {1, 0},
}

// Filter packages by identifier and route before asking Go for export data.
// These names select candidates only. The actual inventory uses types.Func.
func claimsSinkCandidate(file, name string, coap bool) bool {
	switch name {
	case "Publish", "PublishMsg", "PublishAsync", "PublishMsgAsync", "PublishRequest",
		"RequestMsg", "RequestMsgWithContext",
		"PublishDesired", "PublishDesiredConfiguration", "exchange", "sendCommand":
		return true
	case "Get", "Put", "Post", "Delete", "Do", "Observe", "DoObserve", "WriteMessage", "PostForm", "RoundTrip", "Head", "send":
		return coap || strings.HasPrefix(file, claimsOC)
	case "Write", "WriteTo", "WriteString", "WriteByte", "ReadFrom", "Flush", "Copy", "CopyN", "CopyBuffer", "Encode", "flushLocked":
		return claimsHTTPBody(file) || strings.HasPrefix(file, claimsMQTT5)
	case "publish":
		return file == claimsDL+"reservations.go"
	}
	return false
}

func claimsHTTPBody(file string) bool {
	return path.Dir(file) == claimsCD+"model" || path.Dir(file) == claimsES+"processor"
}

func claimsResolvedSink(file string, fn *types.Func, sel *types.Selection) string {
	if fn.Pkg() == nil {
		return ""
	}
	pkg, name := fn.Pkg().Path(), fn.Name()
	receiver := ""
	if recv := fn.Signature().Recv(); recv != nil {
		typ := types.Unalias(recv.Type())
		if ptr, ok := typ.(*types.Pointer); ok {
			typ = types.Unalias(ptr.Elem())
		}
		if named, ok := typ.(*types.Named); ok {
			receiver = named.Obj().Name()
		}
	}
	switch {
	case pkg == "github.com/nats-io/nats.go" || pkg == "github.com/nats-io/nats.go/jetstream":
		if strings.HasPrefix(name, "Publish") || strings.HasPrefix(name, "Request") {
			return "nats." + name
		}
	case pkg == "github.com/eclipse/paho.mqtt.golang" || pkg == "github.com/eclipse/paho.golang/paho" || pkg == "github.com/eclipse/paho.golang/autopaho":
		if name == "Publish" {
			return "mqtt.Publish"
		}
	case strings.HasPrefix(pkg, "github.com/plgd-dev/go-coap/v3/"):
		switch name {
		case "Get", "Put", "Post", "Delete", "Do", "Observe", "DoObserve", "WriteMessage":
			return "coap." + name
		}
	case strings.HasPrefix(pkg, "github.com/devicechain-io/dc-"):
		switch {
		case name == "PublishDesired" || name == "PublishDesiredConfiguration":
			return "desired." + name
		case receiver == "coapDatagrams" && name == "exchange":
			return "coap.exchange"
		case receiver == "preparedEnqueue" && name == "send":
			return "lpwan.send"
		case pkg == "github.com/devicechain-io/dc-sparkplug-ingest/host" && receiver == "Client" && name == "sendCommand":
			return "sparkplug.sendCommand"
		case strings.HasPrefix(file, claimsMQTT5) && name == "PublishMsg" &&
			(receiver == "queuePublisher" || receiver == "queueJetStream"):
			return "nats.PublishMsg"
		case strings.HasPrefix(file, claimsMQTT5) && receiver == "conn" && name == "flushLocked":
			return "mqtt5.flushLocked"
		}
	case pkg == "net/http" && strings.HasPrefix(file, claimsOC):
		switch name {
		case "Do", "Get", "Head", "Post", "PostForm", "RoundTrip":
			return "http." + name
		}
	case claimsHTTPBody(file):
		switch {
		case pkg == "net/http" && name == "Write" && claimsInterfaceMethod(fn, "ResponseWriter"):
			return "http.Write"
		case pkg == "encoding/json" && receiver == "Encoder" && name == "Encode":
			return "json.Encode"
		case pkg == "io" && (name == "WriteString" || strings.HasPrefix(name, "Copy")):
			return "io." + name
		}
	case strings.HasPrefix(file, claimsMQTT5):
		switch {
		case pkg == "bufio" && receiver == "Writer":
			return "bufio." + name
		case pkg == "net" && name == "Write",
			pkg == "io" && name == "Write" && sel != nil && types.Identical(sel.Recv(), fn.Pkg().Scope().Lookup("Writer").Type()):
			return pkg + ".Write"
		case pkg == "github.com/eclipse/paho.golang/packets" && name == "WriteTo":
			return "mqtt5.WriteTo"
		}
	}
	return ""
}

func checkClaimsSinks(t *testing.T, root string, fset *token.FileSet, sources map[string]*ast.File, callers map[ast.Decl]string) {
	t.Helper()
	coap := make(map[string]bool)
	for file, src := range sources {
		for _, imp := range src.Imports {
			if strings.Contains(imp.Path.Value, "github.com/plgd-dev/go-coap/") {
				coap[claimsDomain(file)] = true
			}
		}
	}
	dirs := make(map[string]bool)
	for file, src := range sources {
		dir := path.Dir(file)
		if dirs[dir] {
			continue
		}
		for node := range ast.Preorder(src) {
			if id, ok := node.(*ast.Ident); ok && claimsSinkCandidate(file, id.Name, coap[claimsDomain(file)]) {
				dirs[dir] = true
				break
			}
		}
	}
	args := []string{"list", "-p=2", "-mod=readonly", "-deps", "-export", "-json=Dir,ImportPath,GoFiles,Export,DepOnly"}
	var patterns []string
	for dir := range dirs {
		patterns = append(patterns, "./backend/"+dir)
	}
	slices.Sort(patterns)
	cmd := exec.CommandContext(t.Context(), "go", append(args, patterns...)...)
	abs, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Dir = filepath.Dir(abs)
	// The services run on Linux, and some of them build nowhere else.
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOWORK="+filepath.Join(cmd.Dir, "go.work"))
	out, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("load actuation package export data: %v\n%s", err, exit.Stderr)
		}
		t.Fatal(err)
	}
	exports := make(map[string]string)
	conf := types.Config{Importer: importer.ForCompiler(fset, "gc", func(name string) (io.ReadCloser, error) {
		return os.Open(exports[name])
	})}
	remaining := maps.Clone(claimsSinks)
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p struct {
			Dir, ImportPath, Export string
			GoFiles                 []string
			DepOnly                 bool
		}
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		exports[p.ImportPath] = p.Export
		if p.DepOnly {
			continue
		}
		dir, err := filepath.Rel(abs, p.Dir)
		if err != nil {
			t.Fatal(err)
		}
		dir = filepath.ToSlash(dir)
		var files []*ast.File
		for _, base := range p.GoFiles {
			src := sources[path.Join(dir, base)]
			if src == nil {
				t.Fatalf("missing parsed source for %s/%s", dir, base)
			}
			files = append(files, src)
		}
		info := &types.Info{Uses: make(map[*ast.Ident]types.Object), Selections: make(map[*ast.SelectorExpr]*types.Selection)}
		if _, err := conf.Check(p.ImportPath, fset, files, info); err != nil {
			t.Fatalf("resolve actuation callees: %v", err)
		}
		for _, src := range files {
			file := strings.TrimPrefix(fset.Position(src.Pos()).Filename, "backend/")
			for _, decl := range src.Decls {
				caller := callers[decl]
				ast.PreorderStack(decl, nil, func(node ast.Node, stack []ast.Node) bool {
					id, ok := node.(*ast.Ident)
					if !ok || !claimsSinkCandidate(file, id.Name, coap[claimsDomain(file)]) {
						return true
					}
					sink := ""
					switch obj := info.Uses[id].(type) {
					case *types.Func:
						sel, _ := stack[len(stack)-1].(*ast.SelectorExpr)
						sink = claimsResolvedSink(file, obj, info.Selections[sel])
					case *types.Var:
						// The prepared broker callback is invoked by the verified permit.
						if file == claimsDL+"reservations.go" && caller == "ReservedDispatch.Send" && id.Name == "publish" {
							if call, ok := stack[len(stack)-1].(*ast.CallExpr); ok && call.Fun == id {
								sink = "broker.publish"
							}
						}
					}
					if sink == "" {
						return true
					}
					key := claimsSinkSite{file, caller, sink}
					count := remaining[key]
					count[0]--
					if claimsInPermit(stack, info) {
						count[1]--
					}
					if count[0] < 0 || count[1] < 0 {
						t.Errorf("%s: unreviewed device-output sink %s in %s, or changed permit scope", fset.Position(id.Pos()), sink, caller)
					}
					remaining[key] = count
					return true
				})
			}
		}
	}
	for site, left := range remaining {
		if left[0] > 0 || left[1] > 0 {
			t.Errorf("device-output sink %+v is missing %v of %v (total, inside a send permit)", site, left, claimsSinks[site])
		}
	}
}

func claimsInPermit(stack []ast.Node, info *types.Info) bool {
	for i := len(stack) - 1; i > 0; i-- {
		if _, ok := stack[i].(*ast.FuncLit); !ok {
			continue
		}
		if call, ok := stack[i-1].(*ast.CallExpr); ok {
			if sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
				fn, ok := info.Uses[sel.Sel].(*types.Func)
				if !ok {
					return false
				}
				// execute runs each exchange inline within the enclosing permit.
				if fn.FullName() == "(github.com/devicechain-io/dc-lwm2m-ingest/downlink.preparedCommand).execute" {
					continue
				}
				if fn.Name() != "Consume" {
					return false
				}
				switch fn.Pkg().Path() {
				case "github.com/devicechain-io/dc-microservice/handoff":
					return claimsInterfaceMethod(fn, "SendOnce")
				case "github.com/devicechain-io/dc-sparkplug-ingest/host":
					return claimsInterfaceMethod(fn, "CommandPermit")
				}
			}
		}
		return false
	}
	return false
}

// Imported interface methods may have an unnamed receiver in export data.
func claimsInterfaceMethod(fn *types.Func, name string) bool {
	typ := fn.Pkg().Scope().Lookup(name)
	method, _, _ := types.LookupFieldOrMethod(typ.Type(), false, nil, fn.Name())
	return method == fn
}

// Plant: a gate that runs before the closure holding the effect admits it only for an
// update-management row; for any other row (command-delivery's own transaction) it must turn red.
func TestClaimsGateOutsideTheEffectClosureAdmitsOnlyUpdateManagement(t *testing.T) {
	const src = `package p
func (a *Api) assign() error {
	if err := admitUpdate(a); err != nil {
		return err
	}
	return a.db.Transaction(func(tx int) error {
		return a.publish(tx)
	})
}
func (a *Api) inside() error {
	return a.db.Transaction(func(tx int) error {
		if err := admitUpdate(a); err != nil {
			return err
		}
		return a.publish(tx)
	})
}`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	judge := func(fn int, enclosing bool) bool {
		calls := claimsCalls(f.Decls[fn])
		var effect claimsCall
		for _, call := range calls {
			if claimsName(call.Fun) == "publish" {
				effect = call
			}
		}
		return claimsBefore(calls, effect, "admitUpdate", enclosing)
	}
	if !judge(0, true) {
		t.Error("update-management: a gate before the transaction must admit its effect")
	}
	if judge(0, false) {
		t.Error("another service: a gate moved out of the effect's transaction was admitted")
	}
	if !judge(1, false) || !judge(1, true) {
		t.Error("a gate inside the effect's own closure must admit it everywhere")
	}
}
