// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
)

// authorityExemptions are the declared authorities no production code checks, each with the
// reason that is right. An entry whose authority IS checked fails the test (the exemption is
// stale), so the table cannot outlive what it describes. The tier of every authority stays
// the reviewed declaration in core/auth; this gate never derives one.
var authorityExemptions = []authorityExemption{
	{Authority: string(auth.DiagnosticRead), Kind: "future",
		Reason: "staged for the device diagnostics file reader"},
	{Authority: string(auth.DiagnosticRequest), Kind: "future",
		Reason: "staged for the device diagnostics collection request"},
	// The proposal authorities for the agent actions that have not shipped. Each is already
	// DERIVED onto an agent's token by its act:* OAuth ceiling (auth/oauth.go), so a client can
	// be registered and consented for it today; what is missing is the proposal mutation that
	// accepts it (rule changesets and rollouts are the remaining agent actions on the roadmap,
	// annotations follow them). Until then a token carrying one can do no more than its read
	// authorities allow. Each entry leaves this table with the mutation that checks it.
	{Authority: string(auth.RulePropose), Kind: "future",
		Reason: "derived under act:rules; the rule-changeset proposal mutation is not in this release"},
	{Authority: string(auth.RolloutPropose), Kind: "future",
		Reason: "derived under act:updates; the rollout proposal mutation is not in this release"},
	// The share-link pair is reserved to dashboard-management's service token and read by
	// sharelink.Peer, which compares the token's authorities itself.
	{Authority: string(auth.MemberVerify), Kind: "issued-only",
		Reason: "reserved to dashboard-management's service token; sharelink.Peer reads it"},
	{Authority: string(auth.ShareLinkRead), Kind: "issued-only",
		Reason: "reserved to dashboard-management's service token; sharelink.Peer reads it"},
	{Authority: string(auth.ReportToken), Kind: "issued-only",
		Reason: "reserved to the bound board-report caller's service token; boardreport.Admits reads it"},
	{Authority: string(auth.AnnotationPropose), Kind: "future",
		Reason: "derived under act:annotate; the assistant-annotation proposal mutation is not in this release"},
}

var (
	catalogScanOnce sync.Once
	catalogScan     *authorityCatalogScan
	catalogScanErr  error
)

func scanWorkspaceAuthorityChecks(t *testing.T) *authorityCatalogScan {
	t.Helper()
	catalogScanOnce.Do(func() {
		root := workspaceRoot(t)
		catalogScan, catalogScanErr = scanAuthorityChecks(root, workspaceModuleDirs(t, root))
	})
	if catalogScanErr != nil {
		t.Fatal(catalogScanErr)
	}
	return catalogScan
}

// declaredAuthorities is the vocabulary as core/auth serves it (the grantable authorities,
// without the super-authority) plus the proposal authorities, which are known but derived,
// the authorities reserved to service tokens, and the staged ones (named and checked, not yet
// grantable).
func declaredAuthorities(t *testing.T, constants map[string]string) []string {
	t.Helper()
	var out []string
	for _, a := range auth.Authorities() {
		if a != string(auth.AuthorityAll) {
			out = append(out, a)
		}
	}
	out = append(out, auth.ReservedServiceAuthorities()...)
	out = append(out, auth.StagedAuthorities()...)
	for _, v := range constants {
		if auth.IsProposalAuthority(v) {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// TestEveryDeclaredAuthorityIsCheckedAndEveryCheckIsDeclared is the catalog gate: every
// authority an enforcement call checks anywhere in the workspace is in the vocabulary, and
// every authority in the vocabulary is checked somewhere, or exempted with a reason.
//
// It reads files outside this module, so `-count=1` is load-bearing.
func TestEveryDeclaredAuthorityIsCheckedAndEveryCheckIsDeclared(t *testing.T) {
	scan := scanWorkspaceAuthorityChecks(t)
	for _, p := range reconcileAuthorityCatalog(declaredAuthorities(t, scan.Constants), scan.Checks, authorityExemptions) {
		t.Error(p)
	}
}

// The scan's own controls: a scan that found no checks, or did not follow a wrapper, would
// leave every authority "unchecked" for a reason that has nothing to do with the code.
func TestAuthorityCatalogScanFindsKnownChecks(t *testing.T) {
	scan := scanWorkspaceAuthorityChecks(t)
	// Every vocabulary entry has a constant: the declared set and the constants the scan
	// resolves checks through are the same set.
	values := map[string]bool{}
	for _, v := range scan.Constants {
		values[v] = true
	}
	for _, a := range auth.Authorities() {
		if !values[a] {
			t.Errorf("vocabulary entry %s has no Authority constant the scan read", a)
		}
	}
	found := func(value, posPrefix string) bool {
		for _, c := range scan.Checks {
			if c.Value == value && strings.HasPrefix(c.Pos, posPrefix) {
				return true
			}
		}
		return false
	}
	for _, want := range []struct{ value, where, why string }{
		{"usage:read", "backend/services/event-management/", "a direct auth.Authorize"},
		{"command:write", "backend/services/command-delivery/graphql/campaigns.go", "a local chosen between two constants"},
		{"fleet:operate", "backend/services/device-management/graphql/", "a package-level slice ranged by a wrapper"},
		{"intent:write", "backend/services/automation/graphql/", "a slice handed to a method wrapper's variadic AuthorizeAny"},
		{"connector:write", "backend/services/device-management/model/rule_action_authority.go", "the return of another module's function"},
		{"artifact:write", "backend/services/user-management/", "a map value looked up through a function"},
		{"location:installed:read", "backend/core/auth/enforce.go", "a bare constant inside the auth package"},
	} {
		if !found(want.value, want.where) {
			t.Errorf("control: the scan must find %s checked under %s (%s)", want.value, want.where, want.why)
		}
	}
}
