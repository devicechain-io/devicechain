// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// reviewIdentityIn is reviewIdentity in a tenant of the caller's own, so this test needs no
// truncation and leaves other tenants alone.
func reviewIdentityIn(tenant, name string) (context.Context, actiongate.Approver) {
	now := time.Now().UTC().Truncate(time.Second)
	claims := &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Username: name, SessionID: auth.SessionID("sid-" + name),
		Authorities: []string{string(auth.DeviceWrite), string(auth.DeviceRead), string(auth.EventRead)}, Amr: auth.AmrPasswordOTP(), MfaTime: jwt.NewNumericDate(now)}
	ctx := auth.WithClaims(core.WithTenant(context.Background(), tenant), claims)
	return ctx, actiongate.Approver{Sid: string(claims.SessionID), Principal: name, Amr: claims.Amr, MfaTime: &now, Claims: claims}
}

// hookComparer runs during the review's comparison, the long part that holds no lock.
type hookComparer struct {
	during func()
}

func (c *hookComparer) CompareRuleVersions(context.Context, CompareRequest) (*CompareResponse, error) {
	if c.during != nil {
		c.during()
	}
	result := `{"outcome":"PASSED"}`
	return &CompareResponse{Ok: true, Outcome: ReviewOutcomePassed, Result: result, ResultDigest: reviewHash([]byte(result)),
		InputDigest: "sha256:inputs", EngineBuild: "pg-test", Windows: []ReviewWindowResult{
			{Role: "INCIDENT", Stream: "resolved", FirstSeq: "1", LastSeq: "2"},
			{Role: "NORMAL", Stream: "resolved", FirstSeq: "3", LastSeq: "4"},
		}}, nil
}

// An automation review names its profile and baseline activation with no foreign key, and it
// is written after a comparison that holds no lock. A profile delete that wins during the
// comparison leaves it nothing to write; a review insert that wins is deleted with the profile's
// other unconsumed reviews. Either way no unconsumed review names a profile that is gone.
func TestClaimsV20DMReviewNeverOutlivesItsProfilePostgres(t *testing.T) {
	mgr := newPostgresRdbManager(t)
	api := NewApi(mgr)
	api.PrincipalStanding = &fakePrincipalStanding{}
	tenant := fmt.Sprintf("rvw%d", time.Now().UnixNano())
	sys := mgr.Database.WithContext(core.WithSystemContext(context.Background()))
	comparer := &hookComparer{}
	api.RuleComparer = comparer
	// A published profile whose rule then changed: a review of it runs the comparison.
	seed := func(token string) uint {
		before, _ := reviewIdentityIn(tenant, "before-baseline")
		profile := seedProfileWithRule(t, api, before, token, token+"-rule", true)
		_, err := api.PublishDeviceProfile(before, token, nil, nil, "before-baseline")
		require.NoError(t, err)
		editor, _ := reviewIdentityIn(tenant, "rule-editor")
		var rule DetectionRule
		require.NoError(t, api.RDB.DB(editor).Where("token = ?", token+"-rule").First(&rule).Error)
		rule.Definition = datatypes.JSON(`{"metric":"temp_c","threshold":25.5}`)
		require.NoError(t, api.RDB.DB(editor).Save(&rule).Error)
		return profile.ID
	}
	input := func(token string) RunAutomationReviewInput {
		in := reviewRunInput()
		in.ProfileToken = token
		in.RequestId = "request-" + token
		in.Expectations = []ReviewExpectation{{Window: "INCIDENT", Name: "catch", Expect: `{"raised":{"rule":"` + token + `-rule"}}`}}
		return in
	}
	unconsumed := func(id uint) int64 {
		var n int64
		require.NoError(t, sys.Model(&AutomationReview{}).Where("tenant_id = ? AND device_profile_id = ? AND state <> ?", tenant, id, ReviewStateConsumed).Count(&n).Error)
		return n
	}
	profiles := func(id uint) int64 {
		var n int64
		require.NoError(t, sys.Model(&DeviceProfile{}).Unscoped().Where("tenant_id = ? AND id = ?", tenant, id).Count(&n).Error)
		return n
	}
	deleter, _ := reviewIdentityIn(tenant, "deleter")

	t.Run("the delete wins during the comparison", func(t *testing.T) {
		id := seed("review-gone-read")
		var hookErr error
		comparer.during = func() {
			comparer.during = nil
			var deleted bool
			if deleted, hookErr = api.DeleteDeviceProfile(deleter, "review-gone-read"); hookErr == nil && !deleted {
				hookErr = errors.New("the profile was not deleted")
			}
		}
		creator, person := reviewIdentityIn(tenant, "review-creator")
		_, err := api.RunAutomationReview(creator, person, input("review-gone-read"))
		require.NoError(t, hookErr, "the profile was deleted while the review compared")
		require.ErrorIs(t, err, gorm.ErrRecordNotFound, "the profile is gone by the time the review is written")
		require.Zero(t, profiles(id))
		require.Zero(t, unconsumed(id), "no review names the deleted profile")
	})

	// A pod of the previous release saves a definition with the profile it read, which inserts a
	// deleted profile again under its id. Its activations do not come back, so the review's
	// baseline is gone although its profile is there.
	t.Run("the profile is deleted and written back during the comparison", func(t *testing.T) {
		id := seed("review-restored")
		var hookErr error
		comparer.during = func() {
			comparer.during = nil
			var stored DeviceProfile
			if hookErr = sys.Where("tenant_id = ? AND id = ?", tenant, id).Take(&stored).Error; hookErr != nil {
				return
			}
			if _, hookErr = api.DeleteDeviceProfile(deleter, "review-restored"); hookErr == nil {
				hookErr = sys.Create(&stored).Error
			}
		}
		creator, person := reviewIdentityIn(tenant, "review-creator")
		_, err := api.RunAutomationReview(creator, person, input("review-restored"))
		require.NoError(t, hookErr, "the profile was deleted and written back while the review compared")
		require.Equal(t, int64(1), profiles(id), "the profile is there again under its id")
		require.ErrorContains(t, err, "the baseline activation was removed while the review ran")
		require.Zero(t, unconsumed(id), "no review names a baseline that is gone")
	})

	t.Run("the review insert wins", func(t *testing.T) {
		id := seed("review-gone-race")
		type pauseKey struct{}
		var fired bool
		var deleted chan error
		hook := func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || !takesParentShare(tx, "device_profiles") {
				return
			}
			fired = true
			writer := backendPID(t, tx)
			deleted = make(chan error, 1)
			returned := make(chan error, 1)
			go func() {
				ok, err := api.DeleteDeviceProfile(deleter, "review-gone-race")
				if err == nil && !ok {
					err = errors.New("the profile was not deleted")
				}
				returned <- err
				deleted <- err
			}()
			waitForRowWaiter(t, sys, returned, "the profile delete, while a review naming the profile was being written,",
				writer, `%"device_profiles"%FOR NO KEY UPDATE%`)
		}
		queries := api.RDB.Database.Callback().Query()
		require.NoError(t, queries.After("gorm:query").Register("test:dm_review_profile_race", hook))
		t.Cleanup(func() { _ = queries.Remove("test:dm_review_profile_race") })
		creator, person := reviewIdentityIn(tenant, "review-creator")
		_, err := api.RunAutomationReview(context.WithValue(creator, pauseKey{}, true), person, input("review-gone-race"))
		require.NoError(t, err, "the review was written")
		require.True(t, fired)
		require.NoError(t, <-deleted, "the delete waited for the review and then deleted the profile")
		require.Zero(t, profiles(id))
		require.Zero(t, unconsumed(id), "the review went with its profile")
	})
}
