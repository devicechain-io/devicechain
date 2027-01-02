// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credbinding"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CreateNotificationChannel creates a delivery channel. The channel type must be
// in the catalog; config (if given) must be a well-formed JSON object. A webhook's config
// must also parse as one and declare `auth` (none | bearer | header), and the secret must
// agree with it: bearer and header need one, none must not have one. A non-empty
// request.Secret is sealed into the secret store under the channel's handle (never a
// column); a nil or empty Secret stores no secret.
func (api *Api) CreateNotificationChannel(ctx context.Context,
	request *NotificationChannelCreateRequest) (*NotificationChannel, error) {
	if err := validateChannelType(request.ChannelType); err != nil {
		return nil, err
	}
	if err := validateJSONObject(request.Config, "config"); err != nil {
		return nil, err
	}
	if err := validateJSONObject(request.Metadata, "metadata"); err != nil {
		return nil, err
	}
	if err := validateChannelCredential(request.Token, request.ChannelType, request.Config, request.Secret,
		request.Secret != nil && *request.Secret != ""); err != nil {
		return nil, err
	}

	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	configJSON, err := rdb.JSONInputOf("config", request.Config)
	if err != nil {
		return nil, err
	}
	created := &NotificationChannel{
		TokenReference: rdb.TokenReference{Token: request.Token},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description),
		},
		MetadataEntity: rdb.MetadataEntity{Metadata: metadataJSON},
		ChannelType:    request.ChannelType,
		Config:         configJSON,
		Enabled:        request.Enabled,
	}
	// The immutable ID names the secret. Publish neither until both writes succeed.
	if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(created).Error; err != nil {
			return err
		}
		if created.ChannelType == ChannelTypeSMS {
			return api.saveSMSCredential(ctx, tx, created, request.Secret, true)
		}
		if request.Secret == nil {
			return nil
		}
		return api.applyChannelSecret(ctx, tx, created.ID, request.Secret)
	}); err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateNotificationChannel applies a PARTIAL update to the channel named by the token
// argument: a field the request omits is left alone, an explicit null clears it, and a
// value sets it.
//
// The token argument is the only thing that names the record — the input carries no
// token, so an update cannot move a channel's identity at all. RenameNotificationChannel
// is where a rename lives now.
//
// 🔴 EVERYTHING THAT CAN REFUSE RESOLVES BEFORE ANYTHING IS WRITTEN. A channel type
// outside the catalog, malformed config, malformed metadata, a cleared `enabled` and a
// webhook whose declared auth and secret disagree all fail the WHOLE update rather than
// landing after `name` has already been saved: this is the alarm→human last mile, and a
// half-applied edit is a channel in a state no caller asked for.
func (api *Api) UpdateNotificationChannel(ctx context.Context, token string,
	request *NotificationChannelUpdateRequest) (*NotificationChannel, error) {
	var result *NotificationChannel
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = api.updateChannel(ctx, tx, token, request)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (api *Api) updateChannel(ctx context.Context, tx *gorm.DB, token string,
	request *NotificationChannelUpdateRequest) (*NotificationChannel, error) {
	// Lock on the first lookup, including secret-only edits. Fold omitted fields
	// and check the credential only after any earlier writer has committed.
	updated := &NotificationChannel{}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", token).First(updated).Error; err != nil {
		return nil, err
	}

	// channelType is a NOT NULL vocabulary column: absent keeps it, a value sets it, and
	// an explicit null is REFUSED rather than folded to "" — which would be a channel
	// that routes nowhere, written successfully.
	channelType, err := request.ChannelType.ApplyToRequired("channelType", updated.ChannelType)
	if err != nil {
		return nil, err
	}
	// The catalog check runs only when the caller NAMED a type. Checking the stored value
	// instead would refuse a metadata edit over a type the caller never sent — and could
	// only ever fail on a row the create path already refused to write.
	if channelType != updated.ChannelType && (channelType == ChannelTypeSMS || updated.ChannelType == ChannelTypeSMS) {
		return nil, errors.New("cannot change a channel into or out of sms")
	}
	if request.ChannelType.Set {
		if err := validateChannelType(channelType); err != nil {
			return nil, err
		}
	}
	enabled, err := request.Enabled.ApplyToRequired("enabled", updated.Enabled)
	if err != nil {
		return nil, err
	}
	config := request.Config.ApplyTo(dcgraphql.MetadataStr(updated.Config))
	if err := validateJSONObject(config, "config"); err != nil {
		return nil, err
	}
	configJSON, err := rdb.JSONInputOf("config", config)
	if err != nil {
		return nil, err
	}
	metadata := request.Metadata.ApplyTo(dcgraphql.MetadataStr(updated.Metadata))
	if err := validateJSONObject(metadata, "metadata"); err != nil {
		return nil, err
	}
	metadataJSON, err := rdb.JSONInputOf("metadata", metadata)
	if err != nil {
		return nil, err
	}
	clearSecret := request.Secret.Set && (request.Secret.Value == nil || *request.Secret.Value == "")
	if channelType == ChannelTypeSMS {
		if request.Config.Set {
			if err := validateChannelCredential(token, channelType, config, nil, false); err != nil {
				return nil, err
			}
		}
		switch {
		case clearSecret:
			if request.Enabled.Set && enabled {
				return nil, ErrSMSConsent
			}
			enabled = false
		case request.Secret.Set:
			if err := api.saveSMSCredential(ctx, tx, updated, request.Secret.Value, false); err != nil {
				return nil, err
			}
		case request.Enabled.Set && enabled:
			updated.Enabled, updated.Config = enabled, configJSON
			if _, _, err := api.smsAllowed(ctx, tx, updated); err != nil {
				return nil, err
			}
		}
	} else if request.ChannelType.Set || request.Config.Set {
		beforeBinding := channelBinding(token, updated.ChannelType, dcgraphql.MetadataStr(updated.Config))
		afterBinding := channelBinding(token, channelType, config)
		if err := credbinding.Guard("notification channel", token,
			beforeBinding, afterBinding, request.Secret.Set,
			func() (bool, error) {
				return api.channelHasSecretAfter(ctx, tx, updated.ID, dcgraphql.OptionalString{})
			}); err != nil {
			return nil, err
		}
	}
	// A webhook's declared auth and its secret must agree. The pairing is judged only when
	// the request touches something it depends on — the type, the config, the secret — or
	// switches the channel ON. That mirrors the catalog check above: a rename or a disable of
	// a channel saved before `auth` was required must still go through, because refusing
	// `enabled: false` on a broken channel would refuse the one edit that stops it failing
	// every alarm. Enabling one is judged, because that is the moment it would start to.
	if (channelType == ChannelTypeWebhook || IsNativeChannelType(channelType)) && (request.ChannelType.Set || request.Config.Set ||
		request.Secret.Set || (request.Enabled.Set && enabled)) {
		hasSecret, err := api.channelHasSecretAfter(ctx, tx, updated.ID, request.Secret)
		if err != nil {
			return nil, err
		}
		if err := validateChannelCredential(token, channelType, config, request.Secret.Value, hasSecret); err != nil {
			return nil, err
		}
	}

	assignments := make(map[string]any)
	if request.Name.Set {
		assignments["name"] = request.Name.ApplyToNullString(updated.Name)
	}
	if request.Description.Set {
		assignments["description"] = request.Description.ApplyToNullString(updated.Description)
	}
	if request.Metadata.Set {
		assignments["metadata"] = metadataJSON
	}
	if request.ChannelType.Set {
		assignments["channel_type"] = channelType
	}
	if request.Config.Set {
		assignments["config"] = configJSON
	}
	if request.Enabled.Set || (channelType == ChannelTypeSMS && clearSecret) {
		assignments["enabled"] = enabled
	}
	if len(assignments) == 0 && !request.Secret.Set {
		return updated, nil
	}
	if len(assignments) > 0 {
		if err := tx.Model(updated).Omit(clause.Associations).Updates(assignments).Error; err != nil {
			return nil, err
		}
	}
	if request.Secret.Set && (channelType != ChannelTypeSMS || clearSecret) {
		if err := api.applyChannelSecret(ctx, tx, updated.ID, request.Secret.Value); err != nil {
			return nil, err
		}
	}
	reloaded, err := rdb.FindByIds[NotificationChannel](tx, []uint{updated.ID})
	if err != nil {
		return nil, err
	}
	if len(reloaded) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return reloaded[0], nil
}

// RenameNotificationChannel moves a channel from token to newToken, and is the ONLY way
// a channel's token changes.
//
// It exists because a channel rename is a real operation rather than an accident of a
// shared create input: the delivery secret is keyed by the channel's immutable id, and a
// policy's rules store ChannelId rather than the token, so a rename orphans nothing.
// TestRenameChannelPreservesSecret is the evidence for that claim and is the reason the
// capability survived the conversion to a token-free update input instead of being
// deleted with it.
//
// Three rules, and the third is new:
//
//   - a BLANK newToken — empty or whitespace-only — is refused, because it would leave a
//     live channel addressable by nothing and return success;
//   - newToken == token is an idempotent no-op SUCCESS returning the record, so a retry
//     after a partial failure is safe rather than a not-found;
//   - a newToken already held by another of this tenant's channels is refused BY NAME,
//     under contention as well as without it. See ErrChannelTokenTaken for why the lookup
//     alone is not enough and what closes the gap.
func (api *Api) RenameNotificationChannel(ctx context.Context, token string,
	newToken string) (*NotificationChannel, error) {
	if err := dcgraphql.ErrRenameTokenUnusable("notification channel", token, newToken); err != nil {
		return nil, err
	}
	matches, err := api.NotificationChannelsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	renamed := matches[0]
	// The no-op comes AFTER the load so that renaming a channel that does not exist is
	// still a not-found rather than a success that wrote nothing.
	if newToken == token {
		return renamed, nil
	}

	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		taken := make([]*NotificationChannel, 0, 1)
		if err := tx.Find(&taken, "token = ?", newToken).Error; err != nil {
			return err
		}
		if len(taken) > 0 {
			return ErrChannelTokenTaken(token, newToken)
		}
		// Only the token is written. The row was loaded BEFORE this transaction, so a
		// whole-row Save would rewrite every other column from that read, reverting a
		// concurrent edit (disabling the channel, say), and would INSERT the row again if
		// it had been deleted meanwhile. A deleted channel is a not-found instead.
		if err := rdb.UpdateLoaded(tx, renamed, renamed.UpdatedAt, map[string]any{"token": newToken}); err != nil {
			// The losing side of a race gets here rather than through the lookup above.
			// It must read the same as the uncontended refusal, because a caller cannot
			// write two error handlers for one condition that only differ by timing.
			// Any uniqueness conflict on this write is the token's: it is the only column.
			if conflict.Is(err) {
				return ErrChannelTokenTaken(token, newToken)
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Served as stored: the other columns are the current ones, not the earlier read's.
	stored, err := api.NotificationChannelsById(ctx, []uint{renamed.ID})
	if err != nil {
		return nil, err
	}
	if len(stored) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return stored[0], nil
}

// ErrChannelTokenTaken is the refusal a rename onto an occupied token produces, from
// EITHER of the two paths that can discover the occupation.
//
// 🔴 THE LOOKUP ABOVE CANNOT BE THE WHOLE ANSWER, AND SAYING SO IS THE POINT OF THIS
// FUNCTION EXISTING SEPARATELY. It runs inside the write's transaction, which is the right
// place for it — but at READ COMMITTED a SELECT cannot lock a row that does not exist yet.
// Two renames onto the same token, or a rename racing a create, both see zero rows; the
// second UPDATE then blocks on the partial unique index until the first commits and fails
// with a driver-level unique violation. Nothing is corrupted — the index predicate
// (deleted_at IS NULL) covers exactly the set the lookup queries, and channels are
// hard-deleted anyway — but without the translation below the loser would get the
// GraphQL boundary's NEUTRAL conflict sentence (with code CONFLICT) rather than this
// rename's own sentence, which is not what this API promises.
//
// So the lookup is the fast, common path and the index is the authority, and both are made
// to say the same sentence. It is a conflict.Error, so it carries extensions.code CONFLICT
// on either path.
func ErrChannelTokenTaken(token, newToken string) error {
	return conflict.Errorf("cannot rename notification channel %q to %q: that token is already "+
		"in use by another channel in this tenant", token, newToken)
}

// applyChannelSecret writes the channel's delivery secret to the store to match the
// request: a non-empty value is sealed (Put), and an explicit null OR an empty string
// clears it (Delete, idempotent). It centralizes the write-only secret handling shared by
// create and update, keyed by the channel's immutable id.
//
// 🔴 A nil secret here means CLEAR, not preserve, and NEITHER CALLER EVER PASSES ONE THAT
// MEANS ANYTHING ELSE. Create returns before reaching this function when request.Secret is
// nil, so "no secret was given" never arrives here at all; update reaches it only when
// request.Secret.Set, so a nil at that point is an explicit null the caller sent. Preserve
// is expressed by NOT CALLING THIS — which is what keeps the function from being given a
// meaning it does not implement.
func (api *Api) applyChannelSecret(ctx context.Context, tx *gorm.DB, id uint, secret *string) error {
	ref, err := ChannelSecretRef(ctx, id)
	if err != nil {
		return err
	}
	store, err := secrets.BindTx(api.Secrets, tx)
	if err != nil {
		return err
	}
	if secret == nil || *secret == "" {
		return store.Delete(ctx, ref)
	}
	return store.Put(ctx, ref, []byte(*secret))
}

// channelHasSecretAfter answers "will this channel hold a secret once this update lands":
// the request's value when it names the field (null or "" clears, as applyChannelSecret
// does), otherwise the store.
func (api *Api) channelHasSecretAfter(ctx context.Context, tx *gorm.DB, id uint, requested dcgraphql.OptionalString) (bool, error) {
	if requested.Set {
		return requested.Value != nil && *requested.Value != "", nil
	}
	ref, err := ChannelSecretRef(ctx, id)
	if err != nil {
		return false, err
	}
	store, err := secrets.BindTx(api.Secrets, tx)
	if err != nil {
		return false, err
	}
	return store.Exists(ctx, ref)
}

// ResolveDeliveryChannel reads the current destination and credential by immutable
// ID. A missing or disabled channel is no longer a route. The snapshot ends before
// the first adapter attempt, and all retries use the same pair.
func (api *Api) ResolveDeliveryChannel(ctx context.Context, planned *NotificationChannel) (*NotificationChannel, []byte, error) {
	ref, err := ChannelSecretRef(ctx, planned.ID)
	if err != nil {
		return nil, nil, err
	}
	var current *NotificationChannel
	var value []byte
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		var ch NotificationChannel
		if err := tx.Where("id = ? AND enabled = ?", planned.ID, true).Take(&ch).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		current = &ch
		store, err := secrets.BindTx(api.Secrets, tx)
		if err != nil {
			return err
		}
		value, err = store.Resolve(ctx, ref)
		if errors.Is(err, secrets.ErrSecretNotFound) {
			return nil // The adapter validates whether this channel needs a credential.
		}
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return current, value, nil
}

// NotificationChannelsById loads channels by numeric id.
func (api *Api) NotificationChannelsById(ctx context.Context, ids []uint) ([]*NotificationChannel, error) {
	return rdb.FindByIds[NotificationChannel](api.RDB.DB(ctx), ids)
}

// NotificationChannelsByToken loads channels by token.
func (api *Api) NotificationChannelsByToken(ctx context.Context, tokens []string) ([]*NotificationChannel, error) {
	found := make([]*NotificationChannel, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// NotificationChannels searches channels by criteria.
func (api *Api) NotificationChannels(ctx context.Context,
	criteria NotificationChannelSearchCriteria) (*NotificationChannelSearchResults, error) {
	results := make([]NotificationChannel, 0)
	pag, err := api.RDB.FindPage(ctx, &NotificationChannel{}, func(result *gorm.DB) *gorm.DB {
		if criteria.ChannelType != nil {
			result = result.Where("channel_type = ?", *criteria.ChannelType)
		}
		if criteria.Enabled != nil {
			result = result.Where("enabled = ?", *criteria.Enabled)
		}
		return result
	}, criteria.Pagination, &results)
	if err != nil {
		return nil, err
	}
	return &NotificationChannelSearchResults{Results: results, Pagination: pag}, nil
}

// DeleteNotificationChannel pins the resolved channel before checking its routing rules.
// Rule writes do not take this lock, so a rule can still be added after the reference check.
func (api *Api) DeleteNotificationChannel(ctx context.Context, token string) (bool, error) {
	matches, err := api.NotificationChannelsByToken(ctx, []string{token})
	if err != nil {
		return false, err
	}
	if len(matches) == 0 {
		return false, nil
	}
	id := matches[0].ID
	var deleted, sms bool
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		target := tx.Select("id", "token", "channel_type").Where("token = ?", token)
		channel, err := rdb.LockPinned[NotificationChannel](target, id, "UPDATE")
		if err != nil {
			return err
		}
		sms = channel.ChannelType == ChannelTypeSMS
		refs, err := countRulesForChannel(tx, id)
		if err != nil {
			return err
		}
		if refs > 0 {
			return ErrChannelInUse
		}
		// A save of a report locks this row FOR SHARE, so none can be added after the count.
		if err := tx.Model(&BoardReport{}).Where("channel_id = ?", id).Count(&refs).Error; err != nil {
			return err
		}
		if refs > 0 {
			return ErrChannelInUseByReport
		}
		result := tx.Unscoped().Delete(channel)
		deleted = result.RowsAffected > 0
		return result.Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil || !deleted {
		return false, err
	}
	// Remove the channel's delivery secret so a deleted channel leaves no orphaned
	// secret (Delete is idempotent, so a channel that never had one is a no-op). The
	// row is already hard-deleted at this point, so a failure to remove the (now
	// unreachable) secret must not report the channel as undeleted: log and continue.
	// The orphaned ciphertext is benign — ids are never recycled, so it can never be
	// resolved by a future channel.
	ref, err := ChannelSecretRef(ctx, id)
	if err != nil {
		return false, err
	}
	if err := api.Secrets.Delete(ctx, ref); err != nil {
		log.Warn().Err(err).Str("token", token).
			Msg("Deleted channel but failed to remove its stored secret (orphaned ciphertext)")
	}
	if sms {
		ref.Name += smsRecipientSuffix
		if err := api.Secrets.Delete(ctx, ref); err != nil {
			log.Warn().Err(err).Msg("Failed to remove the deleted channel's sms recipient fingerprint")
		}
	}
	// The signing keys go the same way; both slots, idempotent, same reasoning.
	if tenant, ok := core.TenantFromContext(ctx); ok {
		if err := api.channelKeyring().Delete(ctx, tenant, ChannelSigningBase(id)); err != nil {
			log.Warn().Err(err).Str("token", token).
				Msg("Deleted channel but failed to remove its signing secrets (orphaned ciphertext)")
		}
	}
	return true, nil
}
