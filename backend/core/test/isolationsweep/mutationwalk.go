// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package isolationsweep

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	graphql "github.com/graph-gophers/graphql-go"
)

// WalkConfig is one mutation walk: one caller, every mutation one schema serves.
type WalkConfig struct {
	// Schema is the service's served schema, parsed with its real root resolver.
	Schema *gqlcore.Schema
	// Caller is the request context of the caller whose write surface is walked, built as
	// the transports build it (tenant + verified claims), with any providers the resolvers
	// need.
	Caller context.Context
	// Probe fills every String and ID-like argument, as in Run. Aim it at a row that
	// exists, so a resolver that looks its target up before its gate reaches the gate.
	Probe string
	// Literals is as in Run: a GraphQL literal for an argument or input field, by name.
	Literals map[string]string
	// Documents replaces the generated documents of a mutation, by field name, with one
	// written by hand: for a resolver that validates its input before its gate, where no
	// generated value gets past the validation and the walk would otherwise report the
	// write as reachable. A name the schema does not serve as a mutation fails the walk.
	Documents map[string]string
	// RefusalCodes names extensions codes, beyond FORBIDDEN, that a service answers for a
	// caller refused by who it is rather than by an authority it lacks (a write only a
	// person may make), each with the reason. A listed code no walked mutation answered
	// fails the walk, so the list cannot outlive the refusal it excuses.
	RefusalCodes map[string]string
}

// MutationWalk calls every mutation cfg.Schema declares as cfg.Caller, and returns the
// names of the mutations that caller was NOT refused, sorted: the writes it can reach. It
// is the judge of a machine caller's write surface, generated from the served schema the
// same way Run is, so a mutation added later is walked the moment it is served and nobody
// has to remember to list it.
//
// Each mutation is called with the documents Run builds for it — its required arguments,
// and "(all arguments)" when it has an optional one — so a gate that only an optional
// argument reaches is walked too, unless cfg.Documents replaces them. A mutation counts as
// refused only when the call answered an authorization refusal AT THE MUTATION'S OWN
// FIELD: auth.ErrForbidden (which includes the scope refusal) or auth.ErrUnauthenticated
// in the resolver error's chain, the FORBIDDEN code, or a code in cfg.RefusalCodes. A
// refusal deeper in the selection is a nested field refusing to be read after the write
// already ran, so it does not count; every other answer — data, a validation refusal, a
// missing row, a panic — means the resolver got past its gate, or never had one, and the
// write is reachable. A mutation is reachable when any of its documents reached it.
//
// 🔴 A DOCUMENT THE SERVER NEVER EXECUTED FAILS THE WALK. An error with no path is a
// request the schema refused before any resolver ran (a literal of the wrong type, an
// unknown field); a walk that counted it either way would be reporting on a call it
// never made. Fix the literal, the document, or the generator.
func MutationWalk(t Reporter, cfg WalkConfig) []string {
	t.Helper()
	if cfg.Schema == nil || cfg.Caller == nil || cfg.Probe == "" {
		t.Fatalf("isolationsweep: a mutation walk needs a schema, a caller and a probe")
	}
	ops, err := operations(cfg.Schema.Inspect(), placeholder, cfg.Literals, nil)
	if err != nil {
		t.Fatalf("isolationsweep: %v", err)
	}
	served := map[string]bool{}
	for _, op := range ops {
		if op.kind == "mutation" {
			served[mutationField(op.name)] = true
		}
	}
	if len(served) == 0 {
		t.Fatalf("isolationsweep: the schema declares no mutations, so the walk reached nothing")
	}
	for name := range cfg.Documents {
		if !served[name] {
			t.Errorf("isolationsweep: a hand-written document for %s, which the schema does not serve as a mutation", name)
		}
	}
	for code, reason := range cfg.RefusalCodes {
		if strings.TrimSpace(reason) == "" {
			t.Errorf("isolationsweep: refusal code %s is listed with no reason", code)
		}
	}
	calls := make([]operation, 0, len(ops))
	for _, op := range ops {
		if op.kind != "mutation" {
			continue
		}
		if _, replaced := cfg.Documents[mutationField(op.name)]; !replaced {
			calls = append(calls, op)
		}
	}
	written := make([]string, 0, len(cfg.Documents))
	for name := range cfg.Documents {
		if served[name] {
			written = append(written, name)
		}
	}
	sort.Strings(written)
	for _, name := range written {
		calls = append(calls, operation{kind: "mutation", name: "mutation " + name + " (hand-written)", document: cfg.Documents[name]})
	}
	reached := map[string]bool{}
	answered := map[string]bool{}
	for _, op := range calls {
		field := mutationField(op.name)
		resp := cfg.Schema.Exec(cfg.Caller, op.with(cfg.Probe), "", nil)
		verdict, detail := judgeWrite(resp, field, cfg.RefusalCodes)
		switch verdict {
		case writeUnexecuted:
			t.Errorf("isolationsweep: %s was never executed (%s); the walk cannot say whether it is refused", op.name, detail)
		case writeReached:
			reached[field] = true
		default:
			answered[detail] = true
		}
	}
	for code := range cfg.RefusalCodes {
		if !answered[code] {
			t.Errorf("isolationsweep: stale refusal code %s: no walked mutation answered it; remove it", code)
		}
	}
	out := make([]string, 0, len(reached))
	for name := range reached {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// mutationField is the root field an operation name ("mutation x (all arguments)") calls.
func mutationField(name string) string {
	name = strings.TrimPrefix(name, "mutation ")
	if i := strings.IndexByte(name, ' '); i >= 0 {
		name = name[:i]
	}
	return name
}

type writeVerdict int

const (
	writeRefused writeVerdict = iota
	writeReached
	writeUnexecuted
)

// judgeWrite classifies one mutation answer; see MutationWalk for the rule. For a
// refusal, detail is the code it answered with ("" when it carried none).
func judgeWrite(resp *graphql.Response, field string, refusalCodes map[string]string) (writeVerdict, string) {
	if resp == nil {
		return writeUnexecuted, "no response"
	}
	for _, e := range resp.Errors {
		if len(e.Path) == 0 {
			return writeUnexecuted, e.Message
		}
	}
	for _, e := range resp.Errors {
		if len(e.Path) != 1 || e.Path[0] != field {
			continue
		}
		code, _ := e.Extensions["code"].(string)
		if isRefusal(e.ResolverError) || code == gqlcore.CodeForbidden {
			return writeRefused, code
		}
		if _, listed := refusalCodes[code]; listed && code != "" {
			return writeRefused, code
		}
	}
	return writeReached, ""
}

func isRefusal(err error) bool {
	return err != nil && (errors.Is(err, auth.ErrForbidden) || errors.Is(err, auth.ErrUnauthenticated))
}
