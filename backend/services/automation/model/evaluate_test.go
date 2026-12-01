// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

func cacheCtx(tenant string) context.Context { return core.WithTenant(context.Background(), tenant) }

// The readiness cache asks at most once per tenant per lifetime, keeps "no answer" only briefly,
// and never turns it into an answer.
func TestTheReadinessCacheAsksOncePerTenantPerLifetime(t *testing.T) {
	fl := newFleet()
	now := time.Unix(1_700_000_000, 0)
	c := &ReadinessCache{Now: func() time.Time { return now }}
	get := func(tenant string) (*bool, string) { return c.Get(cacheCtx(tenant), tenant, fl) }

	for i := 0; i < 5; i++ {
		ready, code := get(tenantA)
		require.Equal(t, ptr(true), ready)
		require.Empty(t, code)
	}
	require.Equal(t, 1, fl.count(opReadiness))

	// Another tenant has its own answer.
	ready, _ := get(tenantB)
	require.Equal(t, ptr(true), ready)
	require.Equal(t, 2, fl.count(opReadiness))

	// A true is reused to the end of its ten minutes and asked again after it.
	fl.set(func(f *fleet) { f.ready = ptr(false) })
	now = now.Add(ReadinessTTL - time.Second)
	ready, _ = get(tenantA)
	require.Equal(t, ptr(true), ready, "still the cached answer")
	now = now.Add(2 * time.Second)
	ready, code := get(tenantA)
	require.Equal(t, ptr(false), ready)
	require.Empty(t, code)

	// 🔴 A FALSE IS KEPT FOR ONE MINUTE, NOT TEN. It is an answer, so it is reused inside its
	// lifetime; but a tenant activated a moment after it was asked about must stop reading
	// NOT_ACTIVATED within about a minute, so the false is asked again as soon as that has passed.
	require.Equal(t, time.Minute, ReadinessFalseTTL)
	require.Equal(t, 10*time.Minute, ReadinessTTL)
	require.Equal(t, 30*time.Second, ReadinessUnknownTTL)
	asked := fl.count(opReadiness)
	now = now.Add(ReadinessFalseTTL - time.Second)
	ready, _ = get(tenantA)
	require.Equal(t, ptr(false), ready)
	require.Equal(t, asked, fl.count(opReadiness), "a false is reused inside its lifetime")
	fl.set(func(f *fleet) { f.ready = ptr(true) })
	now = now.Add(2 * time.Second)
	ready, code = get(tenantA)
	require.Equal(t, ptr(true), ready, "an activated tenant is seen as soon as the false has expired")
	require.Empty(t, code)
	require.Equal(t, asked+1, fl.count(opReadiness))
	// Back to false for what follows, asked afresh.
	fl.set(func(f *fleet) { f.ready = ptr(false) })
	now = now.Add(ReadinessTTL + time.Second)
	ready, _ = get(tenantA)
	require.Equal(t, ptr(false), ready)

	// The caller's copy is its own: changing it changes nothing kept.
	*ready = true
	ready, _ = get(tenantA)
	require.Equal(t, ptr(false), ready)

	// No answer is kept only for the short lifetime, and is nil with its sentinel every time.
	now = now.Add(time.Hour)
	for _, tc := range []struct {
		code string
		set  func(f *fleet)
	}{
		{FailReadinessUnknown, func(f *fleet) { f.ready = nil }},
		{SeamBusy, func(f *fleet) { f.fail[opReadiness] = &SeamError{Code: SeamBusy} }},
		{SeamTimeout, func(f *fleet) { f.fail[opReadiness] = &SeamError{Code: SeamTimeout} }},
		{FailSeamUnserved, func(f *fleet) { f.fail[opReadiness] = fmt.Errorf("old pod: %w", ErrSeamUnserved) }},
		{FailNoAnswer, func(f *fleet) { f.fail[opReadiness] = errors.New("connection refused") }},
	} {
		fl.set(func(f *fleet) { f.ready = ptr(true); delete(f.fail, opReadiness); tc.set(f) })
		asked = fl.count(opReadiness)
		for i := 0; i < 3; i++ {
			ready, code = get(tenantA)
			require.Nil(t, ready, tc.code)
			require.Equal(t, tc.code, code)
		}
		require.Equal(t, asked+1, fl.count(opReadiness), "%s: fifty due intents do not repeat a call that just failed", tc.code)
		now = now.Add(ReadinessUnknownTTL + time.Second)
	}
	// Recovery is seen as soon as the short lifetime has passed.
	fl.set(func(f *fleet) { f.ready = ptr(true); delete(f.fail, opReadiness) })
	ready, code = get(tenantA)
	require.Equal(t, ptr(true), ready)
	require.Empty(t, code)
}

// Two workers evaluating one tenant share one call: the second waits for the first's answer
// instead of asking, and gives up with its own context.
func TestTheReadinessCacheSharesOneCallInFlight(t *testing.T) {
	fl := newFleet()
	c := NewReadinessCache()
	var second atomic.Value
	fl.set(func(f *fleet) {
		f.hook[opReadiness] = func(context.Context) {
			// While the first call is in flight, a second caller arrives and runs out of patience.
			ctx, cancel := context.WithTimeout(cacheCtx(tenantA), 30*time.Millisecond)
			defer cancel()
			f.set(func(f *fleet) { delete(f.hook, opReadiness) })
			_, code := c.Get(ctx, tenantA, f)
			second.Store(code)
		}
	})
	ready, code := c.Get(cacheCtx(tenantA), tenantA, fl)
	require.Equal(t, ptr(true), ready)
	require.Empty(t, code)
	require.Equal(t, FailDeadline, second.Load(), "the waiter gave up on its own context")
	require.Equal(t, 1, fl.count(opReadiness), "and did not ask for itself while a call was in flight")

	// A caller whose own context ended leaves nothing behind: the next caller asks.
	c = NewReadinessCache()
	ctx, cancel := context.WithCancel(cacheCtx(tenantA))
	fl.set(func(f *fleet) { f.hook[opReadiness] = func(context.Context) { cancel() } })
	ready, _ = c.Get(ctx, tenantA, fl)
	require.Nil(t, ready)
	fl.set(func(f *fleet) { delete(f.hook, opReadiness) })
	ready, _ = c.Get(cacheCtx(tenantA), tenantA, fl)
	require.Equal(t, ptr(true), ready, "a cancelled caller's failure is not the tenant's answer")
}

// failureCode names a failure by its identity and never by its text.
func TestAFailureIsNamedByItsIdentity(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&SeamError{Code: SeamBusy, Message: canary}, SeamBusy},
		{fmt.Errorf("wrapped: %w", &SeamError{Code: SeamTimeout, Message: canary}), SeamTimeout},
		{&SeamError{Code: "SOMETHING_ELSE", Message: canary}, FailNoAnswer},
		{fmt.Errorf("%s: %w", canary, ErrSeamUnserved), FailSeamUnserved},
		{fmt.Errorf("%s: %w", canary, ErrSeamPageTooLarge), FailPageTooLarge},
		{context.DeadlineExceeded, FailDeadline},
		{fmt.Errorf("%s: %w", canary, context.Canceled), FailDeadline},
		{errors.New(canary), FailNoAnswer},
		{errors.New("SEAM_BUSY"), FailNoAnswer},
	} {
		require.Equal(t, tc.want, failureCode(tc.err), "%v", tc.err)
	}
}

// actingWrites lists every place src (a Go source file's text) writes what only an acting intent
// would hold: a plan's operation reference, or the ACTIVE mode or lifecycle as a value. Reading
// either (a switch case, a comparison, a query's filter list) is not a write.
func actingWrites(t *testing.T, name, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	require.NoError(t, err)
	var found []string
	flag := func(n ast.Node, what string) {
		found = append(found, fmt.Sprintf("%s: %s", fset.Position(n.Pos()), what))
	}
	isActive := func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.SelectorExpr:
			return x.Sel.Name == "ModeActive" || x.Sel.Name == "LifecycleActive"
		case *ast.BasicLit:
			return x.Value == `"ACTIVE"`
		case *ast.CallExpr:
			// string(intent.LifecycleActive)
			if len(x.Args) == 1 {
				if sel, ok := x.Args[0].(*ast.SelectorExpr); ok {
					return sel.Sel.Name == "ModeActive" || sel.Sel.Name == "LifecycleActive"
				}
			}
		}
		return false
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.KeyValueExpr:
			key := ""
			switch k := n.Key.(type) {
			case *ast.Ident:
				key = k.Name
			case *ast.BasicLit:
				key = strings.Trim(k.Value, `"`)
			}
			switch {
			case key == "OperationRef" || key == "operation_ref":
				flag(n, "writes an operation reference")
			case (key == "Mode" || key == "mode" || key == "Lifecycle" || key == "lifecycle") && isActive(n.Value):
				flag(n, "writes ACTIVE")
			}
		case *ast.AssignStmt:
			for i, lhs := range n.Lhs {
				sel, ok := lhs.(*ast.SelectorExpr)
				if !ok {
					continue
				}
				switch {
				case sel.Sel.Name == "OperationRef":
					flag(n, "assigns an operation reference")
				case (sel.Sel.Name == "Mode" || sel.Sel.Name == "Lifecycle") && i < len(n.Rhs) && isActive(n.Rhs[i]):
					flag(n, "assigns ACTIVE")
				}
			}
		case *ast.BasicLit:
			if strings.Contains(n.Value, "operation_ref") && strings.Contains(strings.ToUpper(n.Value), "SET ") {
				flag(n, "writes operation_ref in SQL")
			}
		}
		return true
	})
	return found
}

// 🔴 NOTHING IN THIS AREA WRITES AN ACTING INTENT. No source file of the area sets a plan's
// operation reference, or writes the ACTIVE mode or lifecycle; a plan's mode comes from
// intent.PlanMode, which refuses ACTIVE while intent.ActivationServed is false. The control is the
// same check over sources that do write them.
func TestNoCodeWritesAnActingIntent(t *testing.T) {
	require.False(t, intent.ActivationServed)
	_, err := intent.PlanMode(intent.LifecycleActive)
	require.ErrorIs(t, err, intent.ErrActivationNotServed)

	scanned := 0
	require.NoError(t, filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		require.NoError(t, err)
		scanned++
		require.Empty(t, actingWrites(t, path, string(src)), path)
		return nil
	}))
	require.Greater(t, scanned, 20, "the scan read the area's sources")

	for name, src := range map[string]string{
		"a plan with an operation reference": `package x
func f() { _ = IntentPlan{OperationRef: sql.NullString{String: "op-1", Valid: true}} }`,
		"an assigned operation reference": `package x
func f(p *IntentPlan) { p.OperationRef = ref }`,
		"an update map with the column": `package x
func f() { _ = map[string]any{"operation_ref": "op-1"} }`,
		"a raw update of the column": `package x
func f() { exec("UPDATE intent_plans SET operation_ref = ?") }`,
		"a plan in the ACTIVE mode": `package x
func f() { _ = IntentPlan{Mode: intent.ModeActive} }`,
		"an assigned ACTIVE mode": `package x
func f(p *IntentPlan) { p.Mode = "ACTIVE" }`,
		"an intent written ACTIVE": `package x
func f() { _ = map[string]any{"lifecycle": string(intent.LifecycleActive)} }`,
		"an intent assigned ACTIVE": `package x
func f(in *Intent) { in.Lifecycle = string(intent.LifecycleActive) }`,
	} {
		require.NotEmpty(t, actingWrites(t, "planted.go", src), "control: %s was not seen", name)
	}
	// And reading the vocabulary is not a write.
	require.Empty(t, actingWrites(t, "reads.go", `package x
func f(l intent.Lifecycle) bool {
	switch l {
	case intent.LifecycleShadow, intent.LifecycleActive:
		return true
	}
	return l == intent.LifecycleActive || mode == intent.ModeActive
}`))
}

// 🔴 EVERY SENTINEL IS IN ITS VOCABULARY. FailureCodes and DiscardCodes are what the evaluation
// counter's code label is created from, at zero, at start; a sentinel declared and not listed
// would be filed as "other" and the series naming it would never exist. Read from the source: every
// Fail* constant and both seam refusal codes are failure codes, every Discard* constant is a
// discard code, the two lists share nothing, and nothing is listed twice.
func TestEverySentinelIsListed(t *testing.T) {
	declared := func(file, prefix string) []string {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		require.NoError(t, err)
		var out []string
		for _, d := range f.Decls {
			gen, ok := d.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, sp := range gen.Specs {
				vs := sp.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if !strings.HasPrefix(n.Name, prefix) || i >= len(vs.Values) {
						continue
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					require.True(t, ok, "%s is not a string literal", n.Name)
					out = append(out, strings.Trim(lit.Value, `"`))
				}
			}
		}
		return out
	}
	fails := declared("evaluate.go", "Fail")
	require.Len(t, fails, 8, "the Fail* sentinels were not read")
	require.ElementsMatch(t, append(fails, SeamBusy, SeamTimeout), FailureCodes())
	discards := declared("evaluate.go", "Discard")
	require.Len(t, discards, 4, "the Discard* sentinels were not read")
	require.ElementsMatch(t, discards, DiscardCodes())
	seam := declared("seam.go", "Seam")
	require.ElementsMatch(t, []string{SeamBusy, SeamTimeout}, seam)

	seen := map[string]bool{}
	for _, c := range append(FailureCodes(), DiscardCodes()...) {
		require.False(t, seen[c], "%s is listed twice", c)
		seen[c] = true
	}
	// failureCode answers only from the vocabulary.
	for _, err := range []error{context.DeadlineExceeded, context.Canceled, &SeamError{Code: SeamBusy}, &SeamError{Code: SeamTimeout},
		ErrSeamUnserved, ErrSeamPageTooLarge, errors.New("anything else")} {
		require.Contains(t, FailureCodes(), failureCode(err))
	}
}
