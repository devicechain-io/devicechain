// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package isolationsweep

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
)

const walkSDL = `
	schema { query: Query mutation: Mutation }
	type Query { ping: String }
	type Mutation {
		open(token: String!): Boolean!
		closed(token: String!): Boolean!
		wrapped(token: String!): Boolean!
		invalid(token: String!): Boolean!
		optionalDoor(token: String!, force: Boolean): Boolean!
		nested(token: String!): Thing!
		personOnly(token: String!): Boolean!
		validated(token: String!): Boolean!
	}
	type Thing { secret: String }
`

// walkRoot gates each mutation a different way. Each comment says what the walk must
// report for a service token holding device:read alone.
type walkRoot struct{}

type tokenArgs struct{ Token string }

func (walkRoot) Ping() *string { return nil }

// reached: device:read is held.
func (walkRoot) Open(ctx context.Context, _ tokenArgs) (bool, error) {
	return true, auth.Authorize(ctx, auth.DeviceRead)
}

// refused: device:write is not held.
func (walkRoot) Closed(ctx context.Context, _ tokenArgs) (bool, error) {
	return true, auth.Authorize(ctx, auth.DeviceWrite)
}

// refused: the refusal is wrapped, as nearly every service returns one.
func (walkRoot) Wrapped(ctx context.Context, _ tokenArgs) (bool, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return false, fmt.Errorf("rename: %w", err)
	}
	return true, nil
}

// reached: it refuses the value before it looks at the caller, so the caller got past the
// point where it should have been stopped.
func (walkRoot) Invalid(ctx context.Context, _ tokenArgs) (bool, error) {
	return false, errors.New("token is not valid")
}

// reached, but only through the optional argument: the gate is skipped when force is set.
func (walkRoot) OptionalDoor(ctx context.Context, args struct {
	Token string
	Force *bool
}) (bool, error) {
	if args.Force != nil && *args.Force {
		return true, nil
	}
	return false, auth.Authorize(ctx, auth.DeviceWrite)
}

// reached: the write lands; only the field selected under it refuses to be read.
func (walkRoot) Nested(ctx context.Context, _ tokenArgs) (thingResolver, error) {
	return thingResolver{}, auth.Authorize(ctx, auth.DeviceRead)
}

// refused only when PERSON_ONLY is listed as a refusal code: it turns a service token away
// by what it is, with a code of its own.
func (walkRoot) PersonOnly(ctx context.Context, _ tokenArgs) (bool, error) {
	if claims, ok := auth.ClaimsFromContext(ctx); ok && claims.TokenType == auth.TokenTypeService {
		return false, personOnly{}
	}
	return true, nil
}

type personOnly struct{}

func (personOnly) Error() string              { return "a person must do this" }
func (personOnly) Extensions() map[string]any { return map[string]any{"code": "PERSON_ONLY"} }

// reached with a generated document, which fails its validation before its gate; refused
// with a hand-written one that passes it.
func (walkRoot) Validated(ctx context.Context, args tokenArgs) (bool, error) {
	if args.Token != "well-formed" {
		return false, errors.New("token is not well formed")
	}
	return true, auth.Authorize(ctx, auth.DeviceWrite)
}

type thingResolver struct{}

func (thingResolver) Secret(ctx context.Context) (*string, error) {
	return nil, auth.Authorize(ctx, auth.DeviceWrite)
}

func walkCaller(authorities ...auth.Authority) context.Context {
	held := make([]string, 0, len(authorities))
	for _, a := range authorities {
		held = append(held, string(a))
	}
	ctx := core.WithTenant(context.Background(), "t")
	return auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Tenant: "t",
		Username: "walker", Authorities: held})
}

var walkRefusals = map[string]string{"PERSON_ONLY": "only a person may do this"}

var walkDocuments = map[string]string{"validated": `mutation { validated(token: "well-formed") }`}

func walkRecorded(cfg WalkConfig) (rec *recorder, out []string) {
	rec = &recorder{}
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(fatal); !ok {
				panic(p)
			}
		}
	}()
	cfg.Schema = gqlcore.MustParseSchema(walkSDL, &walkRoot{})
	if cfg.Probe == "" {
		cfg.Probe = "probe"
	}
	out = MutationWalk(rec, cfg)
	return rec, out
}

func clean(t *testing.T, rec *recorder) {
	t.Helper()
	if len(rec.errors)+len(rec.fatals) > 0 {
		t.Fatalf("walk reported %v %v", rec.errors, rec.fatals)
	}
}

func reachedIs(t *testing.T, out []string, want ...string) {
	t.Helper()
	if strings.Join(out, ",") != strings.Join(want, ",") {
		t.Fatalf("reached %v, want %v", out, want)
	}
}

// The walk names exactly the writes the caller gets past: a gate it satisfies, a resolver
// that fails before its gate, a gate an optional argument skips, and a write whose nested
// field refuses — but not a plain or a wrapped refusal, a listed refusal code, or a
// validate-first write given a document that passes its validation.
func TestMutationWalkNamesEveryReachableWrite(t *testing.T) {
	rec, out := walkRecorded(WalkConfig{Caller: walkCaller(auth.DeviceRead), RefusalCodes: walkRefusals, Documents: walkDocuments})
	clean(t, rec)
	reachedIs(t, out, "invalid", "nested", "open", "optionalDoor")
}

// Without the configuration, the listed code and the validate-first write both count as
// reached: neither is excused by the walk on its own.
func TestMutationWalkExcusesNothingUnconfigured(t *testing.T) {
	rec, out := walkRecorded(WalkConfig{Caller: walkCaller(auth.DeviceRead)})
	clean(t, rec)
	reachedIs(t, out, "invalid", "nested", "open", "optionalDoor", "personOnly", "validated")
}

// The negative control of the judge itself: with the authority every gate asks for, every
// gate opens, so "refused" above was the gate answering and not the walk failing to tell.
func TestMutationWalkReachesEveryGateForACallerHoldingIt(t *testing.T) {
	ctx := walkCaller(auth.DeviceRead, auth.DeviceWrite)
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.TokenType = auth.TokenTypeAccess // a person, whom personOnly admits
	rec, out := walkRecorded(WalkConfig{Caller: ctx, Documents: walkDocuments})
	clean(t, rec)
	reachedIs(t, out, "closed", "invalid", "nested", "open", "optionalDoor", "personOnly", "validated", "wrapped")
}

// A document the schema refuses before any resolver runs is a call the walk never made, and
// it must say so rather than count it as refused or reached.
func TestMutationWalkFailsOnADocumentItNeverExecuted(t *testing.T) {
	rec, _ := walkRecorded(WalkConfig{Caller: walkCaller(auth.DeviceRead), Literals: map[string]string{"token": "5"}})
	if !strings.Contains(strings.Join(rec.errors, " | "), "never executed") {
		t.Fatalf("a document refused by validation passed the walk: %v", rec.errors)
	}
}

// Configuration that names nothing real fails: a document for a mutation the schema does not
// serve, a refusal code no mutation answered, and a code listed with no reason.
func TestMutationWalkFailsOnStaleConfiguration(t *testing.T) {
	rec, _ := walkRecorded(WalkConfig{Caller: walkCaller(auth.DeviceRead),
		Documents:    map[string]string{"retired": `mutation { open(token: "x") }`},
		RefusalCodes: map[string]string{"NEVER_ANSWERED": "a code nothing answers", "PERSON_ONLY": " "}})
	all := strings.Join(rec.errors, " | ")
	for _, want := range []string{"does not serve as a mutation", "stale refusal code NEVER_ANSWERED", "PERSON_ONLY is listed with no reason"} {
		if !strings.Contains(all, want) {
			t.Errorf("stale configuration passed the walk without %q: %v", want, rec.errors)
		}
	}
}

// With no caller claims every gate answers unauthenticated, which is a refusal.
func TestMutationWalkCountsUnauthenticatedAsRefused(t *testing.T) {
	rec, out := walkRecorded(WalkConfig{Caller: core.WithTenant(context.Background(), "t"), Documents: walkDocuments})
	clean(t, rec)
	reachedIs(t, out, "invalid", "optionalDoor", "personOnly")
}
