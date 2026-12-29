// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ailive

// Package ailive asks the real AI provider for drafts and judges the answers.
//
// It runs nightly on main (.github/workflows/ai-live-nightly.yml), never on a pull request, and spends
// real money: usually 5 paid calls, at most 13. To run it by hand, from backend/services/event-processing
// with ANTHROPIC_API_KEY set:
//
//	go test -tags ailive -count=1 -v -timeout 12m ./internal/ailive
//
// AI_LIVE_MODEL selects another model. Before a release candidate, run it on the release branch:
//
//	gh workflow run ai-live-nightly.yml --ref release/vX.Y
//
// What is real: the prompts, both drafting loops, the rule and recipe compilers, event-processing's
// client, ai-inference's GraphQL schema, its choice of model, key store and limits, and its Anthropic
// provider, all with shipped defaults. What is not: PostgreSQL (SQLite here), the service token and its
// check, the tenant's consent and rate limit, event-processing's own GraphQL doors, the Console, and
// the OpenAI-compatible provider.
package ailive

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	aiconfig "github.com/devicechain-io/dc-ai-inference/config"
	aigraphql "github.com/devicechain-io/dc-ai-inference/graphql"
	"github.com/devicechain-io/dc-ai-inference/inference"
	aimodel "github.com/devicechain-io/dc-ai-inference/model"
	aischema "github.com/devicechain-io/dc-ai-inference/schema"
	"github.com/devicechain-io/dc-event-processing/internal/nldraft"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/solution"
	"github.com/devicechain-io/dc-event-processing/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/svcclient"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/glebarez/sqlite"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/relay"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	defaultModel = "claude-sonnet-5-6"
	tenant       = "live"
	wrongKey     = "made-up-key-for-the-live-test"
	// One smoke call, three rules and one solution of at most three attempts each, one wrong key, and
	// one busy answer for each of those six checks.
	maxCalls   = 1 + 3*3 + 3 + 1 + 6
	smokeCap   = 1024
	busyWait   = 30 * time.Second
	drafterSub = "event-processing"
)

var logs *dctest.LogSink

func TestMain(m *testing.M) {
	logs = dctest.InstallLogSink()
	os.Exit(m.Run())
}

func TestLiveProvider(t *testing.T) {
	key := os.Getenv("ANTHROPIC_API_KEY")
	require.NoError(t, judgeKey(key))
	model := os.Getenv("AI_LIVE_MODEL")
	if model == "" {
		model = defaultModel
	}
	captured := logs.Capture(t)
	calls := &meter{next: http.DefaultTransport, limit: maxCalls}
	live := newRig(t, key, model, calls)
	check := func(name string, run func() error) bool {
		return t.Run(name, func(t *testing.T) {
			var err error
			before, took := calls.read(), time.Duration(0)
			onceMoreIfBusy(t.Logf, calls, busyWait, func() {
				start := time.Now()
				err = run()
				took = time.Since(start)
			})
			after := calls.read()
			t.Logf("model %s: %d calls, %d input and %d output tokens, %v", model, after.calls-before.calls,
				after.inputTokens-before.inputTokens, after.outputTokens-before.outputTokens, took.Round(time.Millisecond))
			if err != nil {
				t.Error(strings.ReplaceAll(err.Error(), key, "[redacted]"))
			}
		})
	}

	if !check("the key and the model are accepted", func() error {
		// What the operator's "test provider" does.
		ctx, cancel := context.WithTimeout(t.Context(), live.resolver.InferenceTimeout())
		defer cancel()
		resolved, err := live.resolver.ResolveProvider(ctx, "live")
		if err != nil {
			return err
		}
		_, err = resolved.Provider.Infer(ctx, inference.Input{Prompt: "Answer with the word ready.", MaxOutputTokens: smokeCap})
		return err
	}) {
		t.Fatal("the provider did not accept the first call; nothing else was asked")
	}

	vocabulary := []nldraft.MetricHint{{Key: "ambientTemp", DataType: "DOUBLE", Unit: "°C"}, {Key: "freezerTemp", DataType: "DOUBLE", Unit: "°C"},
		{Key: "batteryPct", DataType: "DOUBLE", Unit: "%"}, {Key: "vibration", DataType: "DOUBLE", Unit: "mm/s"}}
	for _, want := range ruleCases {
		check("a rule on "+want.metric, func() error {
			got, err := live.rules.Draft(t.Context(), tenant, nldraft.Request{Text: want.text, Metrics: vocabulary})
			if err != nil {
				return err
			}
			return judgeRule(got, want)
		})
	}

	check("a solution from a description", func() error {
		start := time.Now()
		got := live.solutions.Draft(t.Context(), tenant, solutionText)
		return judgeSolution(t.Context(), got, time.Since(start), live.resolver.InferenceTimeout())
	})

	refused := newRig(t, wrongKey, model, calls)
	check("a wrong key is refused", func() error {
		got := refused.solutions.Draft(t.Context(), tenant, solutionText)
		if err := judgeRefusal(got); err != nil {
			return err
		}
		answer, err := json.Marshal(got)
		if err != nil {
			return err
		}
		// The refusal must be in the log, or an empty capture would pass for a clean one.
		if !strings.Contains(captured.String(), "authentication_error") {
			return errors.New("the refusal is not in the captured log")
		}
		return judgeSecret(wrongKey, string(answer)+captured.String())
	})

	require.NoError(t, judgeSecret(key, captured.String()))
	total := calls.read()
	t.Logf("total: %d calls, %d input and %d output tokens", total.calls, total.inputTokens, total.outputTokens)
}

// rig is event-processing's drafters talking over HTTP to ai-inference's schema.
type rig struct {
	resolver  *inference.Resolver
	rules     *nldraft.Drafter
	solutions *solution.Drafter
}

type consented struct{}

func (consented) Facts(context.Context, string) (inference.TenantFacts, error) {
	return inference.TenantFacts{ExternalEnabled: true, TierToken: "live"}, nil
}

func newRig(t *testing.T, key, model string, transport http.RoundTripper) rig {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1) // Every connection to :memory: is a database of its own.
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, rdb.RegisterTenantScoping(db))
	for _, migration := range aischema.Migrations {
		require.NoError(t, migration.Migrate(db))
	}
	kek, err := secrets.NewInstanceKeyProvider([]byte(strings.Repeat("k", 32)))
	require.NoError(t, err)
	api := aimodel.NewApi(&rdb.RdbManager{Database: db}, secrets.NewStore(db, kek))
	admin := core.WithSystemContext(context.Background())
	_, err = api.CreateAIProvider(admin, &aimodel.AIProviderCreateRequest{Token: "live",
		Kind: string(aimodel.AIProviderKindAnthropic), Model: model, Enabled: true, Secret: &key})
	require.NoError(t, err)
	require.NoError(t, api.GrantProviderToTier(admin, "live", "live"))
	require.NoError(t, api.SetTierDefault(admin, "live", "live"))

	shipped := aiconfig.NewAiInferenceConfiguration()
	resolver := inference.NewResolver(api, consented{}, nil, inference.Bounds{
		MaxOutputTokens: shipped.MaxOutputTokens,
		MaxPromptBytes:  shipped.MaxPromptBytes,
		Timeout:         time.Duration(shipped.InferenceTimeoutMs) * time.Millisecond,
	}, &http.Client{Transport: transport})

	claims := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.AIInfer)}}
	claims.Subject = drafterSub
	graph := &relay.Handler{Schema: gql.MustParseSchema(aigraphql.SchemaContent, &aigraphql.SchemaResolver{Inference: resolver})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == auth.ServiceTokenPath {
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "stub", ExpiresAt: time.Now().Add(time.Hour).Unix()})
			return
		}
		graph.ServeHTTP(w, r.WithContext(auth.WithClaims(core.WithTenant(r.Context(), tenant), claims)))
	}))
	t.Cleanup(server.Close)
	host, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	infra := config.InfrastructureConfiguration{UserManagement: config.UserManagementConfiguration{
		Hostname: host, Port: uint32(port), InternalPort: uint32(port)}}
	infra.ServiceAuth.Secret = "stub"
	seam := processor.NewInferenceSeam(svcclient.NewPeers(infra, drafterSub), server.URL+"/graphql")
	return rig{
		resolver:  resolver,
		rules:     nldraft.NewDrafter(processor.NewInferenceClient(seam), rules.DefaultLimits(), 0),
		solutions: solution.NewDrafter(processor.NewSolutionInferenceClient(seam)),
	}
}
