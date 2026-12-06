// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package selector

import (
	"fmt"
	"strings"
	"sync"

	"github.com/devicechain-io/dc-microservice/semantic/capability"
	"github.com/google/cel-go/cel"
	celast "github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/common/operators"
	"github.com/google/cel-go/parser"
)

const (
	MaxSemanticSelectorBytes = 4096

	// Graph conjuncts consume AST budget even though they have no CEL runtime
	// binding. Resolution work will have separate graph and row budgets.
	semanticGraphCallCost uint64 = 8
)

// SemanticSelector holds the authoring literals and normalized facet CEL.
// Area and capability literals are still to be resolved in the tenant context.
type SemanticSelector struct {
	AreaToken      string
	CapabilityTerm string
	Role           capability.Role
	FacetCEL       string
}

var semanticEnvV1 = sync.OnceValues(func() (*cel.Env, error) {
	env, err := Env()
	if err != nil {
		return nil, err
	}
	return env.Extend(
		cel.Function("inArea", cel.Overload("in_area_string", []*cel.Type{cel.StringType}, cel.BoolType)),
		cel.Function("hasCapability", cel.Overload("has_capability_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.BoolType)),
	)
})

// CompileSemanticV1 accepts one positive inArea literal call, at most one
// hasCapability literal call, and optionally the existing lowerable facet
// language, joined at the top level by &&. This environment is only for
// authoring checks and never creates a CEL program.
func CompileSemanticV1(source string) (SemanticSelector, error) {
	if len(source) > MaxSemanticSelectorBytes {
		return SemanticSelector{}, fmt.Errorf("%w: selector exceeds %d bytes", capability.TargetCostExceeded, MaxSemanticSelectorBytes)
	}
	env, err := semanticEnvV1()
	if err != nil {
		return SemanticSelector{}, err
	}
	checked, issues := env.Compile(source)
	if issues != nil && issues.Err() != nil {
		return SemanticSelector{}, fmt.Errorf("%w: %v", capability.InvalidSelector, issues.Err())
	}
	if checked.OutputType() != cel.BoolType {
		return SemanticSelector{}, fmt.Errorf("%w: selector must evaluate to a boolean", capability.InvalidSelector)
	}
	estimate, err := env.EstimateCost(checked, boundedEstimator{})
	if err != nil {
		return SemanticSelector{}, fmt.Errorf("%w: estimate cost: %v", capability.InvalidSelector, err)
	}

	var result SemanticSelector
	var facets []string
	ast := checked.NativeRep()
	lc := &lowerCtx{p: LowerParams{
		MemberType:  "device",
		MemberTable: "_validate_",
		FacetScope:  "_",
		NumericCast: func(col string) string { return col },
	}}
	var graphCost uint64
	for _, conjunct := range semanticConjuncts(nil, ast.Expr()) {
		if conjunct.Kind() == celast.CallKind {
			call := conjunct.AsCall()
			switch call.FunctionName() {
			case "inArea":
				token, _ := stringLiteral(call.Args()[0])
				if result.AreaToken != "" || token == "" {
					return SemanticSelector{}, fmt.Errorf("%w: expected one inArea with a nonempty literal Area token", capability.InvalidSelector)
				}
				result.AreaToken = token
				graphCost += semanticGraphCallCost
				continue
			case "hasCapability":
				term, _ := stringLiteral(call.Args()[0])
				roleText, _ := stringLiteral(call.Args()[1])
				role := capability.Role(roleText)
				if result.CapabilityTerm != "" || term == "" || !role.Valid() {
					return SemanticSelector{}, fmt.Errorf("%w: expected at most one hasCapability with a literal term and setpoint or measure role", capability.InvalidSelector)
				}
				result.CapabilityTerm, result.Role = term, role
				graphCost += semanticGraphCallCost
				continue
			}
		}
		if _, err := lowerExpr(conjunct, lc); err != nil {
			return SemanticSelector{}, fmt.Errorf("%w: %v", capability.InvalidSelector, err)
		}
		facet, err := parser.Unparse(conjunct, ast.SourceInfo())
		if err != nil {
			return SemanticSelector{}, fmt.Errorf("%w: normalize facet: %v", capability.InvalidSelector, err)
		}
		facets = append(facets, facet)
	}
	if result.AreaToken == "" {
		return SemanticSelector{}, fmt.Errorf("%w: missing required inArea conjunct", capability.InvalidSelector)
	}
	if estimate.Max > CostCeiling-graphCost || lc.leaves > MaxSelectorLeaves {
		return SemanticSelector{}, fmt.Errorf("%w: selector exceeds CEL or facet cost ceiling", capability.TargetCostExceeded)
	}
	if len(facets) > 1 {
		for i, facet := range facets {
			facets[i] = "(" + facet + ")"
		}
	}
	result.FacetCEL = strings.Join(facets, " && ")
	return result, nil
}

func semanticConjuncts(dst []celast.Expr, expr celast.Expr) []celast.Expr {
	if expr.Kind() == celast.CallKind && expr.AsCall().FunctionName() == operators.LogicalAnd {
		args := expr.AsCall().Args()
		return semanticConjuncts(semanticConjuncts(dst, args[0]), args[1])
	}
	return append(dst, expr)
}
