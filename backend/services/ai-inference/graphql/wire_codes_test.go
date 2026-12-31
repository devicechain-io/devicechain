// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-microservice/aiwire"
	"github.com/devicechain-io/dc-microservice/egress"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type wireCodeRoot struct{ err error }

func (r *wireCodeRoot) Probe() (string, error) { return "", r.err }

// The extensions.code each refusal carries ON THE WIRE — after the tenant
// coarsening and through the GraphQL server — is the contract a caller classifies on.
// Pinned end to end because the code is served by the error's Extensions method, which a
// wrapped error does not expose: if tenantSafeError ever returned the wrapped error
// rather than the bare sentinel, the text would still read right and the code would
// silently vanish.
func TestRefusalsAreServedWithTheirCodes(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code string
	}{
		{"timed out", fmt.Errorf("%w (after 40s): context deadline exceeded", inference.ErrTimedOut), aiwire.CodeTimedOut},
		{"rate limited", fmt.Errorf("gate: %w", inference.ErrRateLimited), aiwire.CodeRateLimited},
		{"not opted in", inference.ErrConsentRequired, aiwire.CodeNotAllowed},
		{"no model", fmt.Errorf("%w: %w: tier bronze", inference.ErrUnavailable, inference.ErrNoModel), aiwire.CodeNotAllowed},
		{"key missing", fmt.Errorf("%w: %w: no key", inference.ErrUnavailable, inference.ErrMisconfigured), aiwire.CodeMisconfigured},
		{"cut off", inference.ErrCutOff, aiwire.CodeCutOff},
		{"declined", inference.ErrRefused, aiwire.CodeRefused},
		{"overloaded", errors.New("inference provider returned 529"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := gql.MustParseSchema(`schema { query: Query } type Query { probe: String! }`,
				&wireCodeRoot{err: tenantSafeError(tc.err)})
			resp := schema.Exec(context.Background(), `{ probe }`, "", nil)
			raw, err := json.Marshal(resp)
			require.NoError(t, err)

			var body struct {
				Errors []struct {
					Message    string `json:"message"`
					Extensions struct {
						Code string `json:"code"`
					} `json:"extensions"`
				} `json:"errors"`
			}
			require.NoError(t, json.Unmarshal(raw, &body))
			require.Len(t, body.Errors, 1, "%s", raw)
			assert.Equal(t, tc.code, body.Errors[0].Extensions.Code, "%s", raw)
		})
	}
}

func TestAssistantBlockIsTenantSafe(t *testing.T) {
	client := inference.NewAssistantClient(egress.NewGuard(nil))
	_, err := client.Get("http://127.0.0.1:1")
	require.ErrorIs(t, err, egress.ErrBlocked)
	require.Same(t, inference.ErrUnavailable, tenantSafeError(err))
}
