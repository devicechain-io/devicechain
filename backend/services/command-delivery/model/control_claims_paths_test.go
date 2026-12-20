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
	{claimsDM + "model/api_delete.go", "deleteEntityAttributesOnTx", "delete EntityAttribute", "", &claimsException{1, "Device/entity cascade deletes its owned data during teardown."}},
	{claimsDM + "model/api_delete.go", "deleteEntityAttributesOnTx", "delete AttributeGeneration", "", &claimsException{1, "Device cascade deletes the generation heads of the deleted owner."}},
	{claimsDM + "model/api_attribute_orphans.go", "deleteAttributeOrphanBatch", "delete EntityAttribute", "", &claimsException{1, "Orphan sweep rechecks owner absence before removing unreachable attributes."}},
	{claimsDM + "model/api_attribute_orphans.go", "deleteAttributeOrphanBatch", "delete AttributeGeneration", "", &claimsException{1, "Orphan sweep deletes the generation heads of the missing owner."}},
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
	{claimsDM + "model/api_configuration_delivery.go", "Api.publishMintedConfiguration", "PublishDesiredConfiguration", "", nil},
	{claimsDM + "model/api_configuration_delivery.go", "Api.publishLatestConfiguration", "PublishDesiredConfiguration", "", &claimsException{1, "Lifecycle refresh replays an already committed configuration revision."}},
	{claimsDM + "model/api_configuration_delivery.go", "Api.SyncDeviceConfiguration", "PublishDesiredConfiguration", "", nil},
	{claimsDM + "processor/desired_publisher.go", "DesiredConfigurationWriter.PublishDesiredConfiguration", "WriteToDevice", "", nil},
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
	// Broker publish and HTTP pull/re-pull.
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverCommand", "WriteToDevice", "CheckDispatchHandoff", nil},
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverCommand", "MarkSent", "", nil},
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
	{claimsCD + "model/control_dispatch.go", "Api.CheckDispatchHandoff", "dispatchAdmission", "", nil},
	// The reservation wins the nonce through applyDispatch, which runs the claim's lock and observation
	// and the dispatch admission in one transaction with the update; an unverified activation defers it.
	{claimsCD + "model/dispatch_reserve.go", "DispatchStore.ReserveDispatch", "applyDispatch", "", nil},
	// Begin re-runs the dispatch admission in the transaction that moves the attempt to in-flight, and
	// refuses unless it matches the admission the reservation recorded.
	{claimsCD + "model/dispatch_send.go", "DispatchStore.checkBegin", "dispatchAdmission", "", nil},
	{claimsDL + "claimer.go", "Claimer.ClaimDispatch", "Query:ConfirmDispatchMutation", "", nil},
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
	// Ops.Execute is the legacy exchange, reached only through executeAndReport after the claim
	// above. The reservation path sends through the CD-granted Consume callback in
	// downlink/reservations.go, never through these two calls.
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
	// claimLive and claimWake call the legacy claimer, or reserve against CD when a handoff client
	// is wired (dispatchAvailable refuses to dispatch without one while control is enforced). The
	// first `send` below signs the Send envelope for BeginSend; it is not a wire send. The second
	// runs only inside the SendOnce.Consume callback of a granted reservation.
	{claimsSP + "downlink/handoff.go", "Dispatcher.beginHandoff", "send", "", nil},
	{claimsSP + "downlink/handoff.go", "sparkplugPermit.Consume", "send", "", nil},
	{claimsSP + "host/host.go", "Client.publishRebirth", "publishCommand", "",
		&claimsException{1, "Automatic Sparkplug session repair requests a fresh BIRTH declaration using Node Control/Rebirth."}},
	{claimsOC + "lpwan/adapter.go", "Adapter.handle", "Enqueue", "claimer.ClaimDispatch", nil},
	{claimsOC + "lpwan/tts.go", "Router.Enqueue", "Enqueue", "", nil},
	// Every network-server client now builds a preparedEnqueue and sends through it: Enqueue after
	// the adapter's claim, or the reservation path's Consume callback in lpwan/reservation.go.
	{claimsOC + "lpwan/enqueue.go", "preparedEnqueue.send", "client.Do", "", nil},
	// TODO(OTA assignment): wire firmware claim admission in v2.1.
	{claimsOTA + "model/api_updates.go", "Api.assignInTx", "write UpdateAssignment", "",
		&claimsException{1, "OTA assignment is deferred to v2.1. Both assignment paths call admitUpdate, whose reader exists only in activation fixtures."}},
	{claimsOTA + "model/api_updates.go", "Api.AssignArtifact", "assignInTx", "admitUpdate", nil},
	{claimsOTA + "model/api_rollouts.go", "Api.dispatchOne", "assignInTx", "admitUpdate", nil},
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
		if targets == nil {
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
				effect := claimsEffect(call, targets)
				if effect == "" {
					continue
				}
				examined++
				position := fset.Position(call.Pos())
				key := site{file, caller, effect}
				path, ok := expected[key]
				if !ok {
					t.Errorf("%s: unreviewed actuation call %s in %s", position, effect, caller)
					continue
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
	t.Logf("examined %d actuation calls in %d production Go files", examined, files)
	if examined == 0 {
		t.Error("no production actuation calls found")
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

func claimsEffect(call claimsCall, watched map[string]bool) string {
	name := claimsName(call.Fun)
	if qualified := claimsQualifiedName(call); watched[qualified] {
		return qualified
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
