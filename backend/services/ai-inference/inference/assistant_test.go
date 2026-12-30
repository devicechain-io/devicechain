// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-ai-inference/model"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/stretchr/testify/require"
)

var assistantKinds = []model.AIProviderKind{model.AIProviderKindAnthropic, model.AIProviderKindOpenAICompatible}

func assistantResolver(t *testing.T, drafts *Resolver, allow ...netip.Prefix) *Resolver {
	t.Helper()
	client := NewAssistantClient(egress.NewGuard(allow))
	t.Cleanup(client.CloseIdleConnections)
	r, err := drafts.WithAssistantClient(client)
	require.NoError(t, err)
	return r
}

func callProvider(t *testing.T, r *Resolver, kind model.AIProviderKind, endpoint string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), r.InferenceTimeout())
	defer cancel()
	p, err := r.build(&model.AIProvider{
		Kind: string(kind), ModelID: "model", Endpoint: sql.NullString{String: endpoint, Valid: true},
	}, "assistant-test-key")
	require.NoError(t, err)
	_, err = p.Provider.Infer(ctx, Input{Prompt: "hello"})
	return err
}

func TestAssistantBlocksDestinations(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()
	drafts, _, _ := newHarness(t, &fakeFacts{enabled: true})
	assistant := assistantResolver(t, drafts)
	for _, kind := range assistantKinds {
		t.Run(string(kind), func(t *testing.T) {
			for _, endpoint := range []string{srv.URL, "http://10.1.2.3", "http://169.254.1.2", "http://169.254.169.254"} {
				err := callProvider(t, assistant, kind, endpoint)
				require.Zero(t, hits.Load())
				require.ErrorIs(t, err, egress.ErrBlocked, endpoint)
				require.ErrorContains(t, err, "resolved to")
				require.NotContains(t, err.Error(), "assistant-test-key")
			}
		})
	}
}

func TestAssistantAllowAndDraftDefaults(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"content":[{"type":"text","text":"ok"}],"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()
	drafts, api, ctx := newHarness(t, &fakeFacts{enabled: true})
	allowed := assistantResolver(t, drafts, netip.MustParsePrefix("127.0.0.1/32"))
	for _, kind := range assistantKinds {
		require.NoError(t, callProvider(t, allowed, kind, srv.URL))
	}
	makeProvider(t, api, ctx, "draft", srv.URL, "sk", true)
	offer(t, api, "draft")
	resolved, err := resolve(drafts, ctx, "t1")
	require.NoError(t, err)
	require.Same(t, defaultInferenceClient, resolved.Provider.(*claudeProvider).client)
	require.Nil(t, defaultInferenceClient.Transport)
	_, err = resolved.Provider.Infer(ctx, Input{Prompt: "draft"})
	require.NoError(t, err)
	require.EqualValues(t, 3, hits.Load())
}

func TestAssistantRefusesRedirects(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/target" {
			http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
		}
	}))
	defer srv.Close()
	drafts, _, _ := newHarness(t, &fakeFacts{enabled: true})
	assistant := assistantResolver(t, drafts, netip.MustParsePrefix("127.0.0.1/32"))
	client := NewAssistantClient(egress.NewGuard(nil))
	require.NotNil(t, client.CheckRedirect)
	require.ErrorIs(t, client.CheckRedirect(nil, nil), http.ErrUseLastResponse)
	for _, kind := range assistantKinds {
		hits.Store(0)
		err := callProvider(t, assistant, kind, srv.URL)
		require.EqualValues(t, 1, hits.Load())
		require.ErrorContains(t, err, "307")
	}
}

func TestAssistantIgnoresEnvironmentProxies(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:8080")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:8080")
	client := NewAssistantClient(egress.NewGuard(nil))
	// Loopback bypasses Go's cached environment proxy even on the default transport.
	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	require.Nil(t, transport.Proxy)
}

func TestAssistantSharesRateBudget(t *testing.T) {
	rate := &fakeRate{allow: true}
	facts := &fakeFacts{enabled: true}
	drafts, api, ctx := newHarnessWithRate(t, facts, rate)
	makeProvider(t, api, ctx, "p", "http://127.0.0.1", "sk", true)
	offer(t, api, "p")
	assistant := assistantResolver(t, drafts)
	require.Equal(t, drafts.bounds, assistant.bounds)
	_, err := resolve(drafts, ctx, "t1")
	require.NoError(t, err)
	rate.allow = false
	_, err = resolve(assistant, ctx, "t1")
	require.ErrorIs(t, err, ErrRateLimited)
	require.Equal(t, 2, rate.calls)
	require.Equal(t, "t1", rate.tenant)
	require.Equal(t, 1, facts.calls)
}

func TestAssistantRefusesNilClient(t *testing.T) {
	drafts, _, _ := newHarness(t, &fakeFacts{})
	for _, client := range []*http.Client{nil, {}} {
		r, err := drafts.WithAssistantClient(client)
		require.Error(t, err)
		require.Nil(t, r)
	}
}
