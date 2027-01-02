// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// smsRig is a tenant with one sms channel and one policy that routes every severity to it, announces
// clears and sends one reminder. The adapter is the real one, against a local TLS server.
type smsRig struct {
	t        *testing.T
	ctx      context.Context
	api      *model.Api
	n        *PolicyNotifier
	provider *smsProvider
	ledger   *memoryLedgerStore
	channel  *model.NotificationChannel
	policy   *model.NotificationPolicy
	clock    time.Time
	raised   *dmcontract.AlarmStateChangeEvent
}

func newSMSRig(t *testing.T, answer func(w http.ResponseWriter, call int)) *smsRig {
	t.Helper()
	r := &smsRig{t: t, ctx: tenantScoped(), api: fencedApi(t), provider: newSMSProvider(t, answer),
		ledger: &memoryLedgerStore{}, clock: insideQuiet}
	db := stateDB(r.api)
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	kek, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	require.NoError(t, err)
	r.api.Secrets = secrets.NewStore(db, kek)
	r.channel, r.policy = seedSMS(t, r.api, r.ctx, r.provider.URL, 100)
	r.restart()
	r.raised = r.event(dmcontract.AlarmEventRaised, "a1")
	return r
}

func TestSMSPreviewRollout(t *testing.T) {
	r := newSMSRig(t, func(http.ResponseWriter, int) { panic(http.ErrAbortHandler) })
	// Move Preview to another tenant. The old tenant still has a working
	// channel, consent and policy pointing at the same provider.
	tenant, _ := core.TenantFromContext(r.ctx)
	r.api.SMS.Tenants["west"] = r.api.SMS.Tenants[tenant]
	delete(r.api.SMS.Tenants, tenant)
	west := core.WithTenant(r.ctx, "west")
	writer := auth.WithClaims(west, &auth.Claims{Username: "ana"})
	secret := string(mustJSON(map[string]any{
		"accountId": "AC1", "authToken": smsToken, "from": smsFrom, "to": smsTo, "consent": true,
	}))
	_, err := r.api.CreateNotificationChannel(writer, &model.NotificationChannelCreateRequest{
		Token: "phone", ChannelType: model.ChannelTypeSMS, Enabled: true, Secret: &secret,
	})
	require.NoError(t, err)
	_, err = r.api.CreateNotificationPolicy(writer, &model.NotificationPolicyCreateRequest{
		Token: "p", Enabled: true,
		Rules: []*model.NotificationRuleCreateRequest{{Severity: model.SeverityAny, ChannelToken: "phone"}},
	})
	require.NoError(t, err)

	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	require.Zero(t, r.provider.posts(), "an unlisted tenant sent a text")
	require.Empty(t, r.sends())
	refused := r.attempts()
	require.Len(t, refused, 1)
	require.Equal(t, model.AttemptStatusRefused, refused[0].Status)

	r.ctx = west
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	require.Equal(t, 1, r.provider.posts())
	require.Equal(t, smsTo, r.provider.forms[0].Get("To"))
	require.Equal(t, "Major: alarm raised, k", r.provider.forms[0].Get("Body"))
	require.Equal(t, []string{"RAISED UNKNOWN"}, r.sends())
	attempts := r.attempts()
	require.Len(t, attempts, 2)
	require.Equal(t, model.AttemptStatusUnknown, attempts[1].Status)

	r.restart()
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	require.Equal(t, 1, r.provider.posts(), "replaying the alarm repeated an unconfirmed text")
	require.Equal(t, []string{"RAISED UNKNOWN"}, r.sends())
}

// seedSMS allows the tenant texts and stores its channel "phone" and policy "p".
func seedSMS(t *testing.T, api *model.Api, ctx context.Context, origin string, limit int64) (*model.NotificationChannel, *model.NotificationPolicy) {
	t.Helper()
	tenant, _ := core.TenantFromContext(ctx)
	origin, err := model.ParseSMSOrigin(origin)
	require.NoError(t, err)
	api.SMS = &model.SMSPolicy{Tenants: map[string]model.SMSTenant{tenant: {Origin: origin, DailyLimit: limit}}}
	ch := &model.NotificationChannel{ChannelType: model.ChannelTypeSMS, Enabled: true}
	ch.Token = "phone"
	require.NoError(t, api.RDB.DB(ctx).Create(ch).Error)
	ref, err := model.ChannelSecretRef(ctx, ch.ID)
	require.NoError(t, err)
	require.NoError(t, api.Secrets.Put(ctx, ref, []byte(smsSecret(t, origin))))
	p := escalatingPolicy("p", 60, 1)
	p.NotifyOnClear = true
	require.NoError(t, api.RDB.DB(ctx).Create(p).Error)
	rl := rule(model.SeverityAny, nil)
	rl.PolicyId, rl.ChannelId = p.ID, ch.ID
	require.NoError(t, api.RDB.DB(ctx).Create(&rl).Error)
	return ch, p
}

// restart replaces the notifier, as a new pod would: nothing it remembered is left.
func (r *smsRig) restart() {
	r.n = testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMS: r.provider.adapter()})
	r.n.api, r.n.store = r.api, r.api
	r.n.now = func() time.Time { return r.clock }
	r.n.Ledger = NewAttemptLedger(r.ledger, ledgerCounter())
	r.n.refused = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "deliveries_refused_total"}, []string{"reason"})
}

func (r *smsRig) event(kind dmcontract.AlarmEventType, alarm string) *dmcontract.AlarmStateChangeEvent {
	e := eventAt(kind, "MAJOR", r.clock)
	e.AlarmToken = alarm
	return e
}

func (r *smsRig) set(table any, column string, value any) {
	r.t.Helper()
	require.NoError(r.t, r.api.RDB.DB(r.ctx).Model(table).Where("1 = 1").UpdateColumn(column, value).Error)
}

// sends is every stored text as "STEP STATUS", oldest first.
func (r *smsRig) sends() []string {
	r.t.Helper()
	var rows []model.SMSSend
	require.NoError(r.t, r.api.RDB.DB(r.ctx).Order("id").Find(&rows).Error)
	out := make([]string, 0, len(rows))
	for _, s := range rows {
		out = append(out, s.Step+" "+s.Status)
	}
	return out
}

func (r *smsRig) attempts() []model.NotificationAttempt {
	r.n.Ledger.Wait(context.Background())
	return r.ledger.snapshot()
}

// addSMTP routes the policy to an e-mail channel as well.
func (r *smsRig) addSMTP(a ChannelAdapter) {
	r.t.Helper()
	ch := enabledChannel("smtp-1", model.ChannelTypeSMTP)
	ch.Config = nil
	require.NoError(r.t, r.api.RDB.DB(r.ctx).Create(ch).Error)
	rl := rule(model.SeverityAny, nil, "ops@x.com")
	rl.PolicyId, rl.ChannelId = r.policy.ID, ch.ID
	require.NoError(r.t, r.api.RDB.DB(r.ctx).Create(&rl).Error)
	r.n.adapters[model.ChannelTypeSMTP] = a
}

// The four ways an alarm step reaches a channel. before brings the alarm to the step and tells how
// many texts that took; send makes the step happen, and may be called again.
var smsPaths = map[string]struct {
	step   string
	before func(r *smsRig) int
	send   func(r *smsRig) error
}{
	"immediate": {"RAISED", func(*smsRig) int { return 0 },
		func(r *smsRig) error { return r.n.Notify(r.ctx, r.raised) }},
	"held": {"RAISED", func(r *smsRig) int {
		r.set(&model.NotificationPolicy{}, "quiet_hours_timezone", "Europe/Berlin")
		r.set(&model.NotificationPolicy{}, "quiet_hours_slots", datatypes.JSON(quietSlots))
		require.NoError(r.t, r.n.Notify(r.ctx, r.raised))
		require.Len(r.t, heldRows(r.t, r.api, r.ctx), 1)
		r.clock = quietEnds
		return 0
	}, func(r *smsRig) error { return r.n.ReleaseHeld(r.ctx, enabledPolicies(r.t, r.api, r.ctx), r.clock) }},
	"reminder": {"REMINDER", func(r *smsRig) int {
		require.NoError(r.t, r.n.Notify(r.ctx, r.raised))
		r.clock = r.clock.Add(2 * time.Minute)
		return 1
	}, func(r *smsRig) error {
		// The reservation of a sender that died has run out.
		require.NoError(r.t, r.api.RDB.DB(r.ctx).Model(&model.NotificationState{}).
			Where("pending_escalation_lease IS NOT NULL").
			UpdateColumn("pending_escalation_lease", sql.NullTime{Time: time.Now().Add(-time.Hour).UTC(), Valid: true}).Error)
		return r.n.Escalate(r.ctx, mustOpen(r.t, r.api, r.ctx), enabledPolicies(r.t, r.api, r.ctx), r.clock, 5)
	}},
	"clear": {"CLEARED", func(r *smsRig) int {
		require.NoError(r.t, r.n.Notify(r.ctx, r.raised))
		r.clock = r.clock.Add(2 * time.Minute)
		return 1
	}, func(r *smsRig) error {
		e := r.event(dmcontract.AlarmEventCleared, "a1")
		e.RaisedTime = r.raised.RaisedTime
		return r.n.Notify(r.ctx, e)
	}},
}

// dyingAdapter takes the pod down with the text, before or after the provider has it.
type dyingAdapter struct {
	ChannelAdapter
	after bool
}

func (d dyingAdapter) Deliver(ctx context.Context, ch *model.NotificationChannel, secret string, to []string, msg *RenderedNotification) error {
	if d.after {
		_ = d.ChannelAdapter.Deliver(ctx, ch, secret, to, msg)
	}
	panic("the pod is gone")
}

// Whatever becomes of a text, and however often its step comes back to whatever pod, it is
// submitted once.
func TestSMSIsSubmittedOncePerStepOnEveryPath(t *testing.T) {
	hangUp := func(w http.ResponseWriter, _ int) { panic(http.ErrAbortHandler) }
	reply := func(code int) func(http.ResponseWriter, int) {
		return func(w http.ResponseWriter, _ int) { w.WriteHeader(code) }
	}
	for path, p := range smsPaths {
		for name, c := range map[string]struct {
			answer func(http.ResponseWriter, int)
			dies   *dyingAdapter
			posts  int
			status string
		}{
			"accepted":          {reply(201), nil, 1, model.SMSAccepted},
			"refused":           {reply(400), nil, 1, model.SMSRefused},
			"answer lost":       {hangUp, nil, 1, model.SMSUnknown},
			"server error":      {reply(503), nil, 1, model.SMSUnknown},
			"dies after submit": {reply(201), &dyingAdapter{after: true}, 1, model.SMSUnknown},
			"dies before":       {reply(201), &dyingAdapter{}, 0, model.SMSUnknown},
		} {
			t.Run(path+"/"+name, func(t *testing.T) {
				stepping := false
				r := newSMSRig(t, func(w http.ResponseWriter, call int) {
					if !stepping {
						w.WriteHeader(http.StatusCreated)
						return
					}
					c.answer(w, call)
				})
				base := p.before(r)
				require.Equal(t, base, r.provider.posts())
				stepping = true
				if c.dies != nil {
					c.dies.ChannelAdapter = r.provider.adapter()
					r.n.adapters[model.ChannelTypeSMS] = *c.dies
					require.PanicsWithValue(t, "the pod is gone", func() { _ = p.send(r) })
				} else {
					require.NoError(t, p.send(r))
				}
				for range 3 {
					r.clock = r.clock.Add(5 * time.Minute)
					r.restart()
					require.NoError(t, p.send(r))
				}
				require.Equal(t, base+c.posts, r.provider.posts())
				want := c.status
				if path == "clear" && c.dies != nil {
					want = model.SMSSending // a clear is claimed once, so nobody comes back to read it
				}
				sends := r.sends()
				require.Len(t, sends, base+1)
				require.Equal(t, p.step+" "+want, sends[base])
				for _, a := range r.attempts() {
					require.Equal(t, 1, a.MaxAttempts)
				}
			})
		}
	}
}

// A text that may have gone counts as a page: the alarm keeps its reminders and its clear.
func TestSMSOfUnknownOutcomeKeepsTheAlarmGoing(t *testing.T) {
	for _, path := range []string{"immediate", "held"} {
		t.Run(path, func(t *testing.T) {
			r := newSMSRig(t, func(w http.ResponseWriter, call int) {
				if call == 1 {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(http.StatusCreated)
			})
			smsPaths[path].before(r)
			require.NoError(t, smsPaths[path].send(r))
			require.Empty(t, heldRows(t, r.api, r.ctx))
			require.Equal(t, int64(1), int64(mustOpen(t, r.api, r.ctx).NotifyCount))
			r.clock = r.clock.Add(2 * time.Minute)
			require.NoError(t, smsPaths["reminder"].send(r))
			require.Equal(t, 1, mustOpen(t, r.api, r.ctx).EscalationLevel)
			require.NoError(t, smsPaths["clear"].send(r))
			require.Equal(t, []string{"RAISED UNKNOWN", "REMINDER ACCEPTED", "CLEARED ACCEPTED"}, r.sends())
		})
	}
}

// A refused first text is nobody's page, and the alarm is not recorded as paged.
func TestSMSRefusedIsNotAPage(t *testing.T) {
	r := newSMSRig(t, func(w http.ResponseWriter, _ int) { w.WriteHeader(http.StatusForbidden) })
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	states, err := r.api.OpenNotificationStates(r.ctx)
	require.NoError(t, err)
	require.Empty(t, states)
}

// The other channels of the alarm keep their retries; the text is not repeated with them.
func TestSMSIsNotRepeatedWithASibling(t *testing.T) {
	for name, hangs := range map[string]bool{"accepted": false, "unknown": true} {
		t.Run(name, func(t *testing.T) {
			r := newSMSRig(t, func(w http.ResponseWriter, _ int) {
				if hangs {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(http.StatusCreated)
			})
			mail := &fakeAdapter{failTimes: 3}
			r.addSMTP(mail)
			require.Error(t, r.n.Notify(r.ctx, r.raised), "the failed e-mail is to be tried again")
			require.NoError(t, r.n.Notify(r.ctx, r.raised))
			require.Equal(t, 4, mail.calls)
			require.Equal(t, 1, r.provider.posts())
		})
	}
}

// A release that is repeated after the alarm's severity changed is still the same text.
func TestSMSStepIsTheHeldEventNotItsCurrentSeverity(t *testing.T) {
	r := newSMSRig(t, nil)
	severity := "MAJOR"
	until := quietEnds
	r.n.SuppressionLookup = suppressionFunc(func(context.Context, []string) (map[string]SuppressionStatus, error) {
		return map[string]SuppressionStatus{"a1": {State: "ACTIVE", Severity: severity}}, nil
	})
	lookup := r.n.SuppressionLookup
	e := r.event(dmcontract.AlarmEventEscalated, "a1")
	e.SuppressedUntil, e.SuppressionWindowToken = &until, "window-1"
	require.NoError(t, r.n.Notify(r.ctx, e))
	require.Len(t, heldRows(t, r.api, r.ctx), 1)
	r.clock = quietEnds.Add(time.Hour)
	r.n.adapters[model.ChannelTypeSMS] = dyingAdapter{r.provider.adapter(), true}
	require.Panics(t, func() { _ = smsPaths["held"].send(r) })
	severity = "MINOR"
	r.clock = r.clock.Add(5 * time.Minute)
	r.restart()
	r.n.SuppressionLookup = lookup
	require.NoError(t, smsPaths["held"].send(r))
	require.Empty(t, heldRows(t, r.api, r.ctx))
	require.Equal(t, 1, r.provider.posts())
	require.Equal(t, []string{"ESCALATED UNKNOWN"}, r.sends())
}

// One policy pages at once, another holds the same event: the phone gets one text.
func TestSMSOfAnImmediateAndAHeldPolicyIsOne(t *testing.T) {
	r := newSMSRig(t, nil)
	smsPaths["held"].before(r)
	now := policy("now")
	require.NoError(t, r.api.RDB.DB(r.ctx).Create(now).Error)
	rl := rule(model.SeverityAny, nil)
	rl.PolicyId, rl.ChannelId = now.ID, r.channel.ID
	require.NoError(t, r.api.RDB.DB(r.ctx).Create(&rl).Error)
	r.clock = insideQuiet
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	require.Equal(t, 1, r.provider.posts())
	r.clock = quietEnds
	require.NoError(t, smsPaths["held"].send(r))
	require.Empty(t, heldRows(t, r.api, r.ctx))
	require.Equal(t, 1, r.provider.posts())
}

func TestSMSOverTheDailyLimitIsRefusedAndNamed(t *testing.T) {
	r := newSMSRig(t, nil)
	tenant := r.api.SMS.Tenants["acme"]
	tenant.DailyLimit = 1
	r.api.SMS.Tenants["acme"] = tenant
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	other := r.event(dmcontract.AlarmEventRaised, "a2")
	require.NoError(t, r.n.Notify(r.ctx, other))
	r.clock = r.clock.Add(24 * time.Hour)
	require.NoError(t, r.n.Notify(r.ctx, other), "a redelivery on the next day is still the capped text")
	require.Equal(t, 1, r.provider.posts())
	require.Equal(t, []string{"RAISED ACCEPTED", "RAISED CAPPED"}, r.sends())
	require.Equal(t, 1.0, counterValue(t, r.n.refused, refusalReasonDailyLimit))
	var codes []string
	for _, a := range r.attempts() {
		codes = append(codes, fmt.Sprintf("%s %s/%s", a.AlarmToken, a.Status, a.ErrorCode.String))
	}
	require.ElementsMatch(t, []string{"a1 SENT/", "a2 NOT_ATTEMPTED/DAILY_LIMIT"}, codes)
}

// Nothing was reserved, so nothing can have been sent: this one is tried again.
func TestSMSIsRetriedWhenItCouldNotBeReserved(t *testing.T) {
	r := newSMSRig(t, nil)
	db := stateDB(r.api)
	require.NoError(t, db.Migrator().DropTable(&model.SMSDaily{}))
	require.Error(t, r.n.Notify(r.ctx, r.raised))
	require.Zero(t, r.provider.posts())
	require.Empty(t, r.sends())
	require.NoError(t, db.AutoMigrate(&model.SMSDaily{}))
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	require.Equal(t, 1, r.provider.posts())
}

// The write of the outcome is repeated, the text is not.
func TestSMSOutcomeIsStoredDespiteAFailedWrite(t *testing.T) {
	r := newSMSRig(t, nil)
	failures := 0
	require.NoError(t, stateDB(r.api).Callback().Update().Before("gorm:update").Register("fault:sms", func(tx *gorm.DB) {
		if tx.Statement.Table == "sms_sends" && failures < 2 {
			failures++
			_ = tx.AddError(errors.New("connection reset"))
		}
	}))
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	require.Equal(t, 2, failures)
	require.Equal(t, 1, r.provider.posts())
	require.Equal(t, []string{"RAISED ACCEPTED"}, r.sends())
}

// What may not be sent is refused before anything is reserved, and never retried.
func TestSMSThatIsNotAllowedReachesNobody(t *testing.T) {
	for name, edit := range map[string]func(r *smsRig){
		"not enabled":    func(r *smsRig) { r.api.SMS = nil },
		"tenant removed": func(r *smsRig) { delete(r.api.SMS.Tenants, "acme") },
		"no consent": func(r *smsRig) {
			ref, err := model.ChannelSecretRef(r.ctx, r.channel.ID)
			require.NoError(r.t, err)
			require.NoError(r.t, r.api.Secrets.Delete(r.ctx, ref))
		},
		"rule names a number": func(r *smsRig) {
			r.set(&model.NotificationRule{}, "recipients", datatypes.JSON(`["`+smsTo+`"]`))
		},
		"language not known": func(r *smsRig) {
			r.set(&model.NotificationChannel{}, "config", datatypes.JSON(`{"locale":"xx"}`))
		},
		"channel off": func(r *smsRig) { r.set(&model.NotificationChannel{}, "enabled", false) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newSMSRig(t, nil)
			logs := captureLogs(t)
			edit(r)
			require.NoError(t, r.n.Notify(r.ctx, r.raised))
			require.Zero(t, r.provider.posts())
			require.Empty(t, r.sends())
			requireNoSMSSecret(t, logs.String()+fmt.Sprintf("%+v", r.attempts()))
		})
	}
}

// The number and the credential stay out of the logs and the delivery history on every outcome.
func TestSMSLeavesNoNumberBehind(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter, int){
		"accepted": nil,
		"refused": func(w http.ResponseWriter, _ int) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"message":"%s is not a number of AC1"}`, smsTo)
		},
		"lost": func(http.ResponseWriter, int) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			r := newSMSRig(t, answer)
			require.NoError(t, r.n.Notify(r.ctx, r.raised))
			require.Equal(t, 1, r.provider.posts())
			rows := r.attempts()
			require.Len(t, rows, 1)
			if name == "lost" {
				require.Equal(t, model.AttemptStatusUnknown, rows[0].Status)
				require.Equal(t, model.AttemptErrorUnconfirmed, rows[0].ErrorCode.String)
			}
			requireNoSMSSecret(t, logs.String()+fmt.Sprintf("%+v", rows)+string(mustJSON(rows)))
		})
	}
}

// A rule's recipients are refused at planning. A number that gets further is refused as well, and not
// written to the delivery history.
func TestSMSRefusesAndForgetsARuleRecipient(t *testing.T) {
	r := newSMSRig(t, nil)
	msg := renderNotification(r.raised)
	tally := r.n.deliverAll(r.ctx, []delivery{{channel: r.channel, recipients: []string{smsTo}, policy: "p"}}, msg, "a1",
		model.AttemptTriggerAlarm)
	require.Equal(t, 1, tally.refused)
	require.Zero(t, r.provider.posts())
	rows := r.attempts()
	require.Len(t, rows, 1)
	requireNoSMSSecret(t, string(mustJSON(rows)))
}

// Every reminder is a step of its own, and so is the same alarm raised again.
func TestSMSReminderTiersAndCyclesAreSeparateSteps(t *testing.T) {
	r := newSMSRig(t, nil)
	r.set(&model.NotificationPolicy{}, "max_escalations", 2)
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	for range 2 {
		r.clock = r.clock.Add(2 * time.Minute)
		require.NoError(t, smsPaths["reminder"].send(r))
	}
	require.NoError(t, smsPaths["clear"].send(r))
	r.clock = r.clock.Add(time.Minute)
	require.NoError(t, r.n.Notify(r.ctx, r.event(dmcontract.AlarmEventRaised, "a1")))
	r.clock = r.clock.Add(2 * time.Minute)
	require.NoError(t, smsPaths["reminder"].send(r))
	require.Equal(t, 6, r.provider.posts())
	require.Equal(t, []string{"RAISED ACCEPTED", "REMINDER ACCEPTED", "REMINDER ACCEPTED", "CLEARED ACCEPTED",
		"RAISED ACCEPTED", "REMINDER ACCEPTED"}, r.sends())
}

// Interrupt both leases, both sides of the POST, settlement and each individual deletion.
// The older step is deliberately more severe than the newest event in the release.
func TestSMSHeldReleaseCrash(t *testing.T) {
	for _, shared := range []bool{true, false} {
		points := []string{"lease1", "lease2", "reserved", "posted", "settled", "recorded", "delete1", "delete2"}
		if !shared {
			points = append(points, "reserved2", "posted2", "settled2")
		}
		for _, stop := range points {
			t.Run(fmt.Sprintf("shared=%t/%s", shared, stop), func(t *testing.T) {
				r := newSMSRig(t, nil)
				db := r.api.RDB.DB(r.ctx)
				other := policy("other")
				require.NoError(t, db.Create(other).Error)
				channel := r.channel
				if !shared {
					channel = &model.NotificationChannel{ChannelType: model.ChannelTypeSMS, Enabled: true}
					channel.Token = "second"
					require.NoError(t, db.Create(channel).Error)
					ref, err := model.ChannelSecretRef(r.ctx, channel.ID)
					require.NoError(t, err)
					require.NoError(t, r.api.Secrets.Put(r.ctx, ref, []byte(smsSecret(t, r.provider.URL))))
				}
				rl := rule(model.SeverityAny, nil)
				rl.PolicyId, rl.ChannelId = other.ID, channel.ID
				require.NoError(t, db.Create(&rl).Error)
				strongest := r.raised
				strongest.Severity = "CRITICAL"
				last := r.event(dmcontract.AlarmEventEscalated, "a1")
				last.Severity, last.OccurredTime = "MINOR", r.clock.Add(2*time.Minute)
				for i, e := range []*dmcontract.AlarmStateChangeEvent{strongest, last} {
					id := []uint{other.ID, r.policy.ID}[i]
					require.NoError(t, r.api.DeferNotifications(r.ctx, []*model.NotificationDeferral{{
						PolicyId: id, AlarmToken: "a1", AlarmKey: e.AlarmKey, OccurredTime: e.OccurredTime,
						Severity: e.Severity, Event: mustJSON(e), ReleaseAt: quietEnds,
					}}))
				}
				r.clock = quietEnds
				leases, deletes, settlements := 0, 0, 0
				crash := func(point string) {
					if point == stop {
						stop = ""
						panic(point)
					}
				}
				cb := db.Callback()
				require.NoError(t, cb.Update().After("gorm:commit_or_rollback_transaction").Register("test:interrupt", func(tx *gorm.DB) {
					switch tx.Statement.Model.(type) {
					case *model.NotificationDeferral:
						leases++
						crash(fmt.Sprint("lease", leases))
					case *model.SMSSend:
						settlements++
						if settlements == 1 {
							crash("settled")
							if stop == "reserved2" || stop == "posted2" {
								r.n.adapters[model.ChannelTypeSMS] = dyingAdapter{r.provider.adapter(), stop == "posted2"}
							}
						} else {
							crash("settled2")
						}
					}
				}))
				require.NoError(t, cb.Delete().Before("gorm:begin_transaction").Register("test:recorded", func(tx *gorm.DB) {
					if _, ok := tx.Statement.Model.(*model.NotificationDeferral); ok {
						crash("recorded")
					}
				}))
				require.NoError(t, cb.Delete().After("gorm:commit_or_rollback_transaction").Register("test:finish", func(tx *gorm.DB) {
					if _, ok := tx.Statement.Model.(*model.NotificationDeferral); ok {
						deletes++
						crash(fmt.Sprint("delete", deletes))
					}
				}))
				if stop == "reserved" || stop == "posted" {
					r.n.adapters[model.ChannelTypeSMS] = dyingAdapter{r.provider.adapter(), stop == "posted"}
				}
				require.Panics(t, func() { _ = smsPaths["held"].send(r) })
				r.clock = r.clock.Add(time.Hour)
				r.restart()
				require.NoError(t, smsPaths["held"].send(r))
				require.Empty(t, heldRows(t, r.api, r.ctx))
				want := 2
				if shared {
					want = 1
				}
				var daily model.SMSDaily
				require.NoError(t, db.Take(&daily).Error)
				require.EqualValues(t, want, daily.Used)
				if stop == "reserved" || stop == "reserved2" {
					want--
				}
				require.Equal(t, want, r.provider.posts())
				state := mustOpen(t, r.api, r.ctx)
				require.EqualValues(t, 1, state.NotifyCount)
				require.Len(t, state.PagedTargetSet(), int(daily.Used))
				var rows []model.SMSSend
				require.NoError(t, db.Find(&rows).Error)
				require.Len(t, rows, 2)
				for _, row := range rows {
					if row.ChannelID == channel.ID && row.Status != model.SMSRefused {
						require.Equal(t, smsStepOf(strongest).Kind, row.Step)
						require.Equal(t, smsStepOf(strongest).Ref, row.StepRef)
					}
				}
				if shared && want > 0 {
					require.Contains(t, r.provider.forms[0].Get("Body"), "Critical")
				}
			})
		}
	}
}

func TestSMSConcurrentSeverities(t *testing.T) {
	r := newSMSRig(t, nil)
	e := r.event(dmcontract.AlarmEventEscalated, "a1")
	for _, severity := range []string{"MAJOR", "CRITICAL", "MAJOR", "CRITICAL"} {
		e.Severity = severity
		require.NoError(t, r.n.Notify(r.ctx, e))
	}
	require.Equal(t, 2, r.provider.posts())
}

func TestSMSUnknownBeforeSiblingRetry(t *testing.T) {
	r := newSMSRig(t, func(http.ResponseWriter, int) { panic(http.ErrAbortHandler) })
	mail := &fakeAdapter{failTimes: 3}
	r.addSMTP(mail)
	r.set(&model.NotificationPolicy{}, "throttle_seconds", 120)
	require.Error(t, r.n.Notify(r.ctx, r.raised))
	require.Equal(t, []string{"RAISED UNKNOWN"}, r.sends())
	state := mustOpen(t, r.api, r.ctx)
	require.Len(t, state.PagedTargetSet(), 1)
	require.EqualValues(t, 1, state.NotifyCount)
	r.clock = r.clock.Add(time.Minute)
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	require.Equal(t, 4, mail.calls)
	require.Equal(t, 1, r.provider.posts())
	retried := mustOpen(t, r.api, r.ctx)
	require.EqualValues(t, 1, retried.NotifyCount)
	require.Len(t, retried.PagedTargetSet(), 2)
	require.Equal(t, state.EscalationBaseAt, retried.EscalationBaseAt)
	require.NoError(t, smsPaths["clear"].send(r))
	require.Equal(t, 2, r.provider.posts())
}

func TestSMSReplayClock(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			r := newSMSRig(t, nil)
			smsPaths["held"].before(r)
			now := policy("now")
			require.NoError(t, r.api.RDB.DB(r.ctx).Create(now).Error)
			rl := rule(model.SeverityAny, nil)
			rl.PolicyId, rl.ChannelId = now.ID, r.channel.ID
			require.NoError(t, r.api.RDB.DB(r.ctx).Create(&rl).Error)
			r.clock = insideQuiet
			if missing {
				r.n.adapters[model.ChannelTypeSMS] = dyingAdapter{r.provider.adapter(), true}
				require.Panics(t, func() { _ = r.n.Notify(r.ctx, r.raised) })
				r.restart()
			} else {
				require.NoError(t, r.n.Notify(r.ctx, r.raised))
			}
			r.clock = quietEnds
			require.NoError(t, smsPaths["held"].send(r))
			state := mustOpen(t, r.api, r.ctx)
			require.EqualValues(t, 1, state.NotifyCount)
			require.True(t, state.EscalationBaseAt.Time.Equal(insideQuiet))
			require.True(t, state.LastNotifiedAt.Time.Equal(insideQuiet))
			require.Equal(t, 1, r.provider.posts())
		})
	}
}

func TestSMSOwnershipAfterReservation(t *testing.T) {
	for path, column := range map[string]string{"reminder": "acknowledged_at", "clear": "clear_notified_at"} {
		t.Run(path, func(t *testing.T) {
			r := newSMSRig(t, nil)
			base := smsPaths[path].before(r)
			db := r.api.RDB.DB(r.ctx)
			require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:takeover", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*model.SMSDaily); ok {
					require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Model(&model.NotificationState{}).
						Where("alarm_token = ?", "a1").UpdateColumn(column, time.Now().Add(time.Hour).UTC()).Error)
				}
			}))
			require.NoError(t, smsPaths[path].send(r))
			require.Equal(t, base, r.provider.posts())
			require.Equal(t, smsPaths[path].step+" REFUSED", r.sends()[base])
			var daily model.SMSDaily
			require.NoError(t, db.Take(&daily).Error)
			require.EqualValues(t, base+1, daily.Used)
		})
	}
}

func TestSMSReminderUnknownGetsClearDespiteMailFailure(t *testing.T) {
	r := newSMSRig(t, func(w http.ResponseWriter, call int) {
		if call == 1 {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(http.StatusCreated)
	})
	mail := &fakeAdapter{}
	r.addSMTP(mail)
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(r.channel).UpdateColumn("enabled", false).Error)
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	require.Empty(t, r.sends())
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(r.channel).UpdateColumn("enabled", true).Error)
	r.clock = r.clock.Add(2 * time.Minute)
	mail.failTimes = 4
	require.Error(t, smsPaths["reminder"].send(r))
	require.Equal(t, 4, mail.calls)
	require.Equal(t, []string{"REMINDER UNKNOWN"}, r.sends())
	require.Equal(t, 1, mustOpen(t, r.api, r.ctx).EscalationLevel)
	require.NoError(t, smsPaths["clear"].send(r))
	require.Equal(t, []string{"REMINDER UNKNOWN", "CLEARED ACCEPTED"}, r.sends())
}

func TestSMSRetryRespectsEarlierThrottle(t *testing.T) {
	r := newSMSRig(t, func(http.ResponseWriter, int) { panic(http.ErrAbortHandler) })
	db := r.api.RDB.DB(r.ctx)
	seedRoute(t, r.api, r.ctx, "mail", false, model.SeverityAny, "mail", model.ChannelTypeSMTP)
	require.NoError(t, db.Model(&model.NotificationPolicy{}).Where("token = ?", "mail").UpdateColumn("throttle_seconds", 120).Error)
	require.NoError(t, db.Model(r.policy).UpdateColumn("throttle_seconds", 30).Error)
	mail := &fakeAdapter{}
	r.n.adapters[model.ChannelTypeSMTP] = mail
	require.NoError(t, db.Model(r.policy).UpdateColumn("enabled", false).Error)
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	require.Equal(t, 1, mail.calls)
	require.NoError(t, smsPaths["clear"].send(r))
	require.NoError(t, db.Model(r.policy).UpdateColumn("enabled", true).Error)
	seedRoute(t, r.api, r.ctx, r.policy.Token, false, model.SeverityAny, "hook", model.ChannelTypeWebhook)
	hook := &fakeAdapter{failTimes: 3}
	r.n.adapters[model.ChannelTypeWebhook] = hook
	r.clock = r.clock.Add(time.Minute)
	again := r.event(dmcontract.AlarmEventRaised, "a1")
	require.Error(t, r.n.Notify(r.ctx, again))
	require.Equal(t, []string{"RAISED UNKNOWN"}, r.sends())
	require.Equal(t, 3, hook.calls)
	require.Equal(t, 1, mail.calls)
	seedRoute(t, r.api, r.ctx, "late", false, model.SeverityAny, "other", model.ChannelTypeSMTP)
	r.restart()
	r.n.adapters[model.ChannelTypeSMTP], r.n.adapters[model.ChannelTypeWebhook] = mail, hook
	require.NoError(t, r.n.Notify(r.ctx, again))
	require.Equal(t, 4, hook.calls)
	require.Equal(t, 1, r.provider.posts())
	require.Equal(t, 1, mail.calls, "the first pass suppressed mail")
}

func TestSMSReleaseUsesLiveSeverity(t *testing.T) {
	r := newSMSRig(t, nil)
	r.n.SuppressionLookup = suppressionFunc(func(context.Context, []string) (map[string]SuppressionStatus, error) {
		return map[string]SuppressionStatus{"a1": {State: "ACTIVE", Severity: "MINOR"}}, nil
	})
	e := r.event(dmcontract.AlarmEventEscalated, "a1")
	until := quietEnds
	e.SuppressedUntil, e.SuppressionWindowToken = &until, "window-1"
	require.NoError(t, r.n.Notify(r.ctx, e))
	require.Len(t, heldRows(t, r.api, r.ctx), 1)
	r.clock = quietEnds.Add(time.Hour)
	require.NoError(t, smsPaths["held"].send(r))
	require.Equal(t, []string{"ESCALATED ACCEPTED"}, r.sends())
	var send model.SMSSend
	require.NoError(t, r.api.RDB.DB(r.ctx).Take(&send).Error)
	require.Equal(t, smsStepOf(e).Ref, send.StepRef)
	require.Equal(t, "Minor: alarm raised, k", r.provider.forms[0].Get("Body"))
}

func TestSMSClearRetriesOwnershipRead(t *testing.T) {
	for _, outages := range []int{1, 2} {
		t.Run(fmt.Sprint(outages), func(t *testing.T) {
			r := newSMSRig(t, nil)
			smsPaths["clear"].before(r)
			db := r.api.RDB.DB(r.ctx)
			reserved, failures := false, 0
			require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:reserved", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*model.SMSDaily); ok {
					reserved = true
				}
			}))
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:read", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*[]*model.NotificationState); ok && reserved && failures < outages {
					failures++
					tx.AddError(errors.New("transient ownership read error"))
				}
			}))
			require.NoError(t, smsPaths["clear"].send(r))
			require.Equal(t, outages, failures)
			if outages == 2 {
				require.Equal(t, []string{"RAISED ACCEPTED", "CLEARED REFUSED"}, r.sends())
				require.Equal(t, 1, r.provider.posts())
				return
			}
			require.NoError(t, smsPaths["clear"].send(r))
			require.Equal(t, []string{"RAISED ACCEPTED", "CLEARED ACCEPTED"}, r.sends())
			require.Equal(t, 2, r.provider.posts())
			var daily model.SMSDaily
			require.NoError(t, db.Take(&daily).Error)
			require.EqualValues(t, 2, daily.Used)
		})
	}
}

func TestSMSRecoverLaterEscalation(t *testing.T) {
	r := newSMSRig(t, nil)
	require.NoError(t, r.n.Notify(r.ctx, r.raised))
	r.clock = r.clock.Add(2 * time.Minute)
	e := r.event(dmcontract.AlarmEventEscalated, "a1")
	e.RaisedTime, e.Severity = r.raised.RaisedTime, "CRITICAL"
	db := r.api.RDB.DB(r.ctx)
	stop := true
	require.NoError(t, db.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("test:stop", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*model.SMSSend); ok && stop {
			stop = false
			panic("accepted before state write")
		}
	}))
	require.PanicsWithValue(t, "accepted before state write", func() { _ = r.n.Notify(r.ctx, e) })
	require.Equal(t, []string{"RAISED ACCEPTED", "ESCALATED ACCEPTED"}, r.sends())
	require.EqualValues(t, 1, mustOpen(t, r.api, r.ctx).NotifyCount)
	r.restart()
	r.clock = r.clock.Add(10 * time.Second)
	for range 2 {
		require.NoError(t, r.n.Notify(r.ctx, e))
		state := mustOpen(t, r.api, r.ctx)
		require.EqualValues(t, 2, state.NotifyCount)
		require.True(t, state.EscalationBaseAt.Time.Equal(e.OccurredTime))
	}
	require.NoError(t, smsPaths["reminder"].send(r))
	require.Equal(t, 2, r.provider.posts())
}
