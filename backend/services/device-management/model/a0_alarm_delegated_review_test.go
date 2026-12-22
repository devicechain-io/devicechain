// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Exercise the complete model transaction in the ordinary gate. Only the
// user-management verdict is substituted.
type reviewAuthorityFunc func(context.Context, *DelegatedAlarmProposal) error

func (f reviewAuthorityFunc) AuthorizeDelegatedAlarmReview(ctx context.Context, row *DelegatedAlarmProposal) error {
	return f(ctx, row)
}

func newAlarmReview(t *testing.T) (delegatedAlarmRig, context.Context, *DelegatedAlarmProposal) {
	t.Helper()
	r := newDelegatedAlarmRig(t)
	r.authority.grant.Review.Authorities = []string{string(auth.AlarmDelegatedAckReview)}
	r.authority.grant.ProposerProof = submissionProof
	second := r.alarm
	second.ID, second.Token = 0, "alarm-two"
	second.OriginatorId = seedAnchorDevice(t, r.api, r.operator, "tenant", "other-pump")
	seedEdge(t, r.api, r.operator, "tenant", "other-edge", second.OriginatorId, r.relType, "customer", "acme")
	db := r.api.RDB.DB(r.operator)
	require.NoError(t, db.Create(&second).Error)
	already := r.alarm
	already.ID, already.Token, already.Acknowledged = 0, "already", true
	already.AcknowledgedBy.String, already.AcknowledgedBy.Valid = "earlier", true
	require.NoError(t, db.Create(&already).Error)
	r.req.AlarmTokens = []string{second.Token, already.Token, r.alarm.Token}
	row := r.submit(t, r.req, "review")
	ctx := auth.WithClaims(r.operator, &auth.Claims{
		Tenant: row.TenantId, TokenType: auth.TokenTypeAccess, Username: "reviewer", SessionID: "review-login",
		ScopeAnchors: []string{"customer:acme", "customer:globex"},
		Authorities:  []string{string(auth.AlarmDelegatedAckReview), string(auth.AlarmRead)},
	})
	r.api.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(ctx context.Context, stored *DelegatedAlarmProposal) error {
		if stored.Token != row.Token {
			return auth.ErrForbidden
		}
		return nil
	})
	return r, ctx, row
}

func (r delegatedAlarmRig) checkReviewUnchanged(t *testing.T) {
	t.Helper()
	db := r.api.RDB.DB(r.operator)
	var alarms []Alarm
	require.NoError(t, db.Order("token").Find(&alarms).Error)
	require.Len(t, alarms, 3)
	for _, alarm := range alarms {
		if alarm.Token == "already" {
			require.True(t, alarm.Acknowledged)
			require.Equal(t, "earlier", alarm.AcknowledgedBy.String)
			continue
		}
		require.False(t, alarm.Acknowledged)
		require.False(t, alarm.AcknowledgedBy.Valid)
		require.False(t, alarm.AcknowledgedTime.Valid)
	}
	var count int64
	require.NoError(t, db.Model(&PendingAlarmEvent{}).Count(&count).Error)
	require.Zero(t, count)
}

func (r delegatedAlarmRig) checkReviewRefused(t *testing.T) {
	t.Helper()
	r.checkReviewUnchanged(t)
	var count int64
	require.NoError(t, r.api.RDB.DB(r.operator).Model(&DelegatedAlarmDecision{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestDelegatedAlarmReviewConcurrentApprovals(t *testing.T) {
	r, ctx, row := newAlarmReview(t)
	review, err := r.api.DelegatedAlarmACKForReview(ctx, "acme", row.Token)
	require.NoError(t, err)
	require.Equal(t, "PENDING", review.Status)
	require.Equal(t, row.Digest, review.Digest)
	require.Len(t, review.Terms.Targets, 3)
	raw, err := json.Marshal(review)
	require.NoError(t, err)
	require.NotContains(t, string(raw), submissionProof)
	r.checkReviewRefused(t)

	// Both callers have read PENDING before either can start its write.
	ready, start := make(chan struct{}, 2), make(chan struct{})
	r.api.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(ctx context.Context, stored *DelegatedAlarmProposal) error {
		if _, final := ctx.Deadline(); !final {
			ready <- struct{}{}
			<-start
		}
		return nil
	})
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := r.api.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
			done <- err
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case err := <-done:
			t.Fatalf("review returned before live check: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("reviews did not reach live check")
		}
	}
	close(start)
	a, b := <-done, <-done
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.ErrorIs(t, b, actiongate.ErrNotPending)
	db := r.api.RDB.DB(r.operator)
	var decisions []DelegatedAlarmDecision
	require.NoError(t, db.Find(&decisions).Error)
	require.Len(t, decisions, 1)
	require.Equal(t, "APPROVED", decisions[0].Decision)
	require.Equal(t, "reviewer", decisions[0].Actor)
	require.Equal(t, row.Digest, decisions[0].Digest)
	require.Equal(t, row.Token, decisions[0].EffectRef)
	var alarms []Alarm
	require.NoError(t, db.Order("token").Find(&alarms).Error)
	require.Len(t, alarms, 3)
	require.Equal(t, "earlier", alarms[2].AcknowledgedBy.String)
	var events []PendingAlarmEvent
	require.NoError(t, db.Order("id").Find(&events).Error)
	require.Len(t, events, 2)
	for i, pending := range events {
		alarm := alarms[i]
		require.True(t, alarm.Acknowledged)
		require.Equal(t, "reviewer", alarm.AcknowledgedBy.String)
		require.True(t, alarm.AcknowledgedTime.Valid)
		var event AlarmStateChangeEvent
		require.NoError(t, json.Unmarshal(pending.Payload, &event))
		require.Equal(t, AlarmEventAcknowledged, event.EventType)
		require.Equal(t, alarm.Token, event.AlarmToken)
		require.True(t, event.Acknowledged)
		require.Equal(t, &alarm.AcknowledgedBy.String, event.AcknowledgedBy)
	}
}

func TestDelegatedAlarmReviewReject(t *testing.T) {
	r, ctx, row := newAlarmReview(t)
	result, err := r.api.RejectDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
	require.NoError(t, err)
	require.Equal(t, "REJECTED", result.Status)
	var decision DelegatedAlarmDecision
	require.NoError(t, r.api.RDB.DB(r.operator).Take(&decision).Error)
	require.Equal(t, "REJECTED", decision.Decision)
	require.Empty(t, decision.EffectRef)
	require.Equal(t, "reviewer", decision.Actor)
	_, err = r.api.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
	require.ErrorIs(t, err, actiongate.ErrNotPending)
	r.checkReviewUnchanged(t)
}

func TestDelegatedAlarmReviewLocalAuthority(t *testing.T) {
	r, ctx, row := newAlarmReview(t)
	calls := 0
	r.api.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(context.Context, *DelegatedAlarmProposal) error {
		calls++
		return nil
	})
	claims, _ := auth.ClaimsFromContext(ctx)
	for _, change := range []func(*auth.Claims){
		func(c *auth.Claims) { c.Authorities = []string{"*"} },
		func(c *auth.Claims) { c.Authorities = []string{string(auth.AlarmDelegatedAckReview)} },
		func(c *auth.Claims) { c.ScopeAnchors = []string{"customer:globex"} },
		func(c *auth.Claims) { c.Username = row.Principal },
		func(c *auth.Claims) { c.SessionID = auth.SessionID(row.SessionId) },
		func(c *auth.Claims) { c.Tenant = "other" },
	} {
		other := *claims
		change(&other)
		got, err := r.api.DelegatedAlarmACKForReview(auth.WithClaims(ctx, &other), "acme", row.Token)
		require.Error(t, err)
		require.Nil(t, got)
	}
	_, err := r.api.RejectDelegatedAlarmACK(r.ctx, "acme", row.Token, row.Digest)
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = r.api.ApproveDelegatedAlarmACK(ctx, "globex", row.Token, row.Digest)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Zero(t, calls)
	_, err = r.api.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, "different")
	require.ErrorIs(t, err, errDelegatedAlarmDigest)
	r.api.DelegatedAlarmReviewAuthority = nil
	_, err = r.api.RejectDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
	require.ErrorIs(t, err, actiongate.ErrPolicyUnavailable)
	r.checkReviewRefused(t)
}

func TestDelegatedAlarmReviewFullSet(t *testing.T) {
	for _, change := range []string{"transfer", "stamp", "position", "same timestamp", "raise time", "alarm identity", "device identity", "device token", "stored digest"} {
		t.Run(change, func(t *testing.T) {
			r, ctx, row := newAlarmReview(t)
			db := r.api.RDB.DB(r.operator)
			alarm := db.Model(&Alarm{}).Where("token = ?", r.alarm.Token)
			switch change {
			case "transfer":
				// The caller still sees the device through Globex.
				require.NoError(t, db.Where("token = ?", "acme-edge").Delete(&EntityRelationship{}).Error)
			case "stamp":
				require.NoError(t, alarm.Update("scope_anchors", rdb.Anchors{"customer:globex"}).Error)
			case "position":
				require.NoError(t, alarm.Update("position_derived", true).Error)
			case "same timestamp":
				require.NoError(t, alarm.Update("contributor_version", r.alarm.ContributorVersion+1).Error)
			case "raise time":
				require.NoError(t, alarm.Update("raised_time", r.alarm.RaisedTime.Add(time.Second)).Error)
			case "alarm identity":
				require.NoError(t, alarm.Update("id", 100).Error)
			case "device identity":
				require.NoError(t, db.Delete(&Device{Model: gorm.Model{ID: r.device}}).Error)
				replacement := seedAnchorDevice(t, r.api, r.operator, "tenant", "pump")
				seedEdge(t, r.api, r.operator, "tenant", "replacement", replacement, r.relType, "customer", "acme")
				require.NoError(t, alarm.Update("originator_id", replacement).Error)
			case "device token":
				require.NoError(t, db.Model(&Device{}).Where("id = ?", r.device).Update("token", "changed").Error)
			case "stored digest":
				row.Digest = "also-corrupted"
				require.NoError(t, db.Model(row).Update("digest", row.Digest).Error)
			}
			detail, err := r.api.DelegatedAlarmACKForReview(ctx, "acme", row.Token)
			require.Error(t, err)
			require.Nil(t, detail)
			for _, decide := range []func(context.Context, string, string, string) (*DelegatedAlarmReceipt, error){
				r.api.ApproveDelegatedAlarmACK, r.api.RejectDelegatedAlarmACK,
			} {
				got, err := decide(ctx, "acme", row.Token, row.Digest)
				require.Error(t, err)
				require.Nil(t, got)
				r.checkReviewRefused(t)
			}
		})
	}
}

func TestDelegatedAlarmReviewRollback(t *testing.T) {
	for _, failure := range []string{"membership revoked", "MFA expired", "late allow", "outbox", "reject revoked", "receipt expired"} {
		t.Run(failure, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, ctx, row := newAlarmReview(t)
				want := auth.ErrForbidden
				events, decisions, checks := 0, 0, 0
				switch failure {
				case "late allow":
					want = context.DeadlineExceeded
				case "outbox":
					want = errors.New("cannot queue second event")
				case "receipt expired":
					want = errProposalExpired
					require.NoError(t, r.api.RDB.DB(r.operator).Model(row).Update("expires_at", time.Now().Add(time.Second)).Error)
				}
				require.NoError(t, r.db.Callback().Create().After("gorm:create").Register("test:pending_review", func(tx *gorm.DB) {
					switch tx.Statement.Dest.(type) {
					case *PendingAlarmEvent:
						events++
						if failure == "outbox" && events == 2 {
							tx.AddError(want)
						}
					case *DelegatedAlarmDecision:
						decisions++
					}
				}))
				r.api.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(ctx context.Context, stored *DelegatedAlarmProposal) error {
					checks++
					require.Contains(t, string(stored.Terms), submissionProof)
					if checks == 1 {
						return nil
					}
					require.Equal(t, 1, decisions)
					deadline, bounded := ctx.Deadline()
					require.True(t, bounded)
					require.Equal(t, actiongate.CommitPointDeadline, time.Until(deadline))
					switch failure {
					case "late allow":
						time.Sleep(actiongate.CommitPointDeadline + time.Millisecond)
						return nil // The peer ignored cancellation.
					case "receipt expired":
						time.Sleep(time.Second)
						return nil
					case "MFA expired":
						step := auth.StepUp{MaxAge: 5 * time.Minute}
						at := time.Now().Add(-step.MaxAge)
						time.Sleep(time.Millisecond)
						if !auth.StepUpFreshAt([]string{auth.AmrOTP}, &at, step, time.Now()) {
							return auth.ErrForbidden
						}
						return nil
					default:
						// User-management no longer finds the live membership.
						return auth.ErrForbidden
					}
				})
				decide := r.api.ApproveDelegatedAlarmACK
				if failure == "reject revoked" {
					decide = r.api.RejectDelegatedAlarmACK
				}
				got, err := decide(ctx, "acme", row.Token, row.Digest)
				require.ErrorIs(t, err, want)
				require.Nil(t, got)
				if failure != "outbox" {
					require.Equal(t, 2, checks)
				}
				if failure != "reject revoked" {
					require.Equal(t, 2, events)
				}
				r.checkReviewRefused(t)
			})
		})
	}
}

func TestDelegatedAlarmReviewFenceBeforeWrites(t *testing.T) {
	r, ctx, row := newAlarmReview(t)
	require.NoError(t, r.db.AutoMigrate(&rdb.PurgedTenant{}))
	require.NoError(t, r.db.Create(&rdb.PurgedTenant{Token: row.TenantId, Epoch: time.Now(), PlantedAt: time.Now()}).Error)
	require.NoError(t, rdb.RegisterTenantFence(r.db))
	writes := 0
	count := func(*gorm.DB) { writes++ }
	require.NoError(t, r.db.Callback().Update().Before("*").Register("test:review_update", count))
	require.NoError(t, r.db.Callback().Create().Before("*").Register("test:review_insert", count))
	_, err := r.api.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	require.Zero(t, writes)
	r.checkReviewRefused(t)
}

func TestDelegatedAlarmReviewLockOrderAndCommitPoint(t *testing.T) {
	r, ctx, row := newAlarmReview(t)
	var locks []string
	// SQLite ignores FOR clauses. Inspect the operations sent to the dialect, and the
	// order each locked table is read in.
	require.NoError(t, r.db.Callback().Query().Before("gorm:query").Register("test:review_locks", func(tx *gorm.DB) {
		if lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking); ok {
			locks = append(locks, tx.Statement.Table+" "+lock.Strength)
			if lock.Options != "" {
				locks[len(locks)-1] += " " + lock.Options
			}
			if tx.Statement.Table != "delegated_alarm_proposals" {
				want := "id"
				if tx.Statement.Table == "alarms" {
					want = "token"
				}
				require.Equal(t, want, tx.Statement.Clauses["ORDER BY"].Expression.(clause.OrderBy).Columns[0].Column.Name, tx.Statement.Table)
			}
		}
	}))
	// Every statement kind, raw SQL included, after the final live verdict.
	w := watchCommitPointStatements(t, r.db)
	final := false
	r.api.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(ctx context.Context, stored *DelegatedAlarmProposal) error {
		if _, final = ctx.Deadline(); final {
			w.arm()
		}
		return nil
	})
	result, err := r.api.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
	w.armed = false
	require.NoError(t, err)
	require.True(t, final)
	require.Equal(t, "APPROVED", result.Status)
	require.NotEmpty(t, w.armedPools, "must observe the review transaction")
	require.Empty(t, w.statements, "statements after the final verdict: %v", w.statements)
	require.Equal(t, []string{
		"delegated_alarm_proposals UPDATE", "devices SHARE", "devices SHARE NOWAIT", "entity_relationships SHARE",
		"entity_relationship_types SHARE", "alarms UPDATE",
	}, locks)
}
