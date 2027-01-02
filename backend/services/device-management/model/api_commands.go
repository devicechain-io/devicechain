// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Create a new command definition (ADR-043).
// assertCommandKeyUnused rejects a second definition of the same command key on one
// profile. Without this the vocabulary is ambiguous: the enqueue gate (ADR-043
// decision 3) resolves a command by key and can only honour one definition, so two
// definitions of "drive" with different parameter schemas would mean a payload's
// validity depends on which row the publish-time SELECT happened to return first.
// The ambiguity has to be refused where it is introduced — a gate that picks a
// winner is just a deterministic coin flip.
//
// excludeId (0 for a create) is the definition being updated, so re-saving a
// definition without changing its key is not a self-collision.
//
// The refusal is a conflict.Error: a key that must be unique is already taken, so it
// carries extensions.code CONFLICT with this sentence.
func (api *Api) assertCommandKeyUnused(ctx context.Context, profileId uint, commandKey string, excludeId uint) error {
	if profileId == 0 {
		return nil
	}
	existing := make([]*CommandDefinition, 0)
	query := api.RDB.DB(ctx).Where("device_profile_id = ? AND command_key = ?", profileId, commandKey)
	if excludeId != 0 {
		query = query.Where("id <> ?", excludeId)
	}
	if err := query.Find(&existing).Error; err != nil {
		return err
	}
	if len(existing) > 0 {
		return conflict.Errorf("device profile already declares a command %q; command keys must be unique per profile", commandKey)
	}
	return nil
}

func (api *Api) CreateCommandDefinition(ctx context.Context,
	request *CommandDefinitionCreateRequest) (*CommandDefinition, error) {
	matches, err := api.DeviceProfilesByToken(ctx, []string{request.DeviceProfileToken})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	if err := validateCommandKey(request.CommandKey); err != nil {
		return nil, err
	}
	if err := validateRequestSchema(request.ParameterSchema); err != nil {
		return nil, err
	}
	if err := validateCommandEncoder(request.Encoder, request.ParameterSchema); err != nil {
		return nil, err
	}
	encoderJSON, err := rdb.JSONInputOf("encoder", request.Encoder)
	if err != nil {
		return nil, err
	}
	impact := ""
	if request.Impact != nil {
		impact = *request.Impact
	}
	impact, err = normalizeImpact(impact)
	if err != nil {
		return nil, err
	}

	if err := api.assertCommandKeyUnused(ctx, matches[0].ID, request.CommandKey, 0); err != nil {
		return nil, err
	}

	if err := api.checkProfileChildCeiling(ctx, &CommandDefinition{}, childKindCommand, matches[0].ID); err != nil {
		return nil, err
	}

	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	parameterSchemaJSON, err := rdb.JSONInputOf("parameterSchema", request.ParameterSchema)
	if err != nil {
		return nil, err
	}
	expected, err := api.draftEffect(ctx, matches[0].ID, request.ExpectedEffect)
	if err != nil {
		return nil, err
	}
	created := &CommandDefinition{
		TokenReference: rdb.TokenReference{
			Token: request.Token,
		},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description),
		},
		MetadataEntity: rdb.MetadataEntity{
			Metadata: metadataJSON,
		},
		DeviceProfileId: matches[0].ID,
		DeviceProfile:   matches[0],
		CommandKey:      request.CommandKey,
		Encoder:         encoderJSON,
		ParameterSchema: parameterSchemaJSON,
		Impact:          impact,
		ExpectedEffect:  expected,
	}
	// The profile was read before this write and the column naming it has no foreign key: it is
	// held until commit, so a profile delete either deletes this definition with it or this
	// create finds the profile gone and rolls back (lockDeviceProfileForReference). It is taken
	// last: an insert can wait on a row another transaction is deleting, and must not hold the
	// profile meanwhile (a tenant purge deletes definitions, then profiles). Never the
	// association: a copy read earlier would insert a deleted profile again.
	db := api.RDB.DB(ctx)
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit(clause.Associations).Create(created).Error; err != nil {
			return err
		}
		return lockDeviceProfileForReference(tx, matches[0].ID, matches[0].Token)
	}, readCommittedTx(db)...); err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateCommandDefinition applies a PARTIAL update: a field the caller did not name
// keeps its stored value, an explicit null clears a nullable one, and the required
// fields (deviceProfileToken, commandKey) refuse a null. The key-uniqueness check is
// asked of the EFFECTIVE (profile, key) pair rather than of the request, since under
// three states either half may be absent.
// Only named columns are written; an empty request performs no write.
func (api *Api) UpdateCommandDefinition(ctx context.Context, token string,
	request *CommandDefinitionUpdateRequest) (*CommandDefinition, error) {
	matches, err := api.CommandDefinitionsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	updated := matches[0]

	// Everything that can refuse resolves before anything is written.
	reparent, err := api.resolveProfileRef(ctx, request.DeviceProfileToken, updated.DeviceProfile)
	if err != nil {
		return nil, err
	}
	// Moving a definition onto another profile adds one to it.
	if reparent != nil {
		if err := api.checkProfileChildCeiling(ctx, &CommandDefinition{}, childKindCommand, reparent.ID); err != nil {
			return nil, err
		}
	}
	commandKey, err := request.CommandKey.ApplyToRequired("commandKey", updated.CommandKey)
	if err != nil {
		return nil, err
	}
	if request.CommandKey.Set {
		if err := validateCommandKey(commandKey); err != nil {
			return nil, err
		}
	}
	impact, err := request.Impact.ApplyToRequired("impact", updated.EffectiveImpact())
	if err != nil {
		return nil, err
	}
	if request.Impact.Set {
		if impact, err = normalizeImpact(impact); err != nil {
			return nil, err
		}
	}
	parameterSchema := request.ParameterSchema.ApplyTo(dcgraphql.MetadataStr(updated.ParameterSchema))
	if request.ParameterSchema.Set {
		if err := validateRequestSchema(parameterSchema); err != nil {
			return nil, err
		}
	}

	encoder := request.Encoder.ApplyTo(dcgraphql.MetadataStr(updated.Encoder))
	if err := validateCommandEncoder(encoder, parameterSchema); err != nil {
		return nil, err
	}
	encoderJSON, err := rdb.JSONInputOf("encoder", encoder)
	if err != nil {
		return nil, err
	}

	// 🔴 THE UNIQUENESS CHECK RUNS AGAINST THE EFFECTIVE PAIR, not against the request.
	// Under three states either half of (profile, key) may be absent, so "the key is
	// unused on this profile" has to be asked of the profile the definition ends up IN
	// and the key it ends up WITH — a move that changes only the profile can collide
	// just as surely as one that changes only the key, and a request-shaped check would
	// see neither. targetProfileId is 0 for a dangling FK, which is a value no profile
	// has and therefore collides with nothing; the re-point above is how such a row is
	// repaired.
	targetProfileId := uint(0)
	if updated.DeviceProfile != nil {
		targetProfileId = updated.DeviceProfile.ID
	}
	if reparent != nil {
		targetProfileId = reparent.ID
	}
	if err := api.assertCommandKeyUnused(ctx, targetProfileId, commandKey, updated.ID); err != nil {
		return nil, err
	}

	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata.ApplyTo(dcgraphql.MetadataStr(updated.Metadata)))
	if err != nil {
		return nil, err
	}
	parameterSchemaJSON, err := rdb.JSONInputOf("parameterSchema", parameterSchema)
	if err != nil {
		return nil, err
	}

	assignments := map[string]any{}
	if request.ExpectedEffect.Set && !api.EffectChecks {
		return nil, ErrEffectChecksDisabled
	}
	// Another edit leaves the stored pair alone, and publication checks it again.
	checkEffect := request.ExpectedEffect.Set || (updated.ExpectedEffect != nil && reparent != nil)
	if checkEffect {
		raw := request.ExpectedEffect.ApplyTo(dcgraphql.MetadataStr(updated.ExpectedEffect))
		expected, err := api.draftEffect(ctx, targetProfileId, raw)
		if err != nil {
			return nil, err
		}
		if request.ExpectedEffect.Set {
			assignments["expected_effect"] = expected
		}
	}
	if request.Name.Set {
		assignments["name"] = request.Name.ApplyToNullString(updated.Name)
	}
	if request.Description.Set {
		assignments["description"] = request.Description.ApplyToNullString(updated.Description)
	}
	if request.Metadata.Set {
		assignments["metadata"] = metadataJSON
	}
	if request.CommandKey.Set {
		assignments["command_key"] = commandKey
	}
	if request.Impact.Set {
		assignments["impact"] = impact
	}
	if request.Encoder.Set {
		assignments["encoder"] = encoderJSON
	}
	if request.ParameterSchema.Set {
		assignments["parameter_schema"] = parameterSchemaJSON
	}
	// Only a real move writes the column, and only after its target is locked below. A
	// restated token (reparent == nil) writes nothing: the id read before this transaction may
	// name a profile another writer has since moved the definition off, and a delete may have
	// removed since, and writing it back would leave the definition on a profile that is gone.
	if reparent != nil {
		assignments["device_profile_id"] = reparent.ID
	}
	if len(assignments) == 0 {
		return updated, nil
	}
	db := api.RDB.DB(ctx)
	if err := db.Transaction(func(tx *gorm.DB) error {
		if reparent != nil {
			// As for a create: the profile it moves to is held until commit.
			if err := lockDeviceProfileForReference(tx, reparent.ID, reparent.Token); err != nil {
				return err
			}
			if err := lockHeldParentRow[CommandDefinition](tx, updated.ID, "UPDATE", errCommandDefinitionBusy); err != nil {
				return err
			}
		}
		// A racing move or effect edit can invalidate the pair we checked.
		if checkEffect || reparent != nil {
			return rdb.UpdateIfUnmoved(tx, updated, updated.UpdatedAt, assignments, errCommandDefinitionBusy)
		}
		return rdb.UpdateLoaded(tx, updated, updated.UpdatedAt, assignments)
	}, readCommittedTx(db)...); err != nil {
		return nil, err
	}
	matches, err = api.CommandDefinitionsById(ctx, []uint{updated.ID})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return matches[0], nil
}

// Get command definitions by id.
func (api *Api) CommandDefinitionsById(ctx context.Context, ids []uint) ([]*CommandDefinition, error) {
	return rdb.FindByIds[CommandDefinition](api.RDB.DB(ctx).Preload("DeviceProfile"), ids)
}

// Get command definitions by token.
func (api *Api) CommandDefinitionsByToken(ctx context.Context, tokens []string) ([]*CommandDefinition, error) {
	found := make([]*CommandDefinition, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx).Preload("DeviceProfile"), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// Search for command definitions that meet criteria.
func (api *Api) CommandDefinitions(ctx context.Context,
	criteria CommandDefinitionSearchCriteria) (*CommandDefinitionSearchResults, error) {
	results := make([]CommandDefinition, 0)
	db, pag := api.RDB.ListOf(ctx, &CommandDefinition{}, func(result *gorm.DB) *gorm.DB {
		if criteria.DeviceProfile != nil {
			result = result.Where("device_profile_id = (?)",
				api.RDB.DB(ctx).Model(&DeviceProfile{}).Select("id").Where("token = ?", criteria.DeviceProfile))
		}
		if criteria.CommandKey != nil {
			result = result.Where("command_key = ?", *criteria.CommandKey)
		}
		return result.Preload("DeviceProfile")
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}

	// Wrap as search results.
	return &CommandDefinitionSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// CommandDefinitionsByDeviceProfile loads all command definitions declared on a
// device profile without pagination — the loader for reading a profile's full
// command vocabulary (e.g. the console command form) (ADR-043/ADR-045).
func (api *Api) CommandDefinitionsByDeviceProfile(ctx context.Context, profileId uint) ([]*CommandDefinition, error) {
	found := make([]*CommandDefinition, 0)
	result := api.RDB.DB(ctx).Where("device_profile_id = ?", profileId).Find(&found)
	if result.Error != nil {
		return nil, result.Error
	}
	api.ceilings.observeChildren(childKindCommand, len(found))
	return found, nil
}

// CommandDefinitionsByDeviceType resolves the type → profile hop (ADR-045) and
// returns the command vocabulary of the profile's currently-active PUBLISHED version
// (decision 4) — the commands a device actually accepts are the published ones, not
// the draft. Empty for a type with no profile or a profile not yet published.
func (api *Api) CommandDefinitionsByDeviceType(ctx context.Context, deviceTypeId uint) ([]*CommandDefinition, error) {
	profileId, ok, err := api.profileIdForDeviceType(ctx, deviceTypeId)
	if err != nil || !ok {
		return []*CommandDefinition{}, err
	}
	snap, err := api.activeProfileSnapshot(ctx, profileId)
	if err != nil {
		return nil, err
	}
	return snap.Commands, nil
}

// validateCommandKey enforces that a command key is present and token-grammar-safe
// (ADR-043 decision 1 / ADR-042): the vocabulary a profile declares must stay
// safe to carry in a subject/topic, so free-form keys can't ossify before later
// enforcement lands.
//
// A key may be namespaced with dots ("sparkplug.write"): the transports that execute a
// command themselves name theirs that way, and the console's "Add Sparkplug standard
// commands" declares them. Each dot-separated segment must itself be a valid token, so a
// dot never adds a character the grammar otherwise refuses, a leading, trailing or doubled
// dot is refused, and the whole key keeps the token length cap (the enqueue cap). A key is
// carried in the command's message body and a column, never spliced into a subject.
func validateCommandKey(key string) error {
	if len(key) > core.MaxTokenLen {
		return fmt.Errorf("invalid command key %q: %w", key, core.ValidateToken(key))
	}
	for _, segment := range strings.Split(key, ".") {
		if err := core.ValidateToken(segment); err != nil {
			return fmt.Errorf("invalid command key %q: %w", key, err)
		}
	}
	return nil
}

// validateRequestSchema decodes and validates a create/update request's parameter
// schema for well-formedness (ADR-043). Decoding is strict — an unrecognized
// descriptor field is rejected rather than silently dropped. A nil/empty schema
// is valid.
func validateRequestSchema(raw *string) error {
	if raw == nil || *raw == "" {
		return nil
	}
	schema, err := decodeParameterSchemaStrict([]byte(*raw))
	if err != nil {
		return fmt.Errorf("invalid parameter schema: %w", err)
	}
	if err := ValidateParameterSchema(schema); err != nil {
		return fmt.Errorf("invalid parameter schema: %w", err)
	}
	return nil
}
