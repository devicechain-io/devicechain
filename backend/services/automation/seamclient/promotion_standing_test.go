// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	graphql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

type promotionQueryFunc func(context.Context, string, string, string, map[string]any, any) error

func (f promotionQueryFunc) Query(ctx context.Context, url, tenant, query string, vars map[string]any, out any) error {
	return f(ctx, url, tenant, query, vars, out)
}

func TestReviewStandingUsesOnlyTheReadQueryAndRefusesIncompleteAnswers(t *testing.T) {
	sdl, served, err := schemaplane.SDLAt(filepath.Join("..", "..", "user-management", "graphql"), schemaplane.MountTenant)
	require.NoError(t, err)
	require.True(t, served)
	schema, err := graphql.ParseSchema(sdl, nil, graphql.UseFieldResolvers())
	require.NoError(t, err)
	require.Empty(t, validationErrors(schema, reviewStandingQuery))
	sessions := []model.PromotionSession{{Principal: "first", Sid: "1"}, {Principal: "second", Sid: "2"}}
	ctx := core.WithTenant(context.Background(), "acme")
	first := `{"principal":"first","sid":"1","qualifies":true,"incarnation":"i1"}`
	second := `{"principal":"second","sid":"2","qualifies":true}`
	for _, tc := range []struct{ name, body string }{
		{"transport", ""},
		{"missing", `{}`},
		{"incomplete", `{"intentReviewStanding":[` + first + `]}`},
		{"duplicate", `{"intentReviewStanding":[` + first + `,` + first + `]}`},
		{"denied", `{"intentReviewStanding":[` + first + `,{"principal":"second","sid":"2","qualifies":false}]}`},
		{"wrong sign-in", `{"intentReviewStanding":[` + first + `,{"principal":"second","sid":"3","qualifies":true}]}`},
		{"qualified", `{"intentReviewStanding":[` + second + `,` + first + `]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			client := &PromotionStanding{url: "user-management", q: promotionQueryFunc(
				func(_ context.Context, url, tenant, doc string, vars map[string]any, out any) error {
					calls++
					require.Equal(t, "user-management", url)
					require.Equal(t, "acme", tenant)
					require.Contains(t, doc, "query IntentReviewStanding")
					require.NotContains(t, doc, "mutation")
					require.Equal(t, map[string]any{"sessions": sessions}, vars)
					if tc.body == "" {
						return errors.New("transport failed")
					}
					return json.Unmarshal([]byte(tc.body), out)
				})}
			reviewers, err := client.CheckIntentReviewers(ctx, sessions)
			if tc.name == "qualified" {
				require.NoError(t, err)
				require.Equal(t, []model.PromotionReviewer{{Principal: "second"}, {Principal: "first", Incarnation: "i1"}}, reviewers)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, 1, calls)
		})
	}
}
