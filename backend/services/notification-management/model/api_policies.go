// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sqlnull"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CreateNotificationPolicy creates a policy and its rule set atomically. Each
// rule's channel is resolved by token; an unknown channel token fails the whole
// write (no partial policy is left behind).
func (api *Api) CreateNotificationPolicy(ctx context.Context,
	request *NotificationPolicyCreateRequest) (*NotificationPolicy, error) {
	if err := validateJSONObject(request.Metadata, "metadata"); err != nil {
		return nil, err
	}
	if err := validateDeviceTypeScoping(request.DeviceTypeToken); err != nil {
		return nil, err
	}
	quiet, err := validateQuietHours(request.QuietHoursTimezone, request.QuietHoursSlots,
		request.QuietHoursBypassSeverity)
	if err != nil {
		return nil, err
	}

	// Converted out here, beside the validation it duplicates, rather than inside the
	// transaction. validateJSONObject above is strictly stronger — it requires an OBJECT,
	// not merely valid JSON — so this can never be the thing that fails; opening a
	// transaction to discover that would be work for an outcome already decided.
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	if err := validatePolicyRuleCount(request.Rules); err != nil {
		return nil, err
	}

	var created *NotificationPolicy
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		policy := &NotificationPolicy{
			TokenReference: rdb.TokenReference{Token: request.Token},
			NamedEntity: rdb.NamedEntity{
				Name:        rdb.NullStrOf(request.Name),
				Description: rdb.NullStrOf(request.Description),
			},
			MetadataEntity:       rdb.MetadataEntity{Metadata: metadataJSON},
			DeviceTypeToken:      rdb.NullStrOf(request.DeviceTypeToken),
			ThrottleSeconds:      sqlnull.Int64FromInt32(request.ThrottleSeconds),
			EscalateAfterSeconds: sqlnull.Int64FromInt32(request.EscalateAfterSeconds),
			MaxEscalations:       sqlnull.Int64FromInt32(request.MaxEscalations),
			Enabled:              request.Enabled,
			NotifyOnClear:        request.NotifyOnClear != nil && *request.NotifyOnClear,

			QuietHoursTimezone:       rdb.NullStrOf(quiet.timezone),
			QuietHoursSlots:          quiet.slots,
			QuietHoursBypassSeverity: rdb.NullStrOf(quiet.bypass),
		}
		if policy.NotifyOnClear {
			policy.NotifyOnClearSince = sql.NullTime{Time: time.Now().UTC(), Valid: true}
		}
		if err := tx.Create(policy).Error; err != nil {
			return err
		}
		rules, err := api.buildRules(tx, policy.ID, request.Rules)
		if err != nil {
			return err
		}
		if len(rules) > 0 {
			// Omit the Channel association: the rules carry a resolved Channel
			// pointer for the response, but the channel row already exists and must
			// not be re-saved by GORM's belongs-to upsert.
			if err := tx.Omit("Channel").Create(&rules).Error; err != nil {
				return err
			}
		}
		policy.Rules = derefRules(rules)
		created = policy
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateNotificationPolicy applies a PARTIAL update to the policy named by the token
// argument: a field the request omits is left alone, an explicit null clears it, and a
// value sets it. The input carries no token, so a policy's identity cannot move.
//
// 🔴 AN ABSENT `rules` LEAVES THE RULE SET EXACTLY AS IT IS — rows, ids and all. This is
// the substantive change. The previous shape ran the delete-and-reinsert unconditionally,
// so ANY edit — a name, a throttle, a metadata key — destroyed every rule and recreated
// it, and an edit that simply did not mention rules emptied the policy and returned
// success. For the service that carries alarms to humans, that is an alerting outage
// spelled as a metadata edit.
//
// 🔴 EVERYTHING THAT CAN REFUSE RESOLVES BEFORE ANYTHING IS WRITTEN. Malformed metadata,
// a cleared `enabled`, an unknown channel token or a mistyped severity inside a rule all
// fail the WHOLE update. The rule-set half is inside the transaction with the header
// write, so a rule that buildRules refuses rolls the header back with it.
//
// When expectedUpdatedAt is non-nil it is an optimistic-concurrency precondition, the
// same one updateDashboard, updateConnector and updateAiProvider take and enforced by the
// same core code (rdb.RefuseIfMoved, rdb.UpdateIfUnmoved): the update is refused with
// ErrConflict, and nothing is written, if the policy's updated_at is no longer the one
// the caller names. It matters most here because a `rules` list replaces the whole rule
// set, so two operators saving at once would otherwise silently lose one set. Without it
// the last write wins, as it always has.
//
// Every guarded save writes the header row and so moves updated_at — a rules-only edit
// too, which is what makes a rule change stale every other editor's copy. That includes
// an update that names nothing: this is the connectors and AI-providers shape, not the
// dashboard one, where an empty update writes nothing at all.
//
// The response is always the policy as re-read after the commit, so its updatedAt is the
// STORED one and can be sent straight back as the next precondition. The in-memory value
// gorm leaves behind is not: PostgreSQL keeps microseconds of the nanoseconds it was sent.
func (api *Api) UpdateNotificationPolicy(ctx context.Context, token string,
	request *NotificationPolicyUpdateRequest, expectedUpdatedAt *string) (*NotificationPolicy, error) {
	requestedRules, replaceRules := request.Rules.Requested()
	// Refuse oversized replacements before even preloading the stored channels.
	if replaceRules {
		if err := validatePolicyRuleCount(requestedRules); err != nil {
			return nil, err
		}
	}
	matches, err := api.NotificationPoliciesByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	policy := matches[0]

	enabled, err := request.Enabled.ApplyToRequired("enabled", policy.Enabled)
	if err != nil {
		return nil, err
	}
	notifyOnClear, err := request.NotifyOnClear.ApplyToRequired("notifyOnClear", policy.NotifyOnClear)
	if err != nil {
		return nil, err
	}
	metadata := request.Metadata.ApplyTo(dcgraphql.MetadataStr(policy.Metadata))
	if err := validateJSONObject(metadata, "metadata"); err != nil {
		return nil, err
	}
	// Converted out here, beside the validation it duplicates, rather than inside the
	// transaction. validateJSONObject above is strictly stronger — it requires an OBJECT,
	// not merely valid JSON — so this can never be the thing that fails; opening a
	// transaction to discover that would be work for an outcome already decided.
	metadataJSON, err := rdb.JSONInputOf("metadata", metadata)
	if err != nil {
		return nil, err
	}

	// Quiet hours are validated as they will be STORED: each field folded over the stored
	// value first, so a request that clears the zone but leaves the slots is refused as the
	// half-configured policy it would produce.
	//
	// Only when the request names one of them. A stored triple that no longer validates (a
	// hand-edited row, or a rule tightened since) is ignored by the dispatcher, which pages;
	// refusing every OTHER edit of such a policy would also refuse the one an operator most
	// needs then — disabling it — and leave it un-fixable short of rewriting its quiet hours.
	quietEdited := request.QuietHoursTimezone.Set || request.QuietHoursSlots.Set ||
		request.QuietHoursBypassSeverity.Set
	quietValues := func(p *NotificationPolicy) (quietHoursColumns, error) {
		return validateQuietHours(
			request.QuietHoursTimezone.ApplyTo(nullStrPtr(p.QuietHoursTimezone)),
			request.QuietHoursSlots.ApplyTo(dcgraphql.MetadataStr(p.QuietHoursSlots)),
			request.QuietHoursBypassSeverity.ApplyTo(nullStrPtr(p.QuietHoursBypassSeverity)))
	}
	var quiet quietHoursColumns
	if quietEdited {
		quiet, err = quietValues(policy)
		if err != nil {
			return nil, err
		}
	}
	quietChanged := quietEdited || request.Enabled.Set

	// The rule checks that need nothing but the request, run before the precondition so a
	// malformed request is refused as malformed whoever else is writing — reporting it as
	// stale would send the caller off to reload and retry a request that can never succeed.
	// This covers the VALUE checks only. The unknown-channel check needs the transaction,
	// so it stays in buildRules, and a stale request naming an unknown channel is refused
	// as stale; the retry then reports the channel. buildRules repeats these two checks:
	// it is the one choke point create and update share, and this is only an early-out.
	if replaceRules {
		for _, rr := range requestedRules {
			if err := validateSeverity(rr.Severity); err != nil {
				return nil, err
			}
			if _, err := validateStringArray(rr.Recipients, "recipients"); err != nil {
				return nil, err
			}
		}
	}

	if err := rdb.RefuseIfMoved(policy.UpdatedAt, expectedUpdatedAt, ErrConflict); err != nil {
		return nil, err
	}
	// Captured before the transaction: the header write below overwrites UpdatedAt in
	// memory, and the guard must name the version that was READ.
	readAt := policy.UpdatedAt

	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Quiet hours and the clear cut-off depend on other columns. Without
		// a version predicate, fold them against the current locked header.
		legacyCutoff := policy.NotifyOnClear && !policy.NotifyOnClearSince.Valid
		if expectedUpdatedAt == nil && (quietEdited || request.NotifyOnClear.Set || legacyCutoff) {
			var current NotificationPolicy
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, policy.ID).Error; err != nil {
				return err
			}
			policy = &current
			readAt = current.UpdatedAt
			if quietEdited {
				quiet, err = quietValues(policy)
				if err != nil {
					return err
				}
			}
		}

		cols := map[string]any{}
		if request.Name.Set {
			cols["name"] = request.Name.ApplyToNullString(policy.Name)
		}
		if request.Description.Set {
			cols["description"] = request.Description.ApplyToNullString(policy.Description)
		}
		if request.Metadata.Set {
			cols["metadata"] = metadataJSON
		}
		if request.ThrottleSeconds.Set {
			cols["throttle_seconds"] = request.ThrottleSeconds.ApplyToNullInt64(policy.ThrottleSeconds)
		}
		if request.EscalateAfterSeconds.Set {
			cols["escalate_after_seconds"] = request.EscalateAfterSeconds.ApplyToNullInt64(policy.EscalateAfterSeconds)
		}
		if request.MaxEscalations.Set {
			cols["max_escalations"] = request.MaxEscalations.ApplyToNullInt64(policy.MaxEscalations)
		}
		if request.Enabled.Set {
			cols["enabled"] = enabled
		}
		if request.QuietHoursTimezone.Set {
			cols["quiet_hours_timezone"] = rdb.NullStrOf(quiet.timezone)
		}
		if request.QuietHoursSlots.Set {
			cols["quiet_hours_slots"] = quiet.slots
		}
		if request.QuietHoursBypassSeverity.Set {
			cols["quiet_hours_bypass_severity"] = rdb.NullStrOf(quiet.bypass)
		}
		if request.NotifyOnClear.Set {
			cols["notify_on_clear"] = notifyOnClear
			if !notifyOnClear {
				cols["notify_on_clear_since"] = sql.NullTime{}
			} else if !policy.NotifyOnClear {
				cols["notify_on_clear_since"] = sql.NullTime{Time: time.Now().UTC(), Valid: true}
			}
		}
		// Pin the legacy fallback before moving updated_at.
		if policy.NotifyOnClear && !policy.NotifyOnClearSince.Valid && (!request.NotifyOnClear.Set || notifyOnClear) {
			cols["notify_on_clear_since"] = sql.NullTime{Time: readAt, Valid: true}
		}
		// Write the header first so a miss rolls back before touching any rules.
		if expectedUpdatedAt == nil {
			if err := rdb.UpdateLoaded(tx, policy, readAt, cols); err != nil {
				return err
			}
		} else {
			if len(cols) == 0 {
				// A rules-only or empty guarded edit must move the version too.
				cols["name"] = policy.Name
			}
			if err := rdb.UpdateIfUnmoved(tx, policy, readAt, cols, ErrConflict); err != nil {
				if err == ErrConflict {
					if miss := tx.Select("id").First(&NotificationPolicy{}, policy.ID).Error; miss != nil {
						return miss
					}
				}
				return err
			}
		}
		if quietChanged {
			// What this policy is holding was held under the OLD quiet hours. Bring every
			// such deferral due now, so the scheduler's next pass re-evaluates it against
			// the new ones: released if the policy is no longer quiet for it, held again
			// (to the new end) if it still is. Without this, shortening tonight's quiet
			// hours would still wait for the end of the stretch that held the page.
			// A legacy sender changes release_at alone. Only shorten a known
			// hold whose schedule is still intact. Unknown legacy rows keep
			// their existing deadline, just like an in-flight lease.
			now := time.Now()
			if err := tx.Model(&NotificationDeferral{}).Where("policy_id = ?", policy.ID).
				Where("release_at = hold_until").
				Where("lease_until IS NULL OR lease_until <= ?", rdb.WallNowExpr(tx, func() time.Time { return now })).
				Updates(map[string]any{"release_at": now, "updated_at": deferralVersionFloor(tx, "updated_at", now)}).Error; err != nil {
				return err
			}
		}
		if !replaceRules {
			// The caller said nothing about rules, so the stored rows stay as they are.
			return nil
		}
		// Replace the rule set: drop the old rows, insert the new ones.
		if err := tx.Unscoped().Where("policy_id = ?", policy.ID).Delete(&NotificationRule{}).Error; err != nil {
			return err
		}
		rules, err := api.buildRules(tx, policy.ID, requestedRules)
		if err != nil {
			return err
		}
		if len(rules) > 0 {
			// Omit the Channel association: the rules carry a resolved Channel
			// pointer for the response, but the channel row already exists and must
			// not be re-saved by GORM's belongs-to upsert.
			if err := tx.Omit("Channel").Create(&rules).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Serve the stored version and rules of the policy we wrote, even if its token was reused.
	reloaded, err := api.NotificationPoliciesById(ctx, []uint{policy.ID})
	if err != nil {
		return nil, err
	}
	if len(reloaded) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return reloaded[0], nil
}

// buildRules resolves each rule request to a NotificationRule owned by policyId,
// resolving the channel token to its id (fails closed on an unknown channel) and
// validating the severity against the alarm tier vocabulary and recipients as a JSON
// string array. It reads through tx, which already carries the tenant-scoped context,
// so the channel lookup is tenant-isolated.
//
// It is the single choke point for rule validation because BOTH policy create and
// policy update build their rules here — an update that NAMES a rule set replaces the
// stored one wholesale, so a check placed on the create path alone would let an edit
// reintroduce exactly what the create refused. Making `rules` optional did not add a
// second path: an absent rule set builds nothing rather than building it somewhere else.
func (api *Api) buildRules(tx *gorm.DB, policyId uint,
	requests []*NotificationRuleCreateRequest) ([]*NotificationRule, error) {
	if err := validatePolicyRuleCount(requests); err != nil {
		return nil, err
	}
	rules := make([]*NotificationRule, 0, len(requests))
	for _, rr := range requests {
		if err := validateSeverity(rr.Severity); err != nil {
			return nil, err
		}
		recipients, err := validateStringArray(rr.Recipients, "recipients")
		if err != nil {
			return nil, err
		}
		channel := &NotificationChannel{}
		if err := tx.Where("token = ?", rr.ChannelToken).First(channel).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return nil, fmt.Errorf("rule references unknown channel token %q", rr.ChannelToken)
			}
			return nil, err
		}
		if channel.ChannelType == ChannelTypeSMS && len(recipients) != 0 {
			return nil, errors.New("an sms rule cannot name recipients")
		}
		recipientsJSON, err := rdb.JSONInputOf("recipients", rr.Recipients)
		if err != nil {
			return nil, err
		}
		rules = append(rules, &NotificationRule{
			PolicyId:  policyId,
			Severity:  rr.Severity,
			ChannelId: channel.ID,
			// Carry the resolved channel so the create response renders it without a
			// reload (reads preload it; the update response is a reload); the Create
			// call Omits the association so this pointer never re-saves the channel row.
			Channel:    channel,
			Recipients: recipientsJSON,
		})
	}
	return rules, nil
}

// notificationPolicyQuery selects the live columns while the legacy scope column exists.
func notificationPolicyQuery(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{QueryFields: true})
}

// NotificationPoliciesById loads policies (with rules) by numeric id.
func (api *Api) NotificationPoliciesById(ctx context.Context, ids []uint) ([]*NotificationPolicy, error) {
	return rdb.FindByIds[NotificationPolicy](notificationPolicyQuery(api.RDB.DB(ctx)).Preload("Rules").Preload("Rules.Channel"), ids)
}

// NotificationPoliciesByToken loads policies (with rules) by token.
func (api *Api) NotificationPoliciesByToken(ctx context.Context, tokens []string) ([]*NotificationPolicy, error) {
	found := make([]*NotificationPolicy, 0)
	if err := rdb.FindByKeys(notificationPolicyQuery(api.RDB.DB(ctx)).Preload("Rules").Preload("Rules.Channel"), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// EnabledNotificationPolicies loads every enabled policy (with rules + channels) for
// the caller tenant. It is the dispatcher's read path (N.C): unpaginated because the
// dispatcher must weigh all of a tenant's policies against each alarm, and a tenant's
// policy set is small operator-authored configuration, not device-scale data.
func (api *Api) EnabledNotificationPolicies(ctx context.Context) ([]*NotificationPolicy, error) {
	found := make([]*NotificationPolicy, 0)
	result := notificationPolicyQuery(api.RDB.DB(ctx)).Preload("Rules").Preload("Rules.Channel").
		Where("enabled = ?", true).Find(&found)
	return found, result.Error
}

// NotificationPolicies searches policies (with rules) by criteria.
func (api *Api) NotificationPolicies(ctx context.Context,
	criteria NotificationPolicySearchCriteria) (*NotificationPolicySearchResults, error) {
	results := make([]NotificationPolicy, 0)
	pag, err := api.RDB.FindPage(ctx, &NotificationPolicy{}, func(result *gorm.DB) *gorm.DB {
		result = notificationPolicyQuery(result)
		if criteria.DeviceTypeToken != nil {
			result = result.Where("device_type_token_v2 = ?", *criteria.DeviceTypeToken)
		}
		if criteria.Enabled != nil {
			result = result.Where("enabled = ?", *criteria.Enabled)
		}
		return result.Preload("Rules").Preload("Rules.Channel")
	}, criteria.Pagination, &results)
	if err != nil {
		return nil, err
	}
	return &NotificationPolicySearchResults{Results: results, Pagination: pag}, nil
}

// DeleteNotificationPolicy hard-deletes a policy and its rules atomically.
func (api *Api) DeleteNotificationPolicy(ctx context.Context, token string) (bool, error) {
	matches, err := api.NotificationPoliciesByToken(ctx, []string{token})
	if err != nil {
		return false, err
	}
	if len(matches) == 0 {
		return false, nil
	}
	id := matches[0].ID
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Keep the lock order used by older deletes. A lost parent rolls back both child deletes.
		if err := tx.Unscoped().Where("policy_id = ?", id).Delete(&NotificationRule{}).Error; err != nil {
			return err
		}
		// A deleted policy pages nobody, including about what its quiet hours were holding.
		if err := tx.Where("policy_id = ?", id).Delete(&NotificationDeferral{}).Error; err != nil {
			return err
		}
		target := tx.Select("id", "token").Where("token = ?", token)
		policy, err := rdb.LockPinned[NotificationPolicy](target, id, "UPDATE")
		if err != nil {
			return err
		}
		result := tx.Unscoped().Delete(policy)
		if result.Error == nil && result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return result.Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// countRulesForChannel counts routing rules that reference the channel id. It is
// tenant-scoped by the query callback, so it only sees the caller's own rules.
func countRulesForChannel(tx *gorm.DB, channelId uint) (int64, error) {
	var n int64
	err := tx.Model(&NotificationRule{}).Where("channel_id = ?", channelId).Count(&n).Error
	return n, err
}

// derefRules flattens a slice of rule pointers into values for the returned
// aggregate (GraphQL resolvers read NotificationPolicy.Rules by value).
func derefRules(rules []*NotificationRule) []NotificationRule {
	out := make([]NotificationRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, *r)
	}
	return out
}

// nullStrPtr is the inverse of rdb.NullStrOf: nil for NULL, otherwise the value.
func nullStrPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}
