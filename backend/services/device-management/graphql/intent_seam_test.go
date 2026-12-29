// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/golang-jwt/jwt/v5"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func seamClaims(subject string, tokenType string, authorities ...auth.Authority) *auth.Claims {
	c := &auth.Claims{TokenType: tokenType, Tenant: "acme", Username: subject}
	c.Subject = subject
	for _, a := range authorities {
		c.Authorities = append(c.Authorities, string(a))
	}
	return c
}

// The observation seam answers the automation area's own service token and nobody else: not a
// person, whatever they hold; not a scoped member; not an agent; not any other service.
func TestTheSeamAnswersOnlyTheAutomationService(t *testing.T) {
	automation := seamClaims("automation", auth.TokenTypeService, auth.DeviceRead)
	scoped := seamClaims("automation", auth.TokenTypeService, auth.DeviceRead)
	scoped.ScopeAnchors = []string{"customer:acme-east"}
	agent := seamClaims("automation", auth.TokenTypeService, auth.DeviceRead)
	agent.Audience = jwt.ClaimStrings{"https://mcp.example.invalid"}
	cases := map[string]struct {
		claims *auth.Claims
		ok     bool
	}{
		"the automation service":                     {automation, true},
		"the automation service without device:read": {seamClaims("automation", auth.TokenTypeService, auth.TenantRead), false},
		"a person holding every authority":           {seamClaims("automation", auth.TokenTypeAccess, auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate), false},
		"a scoped caller":                            {scoped, false},
		"an agent-origin token":                      {agent, false},
		"device-management's own service":            {seamClaims("device-management", auth.TokenTypeService, auth.DeviceRead), false},
		"event-processing":                           {seamClaims("event-processing", auth.TokenTypeService, auth.DeviceRead), false},
		"a service with no subject":                  {seamClaims("", auth.TokenTypeService, auth.DeviceRead), false},
		"a near-miss subject":                        {seamClaims("automation ", auth.TokenTypeService, auth.DeviceRead), false},
		"the area name in another letter case":       {seamClaims("Automation", auth.TokenTypeService, auth.DeviceRead), false},
	}
	r := &SchemaResolver{}
	for name, tc := range cases {
		ctx := auth.WithClaims(core.WithTenant(context.Background(), "acme"), tc.claims)
		err := intentSeamCaller(ctx)
		if tc.ok != (err == nil) {
			t.Errorf("%s: guard = %v, want allowed %v", name, err, tc.ok)
		}
		if tc.ok {
			continue
		}
		// Every resolver refuses before it reaches the model (the resolver has none here, so
		// reaching it would panic rather than pass).
		calls := map[string]func() error{
			"configurationKeyStateCounts": func() error {
				_, err := r.ConfigurationKeyStateCounts(ctx, struct {
					Spec             string
					IntentVersion    int32
					ObservationBound int32
				}{`{}`, 1, 10000})
				return err
			},
			"configurationKeyStateDigest": func() error {
				_, err := r.ConfigurationKeyStateDigest(ctx, struct {
					Target           IntentSeamTargetInput
					Key              string
					ObservationBound *int32
				}{IntentSeamTargetInput{"g", 1}, "dim", nil})
				return err
			},
			"configurationKeyState": func() error {
				_, err := r.ConfigurationKeyState(ctx, struct {
					Target  IntentSeamTargetInput
					Key     string
					AfterId *string
					Limit   int32
				}{IntentSeamTargetInput{"g", 1}, "dim", nil, 10})
				return err
			},
			"groupTargetsIntersect": func() error {
				_, err := r.GroupTargetsIntersect(ctx, struct {
					A IntentSeamTargetInput
					B IntentSeamTargetInput
				}{IntentSeamTargetInput{"g", 1}, IntentSeamTargetInput{"h", 1}})
				return err
			},
			"previewIntentExecution": func() error {
				_, err := r.PreviewIntentExecution(ctx, executionArgs{})
				return err
			},
			"offerIntentExecution": func() error {
				_, err := r.OfferIntentExecution(ctx, struct{ Input IntentExecutionOfferInput }{})
				return err
			},
			"runIntentWave": func() error {
				_, err := r.RunIntentWave(ctx, struct {
					PermitId string
					StopCode *string
				}{PermitId: "1"})
				return err
			},
			"withdrawIntentPermits": func() error {
				_, err := r.WithdrawIntentPermits(ctx, struct{ PermitIds []string }{[]string{"1"}})
				return err
			},
			"inspectOutcomeTarget": func() error {
				_, err := r.InspectOutcomeTarget(ctx, struct{ Spec string }{})
				return err
			},
			"outcomePermits": func() error {
				_, err := r.OutcomePermits(ctx, struct{ After string }{})
				return err
			},
			"intentPermits": func() error {
				_, err := r.IntentPermits(ctx)
				return err
			},
			"previewIntentBulkChange": func() error {
				_, err := r.PreviewIntentBulkChange(ctx, struct {
					Kind         string
					ConfigSet    FleetConfigSetInput
					DeviceTokens []string
				}{"config.set", FleetConfigSetInput{Key: "dim"}, []string{"d1"}})
				return err
			},
			"bulkChangeGranteeStanding": func() error {
				_, err := r.BulkChangeGranteeStanding(ctx, struct{ Principal string }{"alice@example.com"})
				return err
			},
			"intentBulkChangeReadiness": func() error {
				_, err := r.IntentBulkChangeReadiness(ctx)
				return err
			},
		}
		for op, call := range calls {
			if err := call(); err == nil {
				t.Errorf("%s: %s answered", name, op)
			}
		}
	}
	if err := intentSeamCaller(context.Background()); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("no claims = %v; want ErrUnauthenticated", err)
	}
}

// The seam answers every area-bound caller, and that list is exactly the automation area. A new
// area-bound caller fails here until someone decides whether the seam answers it too: the guard
// takes its subjects from the list, so joining the list would otherwise open the seam to it.
func TestTheSeamsCallersAreExactlyTheAutomationArea(t *testing.T) {
	if got := auth.AreaBoundCallerNames(); !slices.Equal(got, []string{"automation"}) {
		t.Fatalf("area-bound callers = %v; the observation seam answers each of them, so decide whether it "+
			"should answer the new one before changing this test", got)
	}
}

func TestObserveOutcomesServiceOnly(t *testing.T) {
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, kind := range []string{auth.TokenTypeAccess, auth.TokenTypeService} {
		ctx := auth.WithClaims(core.WithTenant(t.Context(), "acme"), seamClaims("automation", kind, auth.DeviceRead))
		res := s.Exec(ctx, `{ observeOutcomes(request: "{}") }`, "", nil)
		require.Len(t, res.Errors, 1)
		want := auth.ErrForbidden.Error()
		if kind == auth.TokenTypeService {
			want = "invalid outcome batch"
		}
		require.Equal(t, want, res.Errors[0].Message)
	}
}

func TestOutcomeOfferServiceOnly(t *testing.T) {
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	ctx := context.WithValue(core.WithTenant(t.Context(), "acme"), util.ContextApiKey, &model.Api{})
	for op, code := range map[string]string{
		`offerOutcomeExecution(request: "{}") { state termsDigest }`: model.IntentExecutionUnavailable,
		`revokeOutcomeOffer(reviewDigest: "")`:                       "INVALID_REVIEW",

		`confirmOutcomePermit(permitId: "7", reviewDigest: "r", termsDigest: "t", reason: "UNKNOWN")`: model.FleetCodeInvalidRequest,
	} {
		for _, kind := range []string{auth.TokenTypeAccess, auth.TokenTypeService} {
			res := s.Exec(auth.WithClaims(ctx, seamClaims("automation", kind, auth.DeviceRead)), "mutation { "+op+" }", "", nil)
			require.Len(t, res.Errors, 1)
			if kind == auth.TokenTypeAccess {
				require.Equal(t, auth.ErrForbidden.Error(), res.Errors[0].Message)
			} else {
				require.Equal(t, code, res.Errors[0].Extensions["code"])
			}
		}
	}
}
