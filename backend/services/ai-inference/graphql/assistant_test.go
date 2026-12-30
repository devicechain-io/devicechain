// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-ai-inference/assistantplan"
	"github.com/devicechain-io/dc-ai-inference/consoleread"
	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-ai-inference/model"
	aischema "github.com/devicechain-io/dc-ai-inference/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread/callerreadtest"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/glebarez/sqlite"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// assistantRig is an instance where every gate is open: the Preview is on, the tenant opted in,
// it consents to external routing and its tier has a default model. Each test closes one gate.
type assistantRig struct {
	root   *SchemaResolver
	api    *model.Api
	facts  *wireFacts
	calls  int            // provider calls
	sent   map[string]any // the last provider request
	fail   error          // what the provider call ends in, after it was sent
	claims *auth.Claims
	reply  string // the model's text
}

func member(authorities ...string) *auth.Claims {
	return &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "wire-tenant", Username: "ada@example.com",
		SessionID: "sign-in", Authorities: authorities}
}

func newAssistantRig(t *testing.T) *assistantRig {
	t.Helper()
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
	rig := &assistantRig{facts: &wireFacts{consent: true}, claims: member(string(auth.AIAssistant)), reply: `{"steps":[]}`}
	rig.api = model.NewApi(&rdb.RdbManager{Database: db}, secrets.NewStore(db, kek))
	endpoint, credential := "https://provider.internal:8443", "fake"
	_, err = rig.api.CreateAIProvider(t.Context(), &model.AIProviderCreateRequest{Token: "p", Model: "m", Enabled: true,
		Kind: string(model.AIProviderKindAnthropic), Endpoint: &endpoint, Secret: &credential})
	require.NoError(t, err)
	require.NoError(t, rig.api.GrantProviderToTier(t.Context(), "gold", "p"))
	require.NoError(t, rig.api.SetTierDefault(t.Context(), "gold", "p"))

	unused := &http.Client{Transport: wireTransport(func(*http.Request) (*http.Response, error) {
		t.Error("the assistant used the drafting connection")
		return nil, io.EOF
	})}
	drafts := inference.NewResolver(rig.api, rig.facts, wireRate(true), inference.Bounds{
		MaxPromptBytes: 128 << 10, MaxOutputTokens: 8192, Timeout: time.Second}, unused)
	assistant, err := drafts.WithAssistantClient(&http.Client{Transport: wireTransport(func(req *http.Request) (*http.Response, error) {
		rig.calls++
		require.NoError(t, json.NewDecoder(req.Body).Decode(&rig.sent))
		require.Equal(t, rig.calls, rig.turns(t), "the turn is taken before the provider is called")
		if rig.fail != nil {
			return nil, rig.fail
		}
		text, err := json.Marshal(rig.reply)
		require.NoError(t, err)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(
			`{"model":"m","content":[{"type":"text","text":` + string(text) + `}]}`))}, nil
	})})
	require.NoError(t, err)
	rig.root = &SchemaResolver{Inference: drafts, Assistant: assistant}
	rig.setEnabled(t, true)
	return rig
}

func (rig *assistantRig) ctx(claims *auth.Claims) context.Context {
	ctx := context.WithValue(core.WithTenant(context.Background(), "wire-tenant"), gqlcore.ContextApiKey, rig.api)
	return auth.WithClaims(ctx, claims)
}

func (rig *assistantRig) setEnabled(t *testing.T, enabled bool) {
	t.Helper()
	_, err := rig.root.SetAssistantEnabled(rig.ctx(member(string(auth.AIAssistantPolicy))), struct{ Enabled bool }{enabled})
	require.NoError(t, err)
}

func (rig *assistantRig) ask() error {
	_, _, err := rig.root.askAssistantModel(rig.ctx(rig.claims), assistantQuestion{"which pumps are offline?", "es"})
	return err
}

// turns is how many turns of the tenant are taken, on whatever day.
func (rig *assistantRig) turns(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, rig.api.RDB.Database.WithContext(core.WithSystemContext(context.Background())).
		Raw("SELECT COALESCE(SUM(turns), 0) FROM ai_assistant_daily_turns WHERE tenant_id = ?", "wire-tenant").Scan(&n).Error)
	return n
}

// The hundred-and-first question of a day is refused with its own message, and reaches no
// provider. Drafting has no part in the count.
func TestAssistantStopsAtTheDailyAllowance(t *testing.T) {
	rig := newAssistantRig(t)
	for range model.AssistantTurnsPerDay {
		require.NoError(t, rig.ask())
	}
	err := rig.ask()
	require.ErrorIs(t, err, errAssistantDaySpent)
	require.Equal(t, outcomeRateLimited, outcomeFor(err))
	require.Equal(t, model.AssistantTurnsPerDay, rig.calls)
	require.Equal(t, model.AssistantTurnsPerDay, rig.turns(t))
}

// A call that was sent and then failed may have been answered and charged for, so its turn stays
// taken.
func TestAnUncertainAssistantCallKeepsItsTurn(t *testing.T) {
	for name, fail := range map[string]error{"lost answer": io.ErrUnexpectedEOF, "timeout": context.DeadlineExceeded, "cancelled": context.Canceled} {
		rig := newAssistantRig(t)
		rig.fail = fail
		require.Error(t, rig.ask(), name)
		require.Equal(t, 1, rig.calls, name)
		require.Equal(t, 1, rig.turns(t), name)
	}
}

func TestAssistantGatesReachNoProvider(t *testing.T) {
	for _, tc := range []struct {
		name  string
		close func(*testing.T, *assistantRig)
		want  error
	}{
		{"the instance switch is off", func(_ *testing.T, r *assistantRig) { r.root.Assistant = nil }, errAssistantOff},
		// The rig's tier has a default model and the tenant consents to external routing, so
		// only the tenant's own switch is missing.
		{"the tenant never opted in, with a tier default", func(t *testing.T, r *assistantRig) {
			require.NoError(t, r.api.RDB.Database.Exec("DELETE FROM ai_assistant_opt_ins").Error)
		}, errAssistantNotEnabled},
		{"the tenant opted out again", func(t *testing.T, r *assistantRig) { r.setEnabled(t, false) }, errAssistantNotEnabled},
		{"the opt-in cannot be read", func(t *testing.T, r *assistantRig) {
			require.NoError(t, r.api.RDB.Database.Migrator().DropTable("ai_assistant_opt_ins"))
		}, inference.ErrUnavailable},
		{"the daily count cannot be read", func(t *testing.T, r *assistantRig) {
			require.NoError(t, r.api.RDB.Database.Migrator().DropTable("ai_assistant_daily_turns"))
		}, inference.ErrUnavailable},
		{"no external routing consent", func(_ *testing.T, r *assistantRig) { r.facts.consent = false }, inference.ErrConsentRequired},
		{"the model was revoked from the tier", func(t *testing.T, r *assistantRig) {
			_, err := r.api.RevokeProviderFromTier(t.Context(), "gold", "p")
			require.NoError(t, err)
		}, inference.ErrNoModel},
		{"no ai:assistant", func(_ *testing.T, r *assistantRig) {
			r.claims = member(string(auth.AIInfer), string(auth.AIAssistantPolicy))
		}, auth.ErrForbidden},
		{"a service", func(_ *testing.T, r *assistantRig) { r.claims.TokenType = auth.TokenTypeService }, auth.ErrForbidden},
		{"an agent", func(_ *testing.T, r *assistantRig) { r.claims.ClientId = "client" }, auth.ErrForbidden},
		{"a superuser in the tenant", func(_ *testing.T, r *assistantRig) { r.claims.ActingAsSuperuser = true }, auth.ErrForbidden},
		{"a service account", func(_ *testing.T, r *assistantRig) { r.claims.SessionID = "" }, auth.ErrForbidden},
		{"a member limited to one customer", func(_ *testing.T, r *assistantRig) {
			r.claims.ScopeAnchors = []string{"customer:acme"}
		}, auth.ErrScopeUnsupported},
		{"a member of another tenant", func(_ *testing.T, r *assistantRig) { r.claims.Tenant = "other" }, auth.ErrForbidden},
		{"nobody", func(_ *testing.T, r *assistantRig) { r.claims = nil }, auth.ErrUnauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newAssistantRig(t)
			tc.close(t, rig)
			require.ErrorIs(t, rig.ask(), tc.want)
			require.Zero(t, rig.calls, "a provider was called")
			if rig.api.RDB.Database.Migrator().HasTable("ai_assistant_daily_turns") {
				require.Zero(t, rig.turns(t), "a refused question took a turn")
			}
		})
	}
}

// The control for every case above: with all gates open the same call reaches the provider once.
func TestAssistantAsksTheProviderOnce(t *testing.T) {
	rig := newAssistantRig(t)
	require.NoError(t, rig.ask())
	require.Equal(t, 1, rig.calls)
	require.EqualValues(t, assistantOutputTokens, rig.sent["max_tokens"])
	require.Equal(t, []any{map[string]any{"role": "user", "content": `{"locale":"es","question":"which pumps are offline?"}`}}, rig.sent["messages"])
}

// The provider gets the question, the language and nothing else, also after the same request
// read the tenant's data: none of the names, readings or alarm texts it saw goes along.
func TestAssistantSendsOnlyTheQuestion(t *testing.T) {
	world := callerreadtest.New(t)
	person := world.Callers[0]
	rig := newAssistantRig(t)
	ctx := auth.WithBearer(rig.ctx(rig.claims), person.Token)
	status, err := consoleread.NewAt(world.URL).DeviceStatus(ctx, "pump-1")
	require.NoError(t, err)
	require.Equal(t, callerreadtest.HostileTexts[0], status.Readings.Rows[0].Name.Value, "the read saw no hostile text")

	_, _, err = rig.root.askAssistantModel(ctx, assistantQuestion{" which pumps are offline? ", "xx"})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"model": "m", "max_tokens": float64(assistantOutputTokens), "system": assistantplan.Instructions, "messages": []any{
		map[string]any{"role": "user", "content": `{"locale":"en","question":"which pumps are offline?"}`}}}, rig.sent)

	for _, text := range []string{"", "  ", strings.Repeat("x", maxQuestionBytes+1), "\xff"} {
		_, _, err = rig.root.askAssistantModel(ctx, assistantQuestion{text, "en"})
		require.ErrorIs(t, err, errAssistantQuestion)
	}
	require.Equal(t, 1, rig.calls)
}

// No tenant in the request is refused even when the token names one.
func TestAssistantNeedsATenant(t *testing.T) {
	rig := newAssistantRig(t)
	_, _, err := rig.root.askAssistantModel(auth.WithClaims(context.Background(), rig.claims), assistantQuestion{"q", "en"})
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
	require.Zero(t, rig.calls)
}

func TestAssistantSwitchOverTheWire(t *testing.T) {
	rig := newAssistantRig(t)
	rig.setEnabled(t, false)
	schema := gql.MustParseSchema(SchemaContent, rig.root)
	run := func(claims *auth.Claims, doc string) *gql.Response { return schema.Exec(rig.ctx(claims), doc, "", nil) }
	const status = `{ assistantStatus { instanceEnabled tenantEnabled } }`
	const on = `mutation { setAssistantEnabled(enabled: true) { instanceEnabled tenantEnabled } }`
	asker, admin := member(string(auth.AIAssistant)), member(string(auth.AIAssistantPolicy))

	require.JSONEq(t, `{"assistantStatus":{"instanceEnabled":true,"tenantEnabled":false}}`, string(run(asker, status).Data))
	limited := member("*")
	limited.ScopeAnchors = []string{"customer:acme"}
	for _, claims := range []*auth.Claims{asker, limited, member("ai:infer")} {
		require.Len(t, run(claims, on).Errors, 1, "%v changed the tenant's switch", claims.Authorities)
	}
	require.Len(t, run(member("ai:infer"), status).Errors, 1)
	require.Empty(t, run(admin, on).Errors)
	require.JSONEq(t, `{"assistantStatus":{"instanceEnabled":true,"tenantEnabled":true}}`, string(run(asker, status).Data))

	// The instance switch: a tenant can still leave, and cannot join.
	rig.root.Assistant = nil
	require.ErrorContains(t, run(admin, on).Errors[0], errAssistantOff.Error())
	require.Equal(t, "INFERENCE_NOT_ALLOWED", run(admin, on).Errors[0].Extensions["code"])
	rig.setEnabled(t, false)
	require.JSONEq(t, `{"assistantStatus":{"instanceEnabled":false,"tenantEnabled":false}}`, string(run(admin, status).Data))

	// One tenant's switch is not another's.
	rig.root.Assistant = rig.root.Inference
	rig.setEnabled(t, true)
	other := core.WithTenant(rig.ctx(admin), "other")
	row, err := rig.api.AssistantOptIn(other)
	require.NoError(t, err)
	require.False(t, row.Enabled)
}

// During a rolling upgrade a pod of the previous release can answer. It refuses both operations
// as unknown, so the Console reads "no assistant" and nothing is asked.
func TestAssistantOnAPodOfThePreviousRelease(t *testing.T) {
	sdl, err := os.ReadFile("../../../core/graphql/testdata/previous-release/ai-inference/schema.graphql")
	require.NoError(t, err)
	rig := newAssistantRig(t)
	old := gql.MustParseSchema(string(sdl), rig.root)
	for _, doc := range []string{`{ assistantStatus { tenantEnabled } }`, `mutation { setAssistantEnabled(enabled: true) { tenantEnabled } }`} {
		resp := old.Exec(rig.ctx(member("*")), doc, "", nil)
		require.Len(t, resp.Errors, 1)
		require.Contains(t, resp.Errors[0].Message, "Cannot query field")
	}
	require.Zero(t, rig.calls)
}
