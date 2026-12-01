// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// plantedAuth is a minimal auth package at the real import path: the constants, the
// enforcement functions the scan seeds from, and a vocabulary the scan does NOT read (the
// declared set is handed to reconcileAuthorityCatalog, as the repo test hands it core/auth's).
const plantedAuth = `package auth

import "context"

type Authority string

type Claims struct{ Authorities []string }

func (c *Claims) HasAuthority(required Authority) bool { return false }

const (
	DeviceRead  Authority = "device:read"
	DeviceWrite Authority = "device:write"
	AlarmRead   Authority = "alarm:read"
	AlarmWrite  Authority = "alarm:write"
	TenantRead  Authority = "tenant:read"
	FutureThing Authority = "future:thing"
	Rogue       Authority = "rogue:act"
)

func satisfies(c *Claims, required Authority) bool { return c.HasAuthority(required) }

func Authorize(ctx context.Context, required Authority) error          { return nil }
func AuthorizeService(ctx context.Context, required Authority) error   { return nil }
func AuthorizeAny(ctx context.Context, required ...Authority) error    { return nil }
func AuthorizeScoped(ctx context.Context, required Authority) (int, error) { return 0, nil }
func AuthorizeCatalogue(ctx context.Context, required Authority) error { return nil }

// CanReadAlarms is an auth-package check of a bare constant.
func CanReadAlarms(c *Claims) bool { return satisfies(c, AlarmRead) }
`

// plantedDeclared is the planted vocabulary: rogue:act is a constant but NOT declared.
var plantedDeclared = []string{"alarm:read", "alarm:write", "device:read", "device:write", "future:thing", "tenant:read"}

// plantWorkspace writes the auth module and one service module holding files, and returns
// the root and the module directories.
func plantWorkspace(t *testing.T, files map[string]string, extraModules ...string) (string, []string) {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("backend/core/go.mod", "module github.com/devicechain-io/dc-microservice\n")
	write("backend/core/auth/authority.go", plantedAuth)
	write("backend/services/svc/go.mod", "module example.com/svc\n")
	write("backend/services/svc/main.go", "package main\n\nfunc main() {}\n")
	modules := []string{filepath.Join(root, "backend", "core"), filepath.Join(root, "backend", "services", "svc")}
	for _, m := range extraModules {
		write(m+"/go.mod", "module example.com/"+filepath.Base(m)+"\n")
		modules = append(modules, filepath.Join(root, filepath.FromSlash(m)))
	}
	for rel, content := range files {
		write(rel, content)
	}
	return root, modules
}

func plantedScan(t *testing.T, files map[string]string, extraModules ...string) *authorityCatalogScan {
	t.Helper()
	root, modules := plantWorkspace(t, files, extraModules...)
	scan, err := scanAuthorityChecks(root, modules)
	if err != nil {
		t.Fatal(err)
	}
	return scan
}

func checkedAt(scan *authorityCatalogScan, value string) []string {
	var at []string
	for _, c := range scan.Checks {
		if c.Value == value {
			at = append(at, c.Pos)
		}
	}
	return at
}

func wantProblem(t *testing.T, problems []string, substrings ...string) {
	t.Helper()
	for _, p := range problems {
		ok := true
		for _, s := range substrings {
			ok = ok && strings.Contains(p, s)
		}
		if ok {
			return
		}
	}
	t.Errorf("want a problem mentioning %q; got %q", substrings, problems)
}

// Checks through an ALIASED import of the auth package are found, and so is a bare constant
// checked inside the auth package itself.
func TestAuthorityScanFollowsAnAliasedImport(t *testing.T) {
	scan := plantedScan(t, map[string]string{"backend/services/svc/r.go": `package main

import (
	"context"

	authz "github.com/devicechain-io/dc-microservice/auth"
)

func read(ctx context.Context) error { return authz.Authorize(ctx, authz.DeviceRead) }
`})
	if at := checkedAt(scan, "device:read"); len(at) != 1 || at[0] != "backend/services/svc/r.go:9" {
		t.Errorf("device:read checked at %v; want backend/services/svc/r.go:9", at)
	}
	if at := checkedAt(scan, "alarm:read"); len(at) != 1 || !strings.HasPrefix(at[0], "backend/core/auth/") {
		t.Errorf("alarm:read checked at %v; want the auth package's own check", at)
	}
}

// A literal handed to a check is a check of that spelling, and a misspelt one is reported:
// an untyped string converts to auth.Authority without a compile error.
func TestAuthorityScanReadsLiteralChecks(t *testing.T) {
	scan := plantedScan(t, map[string]string{"backend/services/svc/r.go": `package main

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
)

func write(ctx context.Context) error { return auth.Authorize(ctx, "device:write") }

func typo(ctx context.Context, c *auth.Claims) bool { return c.HasAuthority("devce:read") }
`})
	if len(checkedAt(scan, "device:write")) != 1 {
		t.Errorf("the literal device:write check was not found: %v", scan.Checks)
	}
	problems := reconcileAuthorityCatalog(plantedDeclared, scan.Checks, nil)
	wantProblem(t, problems, "r.go:11", `"devce:read"`, "not a declared authority")
}

// A constant of the auth package that the vocabulary does not declare, checked anywhere, is
// an unregistered consumer; so is a service's own Authority constant.
func TestAnUnregisteredAuthorityCheckFails(t *testing.T) {
	scan := plantedScan(t, map[string]string{"backend/services/svc/r.go": `package main

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
)

const mine auth.Authority = "svc:own"

func rogue(ctx context.Context) error { return auth.AuthorizeService(ctx, auth.Rogue) }

func own(ctx context.Context) error { return auth.Authorize(ctx, mine) }
`})
	problems := reconcileAuthorityCatalog(plantedDeclared, scan.Checks, nil)
	wantProblem(t, problems, "r.go:11", `"rogue:act"`, "not a declared authority")
	wantProblem(t, problems, "r.go:13", `"svc:own"`, "not a declared authority")
}

// What a check's argument stands for is followed through a local, a package-level slice, a
// method wrapper with a variadic parameter, a closure, and another module's function's
// return; an authority only ISSUED (handed to a token client) is not a check.
func TestAuthorityScanFollowsWrappersAndDataFlow(t *testing.T) {
	scan := plantedScan(t, map[string]string{
		"backend/core/kinds/kinds.go": `package kinds

import "github.com/devicechain-io/dc-microservice/auth"

var byKind = map[string]auth.Authority{"ack": auth.AlarmWrite}

// Write is looked up in a map: the KEY is never an authority.
func Write(kind string) (auth.Authority, bool) {
	w, ok := byKind[kind]
	return w, ok
}
`,
		"backend/services/svc/r.go": `package main

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/kinds"
)

var writes = []auth.Authority{auth.DeviceWrite}

type R struct{}

func (r *R) caller(ctx context.Context, anyOf []auth.Authority, also ...auth.Authority) error {
	if err := auth.AuthorizeAny(ctx, anyOf...); err != nil {
		return err
	}
	for _, a := range also {
		gate := func() error { return auth.Authorize(ctx, a) }
		if err := gate(); err != nil {
			return err
		}
	}
	return nil
}

func (r *R) Mutate(ctx context.Context, wide bool) error {
	need := auth.DeviceRead
	if wide {
		need = auth.DeviceWrite
	}
	return r.caller(ctx, writes, need)
}

func approve(ctx context.Context, kind string) error {
	w, ok := kinds.Write(kind)
	if !ok {
		return nil
	}
	return auth.Authorize(ctx, w)
}

func issue(client func(...auth.Authority)) { client(auth.TenantRead) }
`})
	for _, v := range []string{"device:read", "device:write", "alarm:write"} {
		if len(checkedAt(scan, v)) == 0 {
			t.Errorf("%s was not found checked; checks %v, wrappers %v", v, scan.Checks, scan.Wrappers)
		}
	}
	for _, v := range []string{"tenant:read", "ack"} {
		if at := checkedAt(scan, v); len(at) != 0 {
			t.Errorf("%s is not checked anywhere, but the scan says it is at %v", v, at)
		}
	}
	if len(scan.Wrappers) == 0 || !strings.Contains(strings.Join(scan.Wrappers, " "), "#method#caller") {
		t.Errorf("the method wrapper was not found: %v", scan.Wrappers)
	}
}

// A value introduced ONLY by a reassignment (`need = ...` after a bare declaration) is still
// what the check receives: dropping assignment tracking loses this check altogether.
func TestAuthorityScanFollowsAReassignment(t *testing.T) {
	scan := plantedScan(t, map[string]string{"backend/services/svc/r.go": `package main

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
)

func later(ctx context.Context) error {
	var need auth.Authority
	need = auth.FutureThing
	return auth.Authorize(ctx, need)
}
`})
	if at := checkedAt(scan, "future:thing"); len(at) != 1 || at[0] != "backend/services/svc/r.go:12" {
		t.Errorf("future:thing checked at %v; want backend/services/svc/r.go:12 (reached only by reassignment)", at)
	}
}

// Every argument of a variadic wrapper's tail reaches the check, not just the first: an
// undeclared authority handed only as the SECOND variadic argument is still reported.
func TestAuthorityScanFollowsTheWholeVariadicTail(t *testing.T) {
	scan := plantedScan(t, map[string]string{"backend/services/svc/r.go": `package main

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
)

func anyOfThese(ctx context.Context, these ...auth.Authority) error {
	return auth.AuthorizeAny(ctx, these...)
}

func caller(ctx context.Context) error {
	return anyOfThese(ctx, auth.DeviceRead, auth.Rogue)
}
`})
	if at := checkedAt(scan, "device:read"); len(at) != 1 || at[0] != "backend/services/svc/r.go:14" {
		t.Errorf("device:read checked at %v; want backend/services/svc/r.go:14", at)
	}
	if at := checkedAt(scan, "rogue:act"); len(at) != 1 || at[0] != "backend/services/svc/r.go:14" {
		t.Errorf("rogue:act (second variadic argument) checked at %v; want backend/services/svc/r.go:14", at)
	}
	problems := reconcileAuthorityCatalog(plantedDeclared, scan.Checks, nil)
	wantProblem(t, problems, "r.go:14", `"rogue:act"`, "not a declared authority")
}

// A declared authority nothing checks fails unless an exemption with a kind and a reason
// covers it, and an exemption for an authority that IS checked is stale and fails.
func TestUncheckedAuthoritiesNeedAReasonedExemption(t *testing.T) {
	scan := plantedScan(t, map[string]string{"backend/services/svc/r.go": `package main

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
)

func f(ctx context.Context) error {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return err
	}
	if err := auth.AuthorizeCatalogue(ctx, auth.DeviceWrite); err != nil {
		return err
	}
	_, err := auth.AuthorizeScoped(ctx, auth.AlarmWrite)
	return err
}
`})
	// tenant:read and future:thing are unchecked (alarm:read is the auth package's own).
	none := reconcileAuthorityCatalog(plantedDeclared, scan.Checks, nil)
	wantProblem(t, none, "tenant:read is declared but no production code checks it")
	wantProblem(t, none, "future:thing is declared but no production code checks it")
	if len(none) != 2 {
		t.Errorf("want exactly the two unchecked authorities; got %q", none)
	}

	legit := []authorityExemption{
		{Authority: "tenant:read", Kind: "issued-only", Reason: "read by a service through its token ceiling"},
		{Authority: "future:thing", Kind: "future", Reason: "its consumer is not in this release"},
	}
	if p := reconcileAuthorityCatalog(plantedDeclared, scan.Checks, legit); len(p) != 0 {
		t.Errorf("reasoned exemptions of unchecked authorities must pass; got %q", p)
	}

	stale := append(append([]authorityExemption(nil), legit...),
		authorityExemption{Authority: "device:read", Kind: "reserved", Reason: "it was, once"})
	wantProblem(t, reconcileAuthorityCatalog(plantedDeclared, scan.Checks, stale),
		"device:read is exempted as reserved but is checked at backend/services/svc/r.go:10", "stale")

	for _, bad := range []struct {
		e    authorityExemption
		want string
	}{
		{authorityExemption{Authority: "tenant:read", Kind: "issued-only"}, "gives no reason"},
		{authorityExemption{Authority: "tenant:read", Kind: "because", Reason: "x"}, `kind "because"`},
		{authorityExemption{Authority: "nothing:here", Kind: "future", Reason: "x"}, "names no declared authority"},
	} {
		wantProblem(t, reconcileAuthorityCatalog(plantedDeclared, scan.Checks, append([]authorityExemption{legit[1]}, bad.e)), bad.want)
	}
	twice := append(append([]authorityExemption(nil), legit...), legit[0])
	wantProblem(t, reconcileAuthorityCatalog(plantedDeclared, scan.Checks, twice), "exempted twice")
}

// Every module is read: a check that lives only in the LAST module is found, and a module
// the walk reaches no Go file in is an error rather than a clean scan.
func TestAuthorityScanCoversEveryModule(t *testing.T) {
	scan := plantedScan(t, map[string]string{"backend/services/last/r.go": `package last

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
)

func f(ctx context.Context) error { return auth.Authorize(ctx, auth.TenantRead) }
`}, "backend/services/last")
	if at := checkedAt(scan, "tenant:read"); len(at) != 1 || !strings.HasPrefix(at[0], "backend/services/last/") {
		t.Errorf("the check in the last module was not found: %v", at)
	}

	root, modules := plantWorkspace(t, nil, "backend/services/empty")
	if _, err := scanAuthorityChecks(root, modules); err == nil || !strings.Contains(err.Error(), "reached no production Go file") {
		t.Errorf("a module with no Go file must fail the scan; got %v", err)
	}
}

// The scan refuses when an enforcement function it seeds from is gone, so a rename in the
// auth package cannot leave it finding no check and reporting every authority unchecked
// for the wrong reason.
func TestAuthorityScanRefusesWithoutItsSeeds(t *testing.T) {
	root, modules := plantWorkspace(t, nil)
	p := filepath.Join(root, "backend", "core", "auth", "authority.go")
	if err := os.WriteFile(p, []byte(strings.Replace(plantedAuth, "func AuthorizeCatalogue(", "func authorizeCatalogue(", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := scanAuthorityChecks(root, modules); err == nil || !strings.Contains(err.Error(), "AuthorizeCatalogue") {
		t.Errorf("a missing enforcement function must fail the scan; got %v", err)
	}
}
