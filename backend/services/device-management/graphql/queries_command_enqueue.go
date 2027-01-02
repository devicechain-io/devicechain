// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"

	"github.com/devicechain-io/dc-device-management/model"
)

// CommandEnqueueVerdictResolver exposes the enqueue gate's verdict.
type CommandEnqueueVerdictResolver struct {
	M model.CommandEnqueueVerdict
	enqueueEffect
}

type enqueueEffect struct{ check model.CommandEffect }

func (e *enqueueEffect) EffectPlan() *string   { return controlOptional(string(e.check.Plan)) }
func (e *enqueueEffect) EffectReason() *string { return controlOptional(string(e.check.Reason)) }

func wantsCommandEffects(ctx context.Context, api *model.Api) bool {
	return api.EffectChecks && authorizeCommandEvidence(ctx) == nil &&
		(gql.HasSelectedField(ctx, "effectPlan") || gql.HasSelectedField(ctx, "effectReason"))
}

func selectedEffect(row model.CommandUnitVerdict, plans map[string]model.CommandEffect) enqueueEffect {
	if !row.Allowed {
		return enqueueEffect{}
	}
	check, ok := plans[row.DeviceToken]
	if !ok {
		check.Reason = model.EffectUnavailable
	}
	return enqueueEffect{check: check}
}

// Whether the command may be enqueued.
func (r *CommandEnqueueVerdictResolver) Allowed() bool {
	return r.M.Allowed
}

// The machine-readable classification of a rejection; null when allowed.
//
// It is what a caller BRANCHES on. Reason is prose written for a person and its
// wording is free to change; a caller that decides anything from the prose (whether
// to relay the rejection, whether a retry could ever succeed) breaks silently the
// day the sentence is reworded, and the break looks like a behaviour change with no
// code change behind it.
func (r *CommandEnqueueVerdictResolver) Code() *string {
	if r.M.Code == "" {
		return nil
	}
	code := string(r.M.Code)
	return &code
}

// Why the command was rejected; null when allowed.
func (r *CommandEnqueueVerdictResolver) Reason() *string {
	if r.M.Reason == "" {
		return nil
	}
	reason := r.M.Reason
	return &reason
}

// ValidateCommandEnqueue decides whether a command may be enqueued to a device
// (ADR-043 decision 3). It is gated on device:read — the same authority the
// existing command/profile/device reads use, and the one command-delivery's
// service client already requests, so no new authority is introduced.
//
// A rejection returns allowed=false with a reason rather than a GraphQL error:
// the caller (command-delivery's enqueue path) must distinguish "this command is
// invalid" — which it relays to its API client — from "the check failed" — on
// which it fails closed with a sanitized message. Collapsing both into an error
// would make an outage indistinguishable from a bad command, and an outage would
// then read to the client as "your command is invalid".
func (r *SchemaResolver) ValidateCommandEnqueue(ctx context.Context, args struct {
	DeviceToken string
	CommandKey  string
	Payload     *string
}) (*CommandEnqueueVerdictResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}

	var payload []byte
	if args.Payload != nil {
		payload = []byte(*args.Payload)
	}

	api := r.GetApi(ctx)
	if wantsCommandEffects(ctx, api) {
		rows, plans, err := api.EnqueueWithEffects(ctx, util.CommandActor(ctx), []string{args.DeviceToken}, args.CommandKey, payload, false)
		if err != nil {
			return nil, err
		}
		row := rows[0]
		return &CommandEnqueueVerdictResolver{M: row.CommandEnqueueVerdict, enqueueEffect: selectedEffect(row, plans)}, nil
	}
	verdict, err := api.ValidateCommandEnqueue(ctx, args.DeviceToken, args.CommandKey, payload)
	if err != nil {
		return nil, err
	}
	return &CommandEnqueueVerdictResolver{M: *verdict}, nil
}

// PublishedCommandResolver exposes one command of a device's published vocabulary.
// It carries no id or token on purpose — see the schema comment on PublishedCommand.
type PublishedCommandResolver struct {
	M model.CommandDefinition
}

func (r *PublishedCommandResolver) CommandKey() string { return r.M.CommandKey }

func (r *PublishedCommandResolver) Name() *string { return util.NullStr(r.M.Name) }

func (r *PublishedCommandResolver) Description() *string { return util.NullStr(r.M.Description) }

func (r *PublishedCommandResolver) ParameterSchema() *string {
	return util.MetadataStr(r.M.ParameterSchema)
}

func (r *PublishedCommandResolver) Impact() string { return r.M.EffectiveImpact() }

// DeviceCommandVocabularyResolver exposes the commands a device currently accepts.
type DeviceCommandVocabularyResolver struct {
	M model.CommandVocabulary
}

func (r *DeviceCommandVocabularyResolver) Constrained() bool { return r.M.Constrained }

func (r *DeviceCommandVocabularyResolver) Commands() []*PublishedCommandResolver {
	result := make([]*PublishedCommandResolver, 0)
	for _, cd := range r.M.Commands {
		if cd == nil {
			continue
		}
		result = append(result, &PublishedCommandResolver{M: *cd})
	}
	return result
}

// DeviceCommandVocabulary lists the commands a device currently accepts (ADR-043
// decision 3) — the listing counterpart of the ValidateCommandEnqueue gate above.
// Both read the same resolution, so the vocabulary the console offers is the one the
// gate accepts.
//
// Gated on device:read, the same authority as the gate and the other command reads —
// knowing what a device accepts is no more privileged than reading its profile, which
// already exposes the draft of the same vocabulary.
//
// An unresolvable device token returns null rather than an error. A stale token is a
// state a client legitimately holds — a dashboard widget outlives the device it was
// pointed at — and erroring on a non-null field would null out every sibling result in
// a batched document over one dangling reference.
func (r *SchemaResolver) DeviceCommandVocabulary(ctx context.Context, args struct {
	DeviceToken string
}) (*DeviceCommandVocabularyResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}

	vocab, err := r.GetApi(ctx).DeviceCommandVocabulary(ctx, args.DeviceToken)
	if err != nil {
		return nil, err
	}
	if !vocab.DeviceExists {
		return nil, nil
	}
	return &DeviceCommandVocabularyResolver{M: *vocab}, nil
}

func (r *PublishedCommandResolver) Encoder() *string { return util.MetadataStr(r.M.Encoder) }
