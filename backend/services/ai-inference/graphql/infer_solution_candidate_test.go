// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-ai-inference/model"
	aischema "github.com/devicechain-io/dc-ai-inference/schema"
	"github.com/devicechain-io/dc-microservice/aiwire"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/glebarez/sqlite"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The solution door asks for its own function's model, bounds what it sends and gets back, honours
// the same consent, and answers only event-processing.
func TestInferSolutionCandidate(t *testing.T) {
	service := func(subject string) *auth.Claims {
		c := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.AIInfer)}}
		c.Subject = subject
		return c
	}
	person := service("event-processing")
	person.TokenType = auth.TokenTypeAccess
	person.Authorities = []string{"*"}
	for _, tc := range []struct {
		name          string
		claims        *auth.Claims
		promptBytes   int
		configuredCap int
		noConsent     bool
		sentCap       float64
		wantErr       string
	}{
		{name: "served, output capped", claims: service("event-processing"), promptBytes: 100, configuredCap: 16000, sentCap: aiwire.SolutionOutputTokens},
		{name: "a lower configured cap wins", claims: service("event-processing"), promptBytes: 100, configuredCap: 500, sentCap: 500},
		{name: "largest prompt", claims: service("event-processing"), promptBytes: aiwire.SolutionPromptBytes, configuredCap: 500, sentCap: 500},
		{name: "prompt too large", claims: service("event-processing"), promptBytes: aiwire.SolutionPromptBytes + 1, configuredCap: 500, wantErr: "maximum size"},
		{name: "no consent", claims: service("event-processing"), promptBytes: 100, configuredCap: 500, noConsent: true, wantErr: inference.ErrConsentRequired.Error()},
		{name: "another service", claims: service("device-management"), promptBytes: 100, configuredCap: 500, wantErr: auth.ErrForbidden.Error()},
		{name: "a person", claims: person, promptBytes: 100, configuredCap: 500, wantErr: auth.ErrForbidden.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = sqlDB.Close() })
			require.NoError(t, rdb.RegisterTenantScoping(db))
			for _, migration := range aischema.Migrations {
				require.NoError(t, migration.Migrate(db))
			}
			kek, err := secrets.NewInstanceKeyProvider([]byte(strings.Repeat("k", 32)))
			require.NoError(t, err)
			api := model.NewApi(&rdb.RdbManager{Database: db}, secrets.NewStore(db, kek))
			admin := core.WithSystemContext(context.Background())
			endpoint, credential := "https://provider.internal:8443", "fake"
			for _, name := range []string{"rules-model", "solutions-model"} {
				_, err = api.CreateAIProvider(admin, &model.AIProviderCreateRequest{Token: name, Kind: string(model.AIProviderKindAnthropic),
					Model: name, Enabled: true, Endpoint: &endpoint, Secret: &credential})
				require.NoError(t, err)
				require.NoError(t, api.GrantProviderToTier(admin, "gold", name))
			}
			require.NoError(t, api.SetTierDefault(admin, "gold", "rules-model"))
			require.NoError(t, api.SetFunctionModel(admin, "wire-tenant", model.FunctionSolutionDrafting, "solutions-model"))

			var sent map[string]any
			client := &http.Client{Transport: wireTransport(func(req *http.Request) (*http.Response, error) {
				require.NoError(t, json.NewDecoder(req.Body).Decode(&sent))
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(
					`{"model":"m","content":[{"type":"text","text":"{}"}]}`))}, nil
			})}
			resolver := inference.NewResolver(api, &wireFacts{consent: !tc.noConsent}, wireRate(true), inference.Bounds{
				MaxPromptBytes: 100_000, MaxOutputTokens: tc.configuredCap, Timeout: time.Second}, client)
			schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{Inference: resolver})
			ctx := auth.WithClaims(core.WithTenant(context.Background(), "wire-tenant"), tc.claims)
			resp := schema.Exec(ctx, `mutation ($request: InferenceRequest!) { inferSolutionCandidate(request: $request) { candidate provider } }`,
				"", map[string]any{"request": map[string]any{"system": "s", "prompt": strings.Repeat("p", tc.promptBytes-1)}})
			if tc.wantErr != "" {
				require.Len(t, resp.Errors, 1)
				require.Contains(t, resp.Errors[0].Message, tc.wantErr)
				require.Nil(t, sent, "the provider was called")
				return
			}
			require.Empty(t, resp.Errors)
			require.JSONEq(t, `{"inferSolutionCandidate":{"candidate":"{}","provider":"solutions-model"}}`, string(resp.Data))
			require.Equal(t, tc.sentCap, sent["max_tokens"])
			require.Equal(t, "solutions-model", sent["model"])
		})
	}
}
