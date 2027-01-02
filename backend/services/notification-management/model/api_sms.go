// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SMSPolicy is what the operator allows (Preview). A tenant that is not listed sends no texts.
type SMSPolicy struct {
	Tenants map[string]SMSTenant
}

// SMSTenant is one tenant's allowance: the provider's address and how many texts a UTC day holds.
type SMSTenant struct {
	Origin     string
	DailyLimit int64
}

// Tenant answers what is allowed, or nothing for a tenant that is not listed or listed wrongly.
func (p *SMSPolicy) Tenant(id string) (SMSTenant, bool) {
	if p == nil {
		return SMSTenant{}, false
	}
	t, ok := p.Tenants[id]
	origin, err := ParseSMSOrigin(t.Origin)
	t.Origin = origin
	return t, ok && err == nil && t.DailyLimit > 0
}

// SMSAllowance returns the operator's current settings for the requesting tenant.
func (api *Api) SMSAllowance(ctx context.Context) (SMSTenant, bool) {
	id, ok := core.TenantFromContext(ctx)
	if !ok || id == "" {
		return SMSTenant{}, false
	}
	return api.SMS.Tenant(id)
}

// SMSUsage reads the same UTC day and effective ceiling that ClaimSMS charges.
func (api *Api) SMSUsage(ctx context.Context, limit int64) (int64, int64, error) {
	db := api.RDB.DB(ctx)
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return 0, 0, err
	}
	var rows []SMSDaily
	if err := db.Where("day = ?", smsDay(now)).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return limit, 0, err
	}
	return min(limit, rows[0].Ceiling), rows[0].Used, nil
}

// SMSStep identifies one text: one step of one cycle of one alarm. It is built from facts every
// replica, redelivery and delayed release reads the same, and never from the time of the attempt.
type SMSStep struct {
	AlarmToken string
	// Cycle is when the alarm was raised in this cycle.
	Cycle time.Time
	Kind  string
	// Ref tells steps of one kind apart: the time of a raise or an escalation in microseconds, a
	// reminder's tier, nothing for a clear.
	Ref int64
}

// PageKey names a step within the tenant's alarm state, independently of
// the phone that delivered it and the clock that recorded it.
func (s SMSStep) PageKey() string {
	return fmt.Sprintf("%d/%s/%d", smsMicros(s.Cycle), s.Kind, s.Ref)
}

// The kinds of step.
const (
	SMSStepRaised    = "RAISED"
	SMSStepEscalated = "ESCALATED"
	SMSStepReminder  = "REMINDER"
	SMSStepCleared   = "CLEARED"
)

// Why a text did not go out, or may not have, as stored with it.
const (
	SMSReasonCovered     = "COALESCED"
	SMSReasonLost        = "OWNERSHIP_LOST"
	SMSReasonCheck       = "OWNERSHIP_CHECK_FAILED"
	SMSReasonDailyLimit  = "DAILY_LIMIT"
	SMSReasonUnconfirmed = "UNCONFIRMED"
	SMSReasonRejected    = "REJECTED"
	SMSReasonEgress      = "EGRESS_BLOCKED"
	SMSReasonCredential  = "CREDENTIAL_REFUSED"
)

var (
	// ErrSMSNotAllowed: nothing was reserved, because the operator, the channel or the recipient's
	// consent does not allow a text right now.
	ErrSMSNotAllowed = errors.New("a text message is not allowed")
	errSMSDayTurned  = errors.New("the UTC day turned while the text message was reserved")
)

// smsClaimLease is how long a reserved text may still be on its way, which is longer than any
// dispatch may take. A row still SENDING after it was left by a sender that died.
const smsClaimLease = 2 * time.Minute

// SMSClaim is the answer to a reservation.
type SMSClaim struct {
	ID         uint
	ReservedAt time.Time
	// New is whether this call stored the row.
	New    bool
	Status string
	// Stranded is set once per row, for the call that found its sender dead and stored UNKNOWN.
	Stranded bool
	// Secret is the channel's sealed credential as it was when the text was reserved. It is set
	// only for a claim that is to be sent.
	Secret string
}

// Send is whether the caller has to submit this text now, once.
func (c *SMSClaim) Send() bool { return c.New && c.Status == SMSSending }

// ClaimSMS reserves one text for step through the channel, and with it a place under the tenant's
// daily limit, in one transaction. Of all callers with the same step exactly one gets a claim to
// send, and only after the commit is confirmed. A commit that is not answered returns an error, and
// if it did happen, the row stands for a text nobody sends.
//
// The reservation reads the channel, its consent and its credential under a lock that an edit waits
// for, so a revocation that has returned stops every later claim. What a claim uses of the limit is
// never given back, whatever becomes of the text.
//
// clock is used only where the database has none of its own (SQLite).
func (api *Api) ClaimSMS(ctx context.Context, channelID uint, step SMSStep, clock func() time.Time, covered ...SMSStep) (*SMSClaim, error) {
	var claim *SMSClaim
	err := errSMSDayTurned
	for try := 0; try < 3 && errors.Is(err, errSMSDayTurned); try++ {
		err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			var err error
			claim, err = api.claimSMS(ctx, tx, channelID, step, clock, covered...)
			return err
		})
	}
	if err != nil {
		return nil, err
	}
	return claim, nil
}

// claimSMS takes its locks in one order: the channel, the send, the day.
func (api *Api) claimSMS(ctx context.Context, tx *gorm.DB, channelID uint, step SMSStep, clock func() time.Time, covered ...SMSStep) (*SMSClaim, error) {
	// Serialize overlapping groups before touching any step, including a winner
	// already reserved by another policy. Never hold this lock through the POST.
	strength := "SHARE"
	if len(covered) > 0 {
		strength = "UPDATE"
	}
	channel, err := rdb.LockPinned[NotificationChannel](tx, channelID, strength)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("%w: the channel was deleted", ErrSMSNotAllowed)
	}
	if err != nil {
		return nil, err
	}
	send := &SMSSend{ChannelID: channelID, AlarmToken: step.AlarmToken, CycleUs: smsMicros(step.Cycle),
		Step: step.Kind, StepRef: step.Ref, Status: SMSSending}
	// Commit all losing keys with the winner. Even if only a losing deferral
	// survives, it cannot reserve another place or submit a different text.
	if len(covered) > 0 {
		now, err := rdb.WallNow(tx, clock)
		if err != nil {
			return nil, err
		}
		var rows []SMSSend
		for _, other := range covered {
			if other.Kind != step.Kind || other.Ref != step.Ref || smsMicros(other.Cycle) != send.CycleUs {
				rows = append(rows, SMSSend{ChannelID: channelID, AlarmToken: other.AlarmToken, CycleUs: smsMicros(other.Cycle),
					Step: other.Kind, StepRef: other.Ref, Status: SMSRefused, Reason: reasonOf(SMSReasonCovered),
					ReservedAt: now.UTC(), SettledAt: sql.NullTime{Time: now.UTC(), Valid: true}})
			}
		}
		if len(rows) > 0 {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
				return nil, err
			}
		}
	}
	// A step that already has its row keeps its outcome, whatever the channel looks like today.
	if prior, err := priorSMS(tx, send, clock); prior != nil || err != nil {
		return prior, err
	}
	limit, sealed, err := api.smsAllowed(ctx, tx, channel)
	if err != nil {
		return nil, err
	}
	now, err := rdb.WallNow(tx, clock)
	if err != nil {
		return nil, err
	}
	send.ReservedAt = now.UTC()
	stored := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(send)
	if stored.Error != nil {
		return nil, stored.Error
	}
	if stored.RowsAffected == 0 { // another replica reserved it since the read above
		prior, err := priorSMS(tx, send, clock)
		if err == nil && prior == nil {
			err = errors.New("a reserved text message could not be read back")
		}
		return prior, err
	}
	room, err := takeSMSPlace(tx, limit, smsDay(now), clock)
	if err != nil {
		return nil, err
	}
	if !room {
		return &SMSClaim{ID: send.ID, ReservedAt: send.ReservedAt, New: true, Status: SMSCapped}, tx.Model(&SMSSend{}).Where("id = ?", send.ID).
			Updates(map[string]any{"status": SMSCapped, "reason": SMSReasonDailyLimit, "settled_at": send.ReservedAt}).Error
	}
	return &SMSClaim{ID: send.ID, ReservedAt: send.ReservedAt, New: true, Status: SMSSending, Secret: sealed}, nil
}

// smsAllowed checks, under the channel's lock, everything a text needs, and returns the daily limit
// and the credential the text is sent with.
func (api *Api) smsAllowed(ctx context.Context, tx *gorm.DB, channel *NotificationChannel) (int64, string, error) {
	refuse := func(why any) (int64, string, error) {
		return 0, "", fmt.Errorf("%w: channel %q: %v", ErrSMSNotAllowed, channel.Token, why)
	}
	ref, err := ChannelSecretRef(ctx, channel.ID)
	if err != nil {
		return 0, "", err
	}
	allowed, ok := api.SMS.Tenant(ref.Tenant)
	if !ok {
		return refuse("text messages are not enabled for this tenant")
	}
	if channel.ChannelType != ChannelTypeSMS || !channel.Enabled {
		return refuse("it is not an enabled sms channel")
	}
	if _, err := ParseSMSConfig(channel.Token, dcgraphql.MetadataStr(channel.Config)); err != nil {
		return refuse(err)
	}
	store, err := secrets.BindTx(api.Secrets, tx)
	if err != nil {
		return 0, "", err
	}
	sealed, err := store.Resolve(ctx, ref)
	if err != nil && !errors.Is(err, secrets.ErrSecretNotFound) {
		return 0, "", err
	}
	cred, err := OpenSMSCredential(string(sealed))
	if err != nil {
		return refuse(err)
	}
	if cred.Origin != allowed.Origin {
		return refuse("its credential was saved for another provider address")
	}
	return allowed.DailyLimit, string(sealed), nil
}

// UnconfirmedSMS distinguishes a retry of this same event from a new
// notification inside the throttle window. A failed sibling still gets its turn.
func (api *Api) UnconfirmedSMS(ctx context.Context, step SMSStep) (bool, error) {
	var rows []SMSSend
	err := api.RDB.DB(ctx).Select("id").
		Where("alarm_token = ? AND cycle_us = ? AND step = ? AND step_ref = ? AND status IN ?",
			step.AlarmToken, smsMicros(step.Cycle), step.Kind, step.Ref, []string{SMSSending, SMSUnknown}).
		Limit(1).Find(&rows).Error
	return len(rows) > 0, err
}

// priorSMS reads the row a step already has, or nil. One whose sender is long gone becomes UNKNOWN.
func priorSMS(tx *gorm.DB, want *SMSSend, clock func() time.Time) (*SMSClaim, error) {
	var found []SMSSend
	if err := tx.Where("channel_id = ? AND alarm_token = ? AND cycle_us = ? AND step = ? AND step_ref = ?",
		want.ChannelID, want.AlarmToken, want.CycleUs, want.Step, want.StepRef).Limit(1).Find(&found).Error; err != nil || len(found) == 0 {
		return nil, err
	}
	claim := &SMSClaim{ID: found[0].ID, ReservedAt: found[0].ReservedAt, Status: found[0].Status}
	if claim.Status != SMSSending {
		return claim, nil
	}
	now, err := rdb.WallNow(tx, clock)
	if err != nil {
		return nil, err
	}
	if now.Sub(found[0].ReservedAt) < smsClaimLease {
		return claim, nil
	}
	marked := tx.Model(&SMSSend{}).Where("id = ? AND status = ?", claim.ID, SMSSending).
		Updates(map[string]any{"status": SMSUnknown, "reason": SMSReasonUnconfirmed, "settled_at": now.UTC()})
	claim.Status, claim.Stranded = SMSUnknown, marked.RowsAffected == 1
	return claim, marked.Error
}

// takeSMSPlace counts one text against the tenant's limit for day and reports whether there was
// room. The day's row is locked, so replicas take their places one after the other. A lower limit
// counts at once and a higher one from the next day: a day's ceiling never rises.
func takeSMSPlace(tx *gorm.DB, limit int64, day string, clock func() time.Time) (bool, error) {
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SMSDaily{Day: day, Ceiling: limit}).Error; err != nil {
		return false, err
	}
	var today SMSDaily
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("day = ?", day).Take(&today).Error; err != nil {
		return false, err
	}
	// Waiting for the row can last past midnight. Then the text belongs to the new day.
	now, err := rdb.WallNow(tx, clock)
	if err != nil {
		return false, err
	}
	if smsDay(now) != day {
		return false, errSMSDayTurned
	}
	ceiling, used := min(today.Ceiling, limit), today.Used
	room := used < ceiling
	if room {
		used++
	}
	return room, tx.Model(&SMSDaily{}).Where("day = ?", day).
		Updates(map[string]any{"ceiling": ceiling, "used": used}).Error
}

// SettleSMS stores what became of a text. Only its one sender calls it, and it may be repeated. It
// also replaces UNKNOWN: the sender has the provider's answer, a replay only saw it take long.
func (api *Api) SettleSMS(ctx context.Context, id uint, status, reason string) error {
	return api.RDB.DB(ctx).Model(&SMSSend{}).Where("id = ? AND status IN ?", id, []string{SMSSending, SMSUnknown}).
		Updates(map[string]any{"status": status, "reason": reasonOf(reason), "settled_at": time.Now().UTC()}).Error
}

// smsDay is the day a text counts on: always the UTC day, wherever the pod or its database runs.
func smsDay(now time.Time) string { return now.UTC().Format(time.DateOnly) }

// smsMicros is a time as a step stores it. PostgreSQL keeps microseconds, so an event's time and the
// same time read back from a row agree.
func smsMicros(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMicro()
}

// NewSMSStep builds a step told apart by the time it happened.
func NewSMSStep(alarm string, cycle time.Time, kind string, at time.Time) SMSStep {
	return SMSStep{AlarmToken: alarm, Cycle: cycle, Kind: kind, Ref: smsMicros(at)}
}

// NewSMSEscalation reserves three low bits for the destination severity.
// Tier numbers are part of the durable key. Zero denotes an unrecognized tier.
func NewSMSEscalation(alarm string, cycle, at time.Time, severity string) SMSStep {
	step := NewSMSStep(alarm, cycle, SMSStepEscalated, at)
	step.Ref = step.Ref*8 + int64(1+slices.Index(ruleSeverities, severity))
	return step
}
