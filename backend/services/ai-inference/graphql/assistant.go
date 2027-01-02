// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/devicechain-io/dc-ai-inference/assistantplan"
	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-ai-inference/model"
	"github.com/devicechain-io/dc-microservice/aiwire"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
)

// assistantOutputTokens bounds one answer of the assistant's model: a short plan, not prose.
const assistantOutputTokens = 512

var (
	errAssistantOff = aiwire.New(aiwire.CodeNotAllowed, "the Console assistant is not turned on for this instance")
	// errAssistantNotEnabled is separate from errAssistantOff because a tenant administrator, not
	// the operator, is who changes it.
	errAssistantNotEnabled = aiwire.New(aiwire.CodeNotAllowed, "the Console assistant is not turned on for this tenant")
	errAssistantDaySpent   = aiwire.New(aiwire.CodeRateLimited, fmt.Sprintf(
		"this tenant has used its %d assistant questions for today; the count starts again at 00:00 UTC", model.AssistantTurnsPerDay))
)

// assistantCaller admits a person acting in their own Console session, and returns their claims.
// Services, agents, service accounts (which have no sign-in session) and a superuser inside a
// tenant are refused whatever authority they hold: the assistant answers a member with that
// member's rights. The authority check that follows also refuses a member limited to part of the
// tenant, whom this area does not serve yet.
func assistantCaller(ctx context.Context) (*auth.Claims, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return nil, auth.ErrUnauthenticated
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, auth.ErrUnauthenticated
	}
	if claims.TokenType != auth.TokenTypeAccess || claims.Tenant != tenant || claims.SessionID == "" ||
		auth.IsAgentOrigin(claims) || claims.ActingAsSuperuser {
		return nil, auth.ErrForbidden
	}
	return claims, nil
}

// AssistantStatusResolver resolves AssistantStatus.
type AssistantStatusResolver struct{ instance, tenant bool }

func (r *AssistantStatusResolver) InstanceEnabled() bool { return r.instance }
func (r *AssistantStatusResolver) TenantEnabled() bool   { return r.tenant }

// AssistantStatus tells the Console whether to offer the assistant, or its switch.
func (r *SchemaResolver) AssistantStatus(ctx context.Context) (*AssistantStatusResolver, error) {
	if _, err := assistantCaller(ctx); err != nil {
		return nil, err
	}
	if err := auth.AuthorizeAny(ctx, auth.AIAssistant, auth.AIAssistantPolicy); err != nil {
		return nil, err
	}
	optIn, err := apiFrom(ctx).AssistantOptIn(ctx)
	if err != nil {
		return nil, tenantSafeError(err)
	}
	return &AssistantStatusResolver{instance: r.Assistant != nil, tenant: optIn.Enabled}, nil
}

// SetAssistantEnabled is the tenant's own switch. Turning it on needs the instance switch first,
// so a tenant never agrees to something the instance does not offer; turning it off always works.
func (r *SchemaResolver) SetAssistantEnabled(ctx context.Context, args struct{ Enabled bool }) (*AssistantStatusResolver, error) {
	claims, err := assistantCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := auth.Authorize(ctx, auth.AIAssistantPolicy); err != nil {
		return nil, err
	}
	if args.Enabled && r.Assistant == nil {
		return nil, errAssistantOff
	}
	optIn, err := apiFrom(ctx).SetAssistantOptIn(ctx, args.Enabled, claims.Username)
	if err != nil {
		return nil, tenantSafeError(err)
	}
	return &AssistantStatusResolver{instance: r.Assistant != nil, tenant: optIn.Enabled}, nil
}

// maxQuestionBytes bounds what a person may ask in one turn.
const maxQuestionBytes = 4 << 10

var errAssistantQuestion = errors.New("ask a question of at most 4096 bytes")

// assistantLocales are the Console's languages.
var assistantLocales = []string{"en", "es", "de", "zh-CN"}

// assistantQuestion is everything of a turn that may go to a provider besides the fixed
// instructions: what the person typed and the language of their Console. It has no field for what the tenant's data answered, and
// askAssistantModel takes nothing else.
type assistantQuestion struct{ text, locale string }

// request is the provider's input. An unsupported locale is English, as in the Console.
func (q assistantQuestion) request() (InferenceRequestInput, error) {
	text := strings.TrimSpace(q.text)
	if text == "" || len(text) > maxQuestionBytes || !utf8.ValidString(text) {
		return InferenceRequestInput{}, errAssistantQuestion
	}
	locale := "en"
	if slices.Contains(assistantLocales, q.locale) {
		locale = q.locale
	}
	prompt, err := json.Marshal(struct {
		Locale   string `json:"locale"`
		Question string `json:"question"`
	}{locale, text})
	instructions := assistantplan.Instructions
	return InferenceRequestInput{System: &instructions, Prompt: string(prompt)}, err
}

// askAssistantModel is the assistant's only way to a provider: one person's question, after every
// gate, over the assistant's own guarded connection. It takes one of the tenant's turns of the day
// right before the provider is called, and never gives one back. taken says whether it did.
//
// A tier's default model answers which model serves the call. It never answers whether the tenant
// agreed to the assistant: only the tenant's own switch does.
func (r *SchemaResolver) askAssistantModel(ctx context.Context, question assistantQuestion) (reply *InferenceResultResolver, taken bool, err error) {
	if _, err := assistantCaller(ctx); err != nil {
		return nil, false, err
	}
	if err := auth.Authorize(ctx, auth.AIAssistant); err != nil {
		return nil, false, err
	}
	if r.Assistant == nil {
		return nil, false, errAssistantOff
	}
	optIn, err := apiFrom(ctx).AssistantOptIn(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("The assistant opt-in could not be read; the question is refused.")
		return nil, false, inference.ErrUnavailable
	}
	if !optIn.Enabled {
		return nil, false, errAssistantNotEnabled
	}
	req, err := question.request()
	if err != nil {
		return nil, false, err
	}
	reply, err = r.inferWith(ctx, r.Assistant, model.FunctionConsoleAssistant, req, assistantOutputTokens, func(ctx context.Context) error {
		err := reserveAssistantTurn(ctx)
		taken = err == nil
		return err
	})
	return reply, taken, err
}

// reserveAssistantTurn takes a turn of the tenant's day, or refuses. A count that cannot be kept
// refuses like a day that is spent.
func reserveAssistantTurn(ctx context.Context) error {
	ok, err := apiFrom(ctx).ReserveAssistantTurn(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("The assistant's daily count could not be kept; the question is refused.")
		return inference.ErrUnavailable
	}
	if !ok {
		return errAssistantDaySpent
	}
	return nil
}
