// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

// coreIntentDir is core/intent's source, read rather than imported because the question is about
// its declarations (which constants exist), not their values. The relative path is the workspace
// layout: backend/services/automation/graphql -> backend/core/intent.
const coreIntentDir = "../../../core/intent"

// limitTableEntries parses limits.go and returns each limitFields entry as key -> value expression.
func limitTableEntries(t *testing.T) map[string]ast.Expr {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "limits.go", nil, parser.SkipObjectResolution)
	require.NoError(t, err)
	out := map[string]ast.Expr{}
	ast.Inspect(f, func(n ast.Node) bool {
		v, ok := n.(*ast.ValueSpec)
		if !ok || len(v.Names) != 1 || v.Names[0].Name != "limitFields" {
			return true
		}
		require.Len(t, v.Values, 1, "limitFields must be initialized by one map literal")
		lit, ok := v.Values[0].(*ast.CompositeLit)
		require.True(t, ok, "limitFields must be initialized by a map literal")
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			require.True(t, ok)
			key, err := strconv.Unquote(kv.Key.(*ast.BasicLit).Value)
			require.NoError(t, err)
			out[key] = kv.Value
		}
		return false
	})
	require.NotEmpty(t, out, "premise: limitFields was found in limits.go")
	return out
}

func lowerFirst(s string) string {
	r := []rune(s)
	r[0] = unicode.ToLower(r[0])
	return string(r)
}

// 🔴 A limit is served by reference to its constant and to no other: every value in the table is
// intent.<Name>, and the field is that name with its first letter lowered. A literal, an arithmetic
// expression or another constant's name is refused, because each would answer correctly today and
// disagree with the compiler the day the constant moves.
func TestLimitFieldsServeTheirConstants(t *testing.T) {
	for field, expr := range limitTableEntries(t) {
		sel, ok := expr.(*ast.SelectorExpr)
		require.Truef(t, ok, "limit %s is served as %T, not as a core/intent constant", field, expr)
		pkg, ok := sel.X.(*ast.Ident)
		require.Truef(t, ok && pkg.Name == "intent", "limit %s is not read from core/intent", field)
		require.Equalf(t, field, lowerFirst(sel.Sel.Name), "limit %s serves intent.%s", field, sel.Sel.Name)
	}
}

// intentLimitConstants returns every exported Max*, Min* and *Percent constant core/intent declares.
func intentLimitConstants(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(coreIntentDir)
	require.NoError(t, err, "core/intent is read from the workspace layout")
	var names []string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(coreIntentDir, e.Name()), nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				for _, name := range spec.(*ast.ValueSpec).Names {
					n := name.Name
					if ast.IsExported(n) && (strings.HasPrefix(n, "Max") || strings.HasPrefix(n, "Min") || strings.HasSuffix(n, "Percent")) {
						names = append(names, n)
					}
				}
			}
		}
	}
	require.NotEmpty(t, names, "premise: core/intent declares limits")
	sort.Strings(names)
	return names
}

// Every limit core/intent enforces is served, or named as deliberately not served: a constant added
// to the compiler cannot be forgotten here. The table holds nothing core/intent does not declare.
func TestEveryIntentLimitIsServed(t *testing.T) {
	served := map[string]bool{}
	for field, expr := range limitTableEntries(t) {
		if sel, ok := expr.(*ast.SelectorExpr); ok {
			served[sel.Sel.Name] = true
			continue
		}
		t.Errorf("limit %s is not a selector", field)
	}
	declared := map[string]bool{}
	for _, name := range intentLimitConstants(t) {
		declared[name] = true
		if !served[name] && notServedLimits[name] == "" {
			t.Errorf("core/intent.%s is neither served by automationInfo.limits nor listed in notServedLimits", name)
		}
	}
	for name := range served {
		if !declared[name] {
			t.Errorf("limitFields serves intent.%s, which is not a Max*, Min* or *Percent limit core/intent declares", name)
		}
	}
	for name := range notServedLimits {
		if !declared[name] || served[name] {
			t.Errorf("notServedLimits names %s, which is not an unserved core/intent limit", name)
		}
	}
}

// The SDL's AutomationLimits fields are exactly the table's keys.
func TestTheSchemaServesExactlyTheTable(t *testing.T) {
	block := regexp.MustCompile(`(?s)type AutomationLimits \{(.*?)\n\}`).FindStringSubmatch(SchemaContent)
	require.NotNil(t, block)
	var fields []string
	for _, m := range regexp.MustCompile(`(?m)^    ([a-zA-Z]+): Int!$`).FindAllStringSubmatch(block[1], -1) {
		fields = append(fields, m[1])
	}
	var keys []string
	for k := range limitFields {
		keys = append(keys, k)
	}
	sort.Strings(fields)
	sort.Strings(keys)
	require.Equal(t, keys, fields)
}

// Every field method reads the table by its own name. Served over a table of distinct sentinels,
// each field must answer its own sentinel, so a method that returns a number of its own, or reads
// another field's entry, is caught even when that number happens to equal today's constant.
func TestEveryLimitFieldReadsItsOwnEntry(t *testing.T) {
	sentinels := map[string]int64{}
	i := int64(7001)
	for k := range limitFields {
		sentinels[k] = i
		i += 13
	}
	limits, err := newLimitsResolver(sentinels)
	require.NoError(t, err)

	r := &sentinelRoot{SchemaResolver: &SchemaResolver{}, limits: limits}
	resp := gqlcore.MustParseSchema(SchemaContent, r).Exec(reader("acme", auth.IntentRead), infoQuery, "", nil)
	require.Empty(t, resp.Errors)
	var out infoAnswer
	require.NoError(t, json.Unmarshal(resp.Data, &out))
	require.Equal(t, sentinels, out.AutomationInfo.Limits)
}

// A value GraphQL's Int cannot carry is an error, not a truncated answer; a missing entry is an
// error, not a zero.
func TestALimitThatCannotBeServedFailsLoudly(t *testing.T) {
	_, err := newLimitsResolver(map[string]int64{"maxChunkBytes": 1 << 40})
	require.Error(t, err)
	empty, err := newLimitsResolver(map[string]int64{})
	require.NoError(t, err)
	_, err = empty.MaxChunkBytes()
	require.ErrorIs(t, err, errMissingLimit)
}

// sentinelRoot serves automationInfo over an injected limits resolver; the rest of the plane is
// the real root's, so the schema still parses against it.
type sentinelRoot struct {
	*SchemaResolver
	limits *LimitsResolver
}

func (s *sentinelRoot) AutomationInfo(context.Context) (*AutomationInfoResolver, error) {
	return &AutomationInfoResolver{compilerBuild: "sentinel", limits: s.limits}, nil
}
