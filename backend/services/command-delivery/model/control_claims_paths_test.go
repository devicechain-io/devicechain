// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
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

// Each entry describes one source call. The inventory includes forwarding
// edges where the gate lives in a different function, service or transaction.
// Watching their callees also catches a new caller of a low-level writer.
type claimsPath struct {
	file, caller, effect, before string
	reason                       string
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
	{claimsDM + "model/api_attributes.go", "Api.SetEntityAttribute", "applyAttributePatchTx", "", ""},
	{claimsDM + "model/api_attributes.go", "Api.DeleteEntityAttribute", "applyAttributePatchTx", "", ""},
	{claimsDM + "model/api_configuration_restore.go", "Api.RestoreDeviceConfiguration", "applyConfigurationDocument", "", ""},
	{claimsDM + "model/api_configuration_restore.go", "Api.CopyDeviceConfiguration", "applyConfigurationDocument", "", ""},
	{claimsDM + "model/api_configuration_restore.go", "Api.applyConfigurationDocument", "applyAttributePatchTx", "", ""},
	{claimsDM + "model/api_facet_import.go", "Api.ImportFacetValues", "importFacetValue", "", ""},
	{claimsDM + "model/api_facet_import.go", "Api.importFacetValue", "applyAttributePatchTx", "", ""},
	{claimsDM + "model/api_fleet_operation_post.go", "Api.PostFleetLine", "applyAttributePatchTx", "", ""},
	{claimsDM + "model/api_attribute_owner.go", "Api.applyAttributePatchTx", "delete EntityAttribute", "admitAttributeKeys", ""},
	{claimsDM + "model/api_attribute_owner.go", "Api.applyAttributePatchTx", "upsertAttributeOnTx", "admitAttributeKeys", ""},
	{claimsDM + "model/api_attribute_owner.go", "Api.applyAttributePatchTx", "bumpAttributeGenerationTx", "admitAttributeKeys", ""},
	{claimsDM + "model/api_attribute_owner.go", "upsertAttributeOnTx", "write EntityAttribute", "", ""},
	{claimsDM + "model/api_attribute_generation.go", "bumpAttributeGenerationTx", "write AttributeGeneration", "", ""},
	{claimsDM + "model/api_delete.go", "deleteEntityAttributesOnTx", "delete EntityAttribute", "", "Device/entity cascade deletes its owned data during teardown."},
	{claimsDM + "model/api_delete.go", "deleteEntityAttributesOnTx", "delete AttributeGeneration", "", "Device cascade deletes the generation heads of the deleted owner."},
	{claimsDM + "model/api_attribute_orphans.go", "deleteAttributeOrphanBatch", "delete EntityAttribute", "", "Orphan sweep rechecks owner absence before removing unreachable attributes."},
	{claimsDM + "model/api_attribute_orphans.go", "deleteAttributeOrphanBatch", "delete AttributeGeneration", "", "Orphan sweep deletes the generation heads of the missing owner."},
	{claimsDM + "model/api_configuration.go", "mintConfigurationRevision", "write DeviceConfigurationRevision", "", ""},
	{claimsDM + "model/api_configuration_restore.go", "Api.applyConfigurationDocument", "mintConfigurationRevision", "applyAttributePatchTx", ""},
	{claimsDM + "model/api_configuration.go", "reconcileDeclaredConfiguration", "mintConfigurationRevision", "admit", ""},
	// Sync and repair can apply a changed profile declaration to stored SHARED values. Both admit
	// the changed keys: sync before it mints, repair inside reconcileDeclaredConfiguration.
	{claimsDM + "model/api_configuration_delivery.go", "Api.SyncDeviceConfiguration", "mintConfigurationRevision", "admit", ""},
	{claimsDM + "model/api_attributes.go", "Api.DeleteEntityAttribute", "reconcileDeviceConfigurationOnTx", "applyAttributePatchTx", ""},
	{claimsDM + "model/api_fleet_operation_post.go", "Api.PostFleetLine", "reconcileAttributePatchOnTx", "applyAttributePatchTx", ""},
	{claimsDM + "model/api_facet_import.go", "Api.importFacetValue", "reconcileAttributeWriteOnTx", "applyAttributePatchTx", ""},
	{claimsDM + "model/api_group_scoping.go", "Api.writeAttrThenRecompute", "reconcileAttributeWriteOnTx", "write", ""},
	{claimsDM + "model/api_group_scoping.go", "Api.reconcileAttributeWriteOnTx", "reconcileAttributePatchOnTx", "", ""},
	{claimsDM + "model/api_group_scoping.go", "Api.reconcileAttributePatchOnTx", "reconcileDeviceConfigurationOnTx", "", ""},
	{claimsDM + "model/api_group_scoping.go", "Api.reconcileAttributePatchOnTx", "reconcileDeclaredConfiguration", "", ""},
	{claimsDM + "model/api_configuration.go", "Api.reconcileDeviceConfigurationOnTx", "reconcileDeclaredConfiguration", "", ""},
	{claimsDM + "model/api_attribute_repairs.go", "Api.repairAttribute", "reconcileDeviceConfigurationOnTx", "prepareConfigurationAdmission", ""},
	{claimsDM + "model/api_configuration_delivery.go", "Api.publishMintedConfiguration", "PublishDesiredConfiguration", "", ""},
	{claimsDM + "model/api_configuration_delivery.go", "Api.publishLatestConfiguration", "PublishDesiredConfiguration", "", "Lifecycle refresh replays an already committed configuration revision."},
	{claimsDM + "model/api_configuration_delivery.go", "Api.SyncDeviceConfiguration", "PublishDesiredConfiguration", "", ""},
	{claimsDM + "processor/desired_publisher.go", "DesiredConfigurationWriter.PublishDesiredConfiguration", "WriteToDevice", "", ""},
	// Command enqueue, including the rule client and the shared batch writer.
	{claimsCD + "graphql/mutations.go", "SchemaResolver.CreateCommand", "CreateCommand", "", ""},
	{claimsCD + "model/api.go", "Api.CreateCommand", "write Command", "admitEnqueue", ""},
	{claimsEP + "internal/react/dispatcher.go", "Dispatcher.dispatchAction", "commands.Send", "", ""},
	{claimsEP + "main.go", "wireReactDispatcher", "NewCommandClient", "", ""},
	{claimsEP + "processor/react_command_client.go", "commandClient.create", "Query:createCommandMutation", "", ""},
	{claimsCD + "model/api_batch.go", "Api.CreateCommandBatch", "decideCommandBatch", "", ""},
	{claimsCD + "model/api_batch_retry.go", "Api.RetryCommandBatch", "decideRetry", "", ""},
	{claimsCD + "model/api_batch_retry.go", "Api.decideRetry", "decideCommandBatch", "", ""},
	{claimsCD + "model/api_campaign.go", "Api.dispatchCampaignBatch", "decideCommandBatch", "", ""},
	{claimsCD + "model/api_batch.go", "Api.decideCommandBatch", "insertBatchCommands", "admitEnqueue", ""},
	{claimsCD + "model/api_batch.go", "insertBatchCommands", "write Command", "", ""},
	{claimsCD + "model/agent_execution.go", "Api.executeCommandProposalAttempt", "insertProposalCommandTx", "", ""},
	// The one caller admits the enqueue in the same transaction.
	{claimsCD + "model/agent_execution.go", "Api.insertProposalCommandTx", "write Command", "admitEnqueue", ""},
	// Broker publish and HTTP pull/re-pull.
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverCommand", "WriteToDevice", "CheckDispatchHandoff", ""},
	{claimsCD + "processor/CommandDeliveryProcessor.go", "CommandDeliveryProcessor.deliverCommand", "MarkSent", "", ""},
	{claimsCD + "model/api.go", "Api.MarkSent", "applyDispatch", "", ""},
	// pullCommands appends only what its claim callback won; each caller supplies a callback that
	// reaches the claim (PullCommands: claimForPull -> applyDispatch; the HTTP handoff: ReserveDispatch).
	{claimsCD + "model/api_pull.go", "Api.pullCommands", "append PulledCommand", "claim", ""},
	{claimsCD + "model/api_pull.go", "Api.PullCommands", "claimForPull", "", ""},
	{claimsCD + "model/api_pull_handoff.go", "Api.serveReservedPull", "ReserveDispatch", "", ""},
	// sendPull only serializes commands the handoff callback already won and reserved; it builds the
	// wire body, and the send itself is the begin-checked right (checkBegin). Not an actuation.
	{claimsCD + "model/api_pull_handoff.go", "PullHandoffClient.sendPull", "append PulledCommand", "",
		"Serializes commands already won through ReserveDispatch; the send runs only under the begin-checked authorization."},
	{claimsCD + "model/api_pull.go", "Api.claimForPull", "applyDispatch", "", ""},
	{claimsCD + "graphql/mutations_pull.go", "SchemaResolver.PullCommands", "PullCommands", "", ""},
	{claimsES + "commandpull/backend.go", "Backend.Pull", "Query:pullMutation", "", ""},
	{claimsES + "processor/http_command_pull.go", "HttpEventSource.handleCommandPoll", "toWire", "Backend.Pull", ""},
	// A nonce confirmation (live) or mark-sent claim (wake) runs the same
	// dispatch admission transaction before the adapter can proceed.
	{claimsCD + "graphql/mutations.go", "SchemaResolver.ConfirmCommandDispatch", "ConfirmDispatch", "", ""},
	{claimsCD + "model/api.go", "Api.ConfirmDispatch", "rotateDispatch", "", ""},
	{claimsCD + "model/api.go", "Api.rotateDispatch", "applyDispatch", "", ""},
	{claimsCD + "graphql/mutations.go", "SchemaResolver.MarkCommandSent", "MarkSentByToken", "", ""},
	{claimsCD + "model/api.go", "Api.MarkSentByToken", "applyDispatch", "", ""},
	{claimsCD + "model/control_dispatch.go", "Api.applyDispatch", "dispatchAdmission", "", ""},
	{claimsCD + "model/control_dispatch.go", "Api.applyDispatch", "claim.Updates", "dispatchAdmission", ""},
	{claimsCD + "model/control_dispatch.go", "Api.CheckDispatchHandoff", "dispatchAdmission", "", ""},
	// The reservation wins the nonce through applyDispatch, which runs the claim's lock and observation
	// and the dispatch admission in one transaction with the update; an unverified activation defers it.
	{claimsCD + "model/dispatch_reserve.go", "DispatchStore.ReserveDispatch", "applyDispatch", "", ""},
	// Begin re-runs the dispatch admission in the transaction that moves the attempt to in-flight, and
	// refuses unless it matches the admission the reservation recorded.
	{claimsCD + "model/dispatch_send.go", "DispatchStore.checkBegin", "dispatchAdmission", "", ""},
	{claimsDL + "claimer.go", "Claimer.ClaimDispatch", "Query:ConfirmDispatchMutation", "", ""},
	{claimsDL + "claimer.go", "Claimer.Claim", "Query:ClaimMutation", "", ""},
	{claimsLW + "main.go", "buildPresenceLayer", "NewCommandClaimer", "", ""},
	{claimsSP + "main.go", "buildDispatcher", "NewClaimer", "", ""},
	{claimsOC + "main.go", "buildLpwan", "NewClaimer", "", ""},
	{claimsLW + "downlink/claimer.go", "CommandClaimer.ClaimDispatch", "Query:confirmDispatchMutation", "", ""},
	{claimsLW + "downlink/claimer.go", "CommandClaimer.Claim", "Query:claimMutation", "", ""},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.claimLive", "claimer.ClaimDispatch", "", ""},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.claim", "claimer.Claim", "", ""},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.dispatch", "executeAndReport", "claimLive", ""},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.drain", "executeAndReport", "claim", ""},
	{claimsLW + "downlink/dispatcher.go", "Dispatcher.executeAndReport", "exec.Execute", "", ""},
	// Ops.Execute is the legacy exchange, reached only through executeAndReport after the claim
	// above. The reservation path sends through the CD-granted Consume callback in
	// downlink/reservations.go, never through these two calls.
	{claimsLW + "downlink/ops.go", "Ops.Execute", "conn.Put", "", ""},
	{claimsLW + "downlink/ops.go", "Ops.Execute", "conn.Post", "", ""},
	{claimsSP + "downlink/dispatcher.go", "Dispatcher.live", "send", "claimLive", ""},
	{claimsSP + "downlink/dispatcher.go", "Dispatcher.drain", "send", "claimWake", ""},
	{claimsSP + "downlink/dispatcher.go", "Dispatcher.send", "PublishMetric", "", ""},
	{claimsSP + "downlink/dispatcher.go", "Dispatcher.send", "PublishRebirth", "", ""},
	{claimsSP + "host/commands.go", "Client.PublishMetric", "putOnWire", "", ""},
	{claimsSP + "host/commands.go", "Client.PublishRebirth", "putOnWire", "", ""},
	{claimsSP + "host/commands.go", "Client.sendCommand", "publishCommand", "", ""},
	{claimsSP + "host/host.go", "writeCommand", "Publish:commandQoS", "", ""},
	// claimLive and claimWake call the legacy claimer, or reserve against CD when a handoff client
	// is wired (dispatchAvailable refuses to dispatch without one while control is enforced). The
	// first `send` below signs the Send envelope for BeginSend; it is not a wire send. The second
	// runs only inside the SendOnce.Consume callback of a granted reservation.
	{claimsSP + "downlink/handoff.go", "Dispatcher.beginHandoff", "send", "", ""},
	{claimsSP + "downlink/handoff.go", "sparkplugPermit.Consume", "send", "", ""},
	{claimsSP + "host/host.go", "Client.publishRebirth", "publishCommand", "",
		"Automatic Sparkplug session repair requests a fresh BIRTH declaration using Node Control/Rebirth."},
	{claimsOC + "lpwan/adapter.go", "Adapter.handle", "Enqueue", "claimer.ClaimDispatch", ""},
	{claimsOC + "lpwan/tts.go", "Router.Enqueue", "Enqueue", "", ""},
	// Every network-server client now builds a preparedEnqueue and sends through it: Enqueue after
	// the adapter's claim, or the reservation path's Consume callback in lpwan/reservation.go.
	{claimsOC + "lpwan/enqueue.go", "preparedEnqueue.send", "client.Do", "", ""},
	// TODO(OTA assignment): wire firmware claim admission in v2.1.
	{claimsOTA + "model/api_updates.go", "Api.assignInTx", "write UpdateAssignment", "",
		"OTA assignment is deferred to v2.1. Both assignment paths call admitUpdate, whose reader exists only in activation fixtures."},
	{claimsOTA + "model/api_updates.go", "Api.AssignArtifact", "assignInTx", "admitUpdate", ""},
	{claimsOTA + "model/api_rollouts.go", "Api.dispatchOne", "assignInTx", "admitUpdate", ""},
	{claimsOTA + "processor/desired_writer.go", "DesiredWriter.PublishDesired", "WriteToDevice", "",
		"OTA desired publication carries assignment, grant and cancel frames for the v2.1 firmware path."},
}

// claimsPassed names the argument that must carry a caller's admission check into the
// shared configuration mint, which can only run the check it is given.
var claimsPassed = map[string]string{
	"Api.repairAttribute":                  "admit",
	"Api.reconcileDeviceConfigurationOnTx": "admissions",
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
		expected[key] = path
		domain := claimsDomain(path.file)
		if watched[domain] == nil {
			watched[domain] = make(map[string]bool)
		}
		watched[domain][path.effect] = true
	}
	seen := make(map[site]int)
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
				seen[key]++
				// A reasoned exception covers every call of its kind in the function.
				if seen[key] > 1 && path.reason == "" {
					t.Errorf("%s: additional actuation call %s in %s needs its own review", position, effect, caller)
				}
				if arg := claimsPassed[caller]; arg != "" && !slices.ContainsFunc(call.Args, func(e ast.Expr) bool { return claimsName(e) == arg }) {
					t.Errorf("%s: %s reaches %s without passing %s", position, caller, effect, arg)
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
		if seen[site{path.file, path.caller, path.effect}] == 0 {
			kind := "required actuation call"
			if path.reason != "" {
				kind = "stale exception"
			}
			t.Errorf("backend/%s: %s %s in %s matched no calls", path.file, kind, path.effect, path.caller)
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
		if path.reason != "" {
			if admitted {
				t.Errorf("%s: stale exception for %s now that it passes admission: %s", m.position, path.caller, path.reason)
			} else {
				t.Logf("%s: exception for %s: %s", m.position, path.caller, path.reason)
			}
		} else if path.before != "" && !admitted {
			t.Errorf("%s: %s reaches %s without first calling %s", m.position, path.caller, path.effect, path.before)
		}
	}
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
