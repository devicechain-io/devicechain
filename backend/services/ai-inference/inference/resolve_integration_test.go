// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package inference

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-ai-inference/internal/testpg"
	"github.com/devicechain-io/dc-ai-inference/model"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type snapshotFacts struct{ pool *sql.DB }

func (f snapshotFacts) Facts(context.Context, string) (TenantFacts, error) {
	if f.pool.Stats().InUse != 0 {
		return TenantFacts{}, fmt.Errorf("tenant facts requested with a database connection held")
	}
	return TenantFacts{ExternalEnabled: true, TierToken: testTier}, nil
}

func TestResolveProviderCredentialPairPG(t *testing.T) {
	for _, path := range []string{"assigned", "tier default", "operator"} {
		t.Run(path, func(t *testing.T) {
			db := testpg.Open(t)
			pool, err := db.DB()
			require.NoError(t, err)
			r, api, ctx := newHarnessOn(t, db, snapshotFacts{pool}, nil)
			oldKey, newKey := rand.Text(), rand.Text()
			// Check what actually reaches each destination. Never log the header.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if pool.Stats().InUse != 0 {
					t.Error("provider called with a database connection held")
				}
				switch req.URL.Path {
				case "/old/v1/messages":
					if req.Header.Get("x-api-key") != oldKey {
						t.Error("original endpoint received the wrong credential")
					}
				case "/new/v1/messages":
					if req.Header.Get("x-api-key") != newKey {
						t.Error("replacement endpoint received the wrong credential")
					}
				default:
					t.Error("unexpected endpoint")
				}
				_, _ = fmt.Fprintf(w, `{"model":"test","content":[{"type":"text","text":%q}]}`, req.URL.Path)
			}))
			defer server.Close()
			makeProvider(t, api, ctx, "draft", server.URL+"/old", oldKey, path != "operator")
			if path != "operator" {
				offer(t, api, "draft")
				if path == "assigned" {
					assign(t, api, "draft")
				}
			}

			// Commit the operator's edit on the pool after provider selection,
			// immediately before the resolver reads the sealed credential.
			edited := false
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:edit_provider", func(tx *gorm.DB) {
				if edited || tx.Statement.Table != "secrets" {
					return
				}
				edited = true
				_, err := api.UpdateAIProvider(context.Background(), "draft", &model.AIProviderUpdateRequest{
					Endpoint: dcgraphql.OptionalStringOf(server.URL + "/new"),
					Secret:   dcgraphql.OptionalStringOf(newKey),
				}, nil)
				require.NoError(t, err)
			}))

			for _, want := range []string{"/old/v1/messages", "/new/v1/messages"} {
				var resolved *Resolved
				var err error
				if path == "operator" {
					resolved, err = r.ResolveProvider(context.Background(), "draft")
				} else {
					resolved, err = resolve(r, ctx, "t1")
				}
				require.NoError(t, err)
				require.True(t, edited)
				out, err := resolved.Provider.Infer(ctx, Input{Prompt: "ping"})
				require.NoError(t, err)
				require.Equal(t, want, out.Candidate)
			}
		})
	}
}
