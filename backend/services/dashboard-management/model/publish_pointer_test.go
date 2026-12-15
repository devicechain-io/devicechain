// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedDraft(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: defA})
	require.NoError(t, err)
}

func pointerOf(t *testing.T, api *Api, ctx context.Context, token string) *int32 {
	t.Helper()
	got, err := api.DashboardsByToken(ctx, []string{token})
	require.NoError(t, err)
	require.Len(t, got, 1)
	return got[0].PublishedVersion
}

// A dashboard that was never published serves nothing.
func TestAFreshDashboardHasNoPublishedVersion(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedDraft(t, api, ctx)
	assert.Nil(t, pointerOf(t, api, ctx, "d"))
}

// Publish is activate: each publish moves the pointer to the version it minted.
func TestPublishMovesThePointerToTheNewVersion(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedDraft(t, api, ctx)

	_, _, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", nil)
	require.NoError(t, err)
	if p := pointerOf(t, api, ctx, "d"); assert.NotNil(t, p) {
		assert.Equal(t, int32(1), *p)
	}

	_, _, err = api.PublishDashboard(ctx, "d", nil, nil, "alice", nil)
	require.NoError(t, err)
	if p := pointerOf(t, api, ctx, "d"); assert.NotNil(t, p) {
		assert.Equal(t, int32(2), *p)
	}
}

// Moving the pointer is not a draft edit: updatedAt is the draft's optimistic-concurrency
// token, and an author's next save must not conflict with their own publish.
func TestPublishLeavesTheDraftUpdatedAtUnchanged(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	created, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: defA})
	require.NoError(t, err)
	before := *util.FormatTime(created.UpdatedAt)

	time.Sleep(20 * time.Millisecond)
	_, dash, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", &before)
	require.NoError(t, err)

	assert.Equal(t, before, *util.FormatTime(dash.UpdatedAt), "the publish response must carry the unchanged updatedAt")
	stored, err := api.DashboardsByToken(ctx, []string{"d"})
	require.NoError(t, err)
	assert.Equal(t, before, *util.FormatTime(stored[0].UpdatedAt), "the stored updated_at moved on publish")

	// The author's very next save, holding the pre-publish baseline, must succeed.
	_, err = api.UpdateDashboard(ctx, "d", &DashboardUpdateRequest{Definition: util.OptionalStringOf(defB)}, &before)
	assert.NoError(t, err)
}

// Publish keeps the precondition it had, now checked against the locked row.
func TestStalePublishDoesNotMoveThePointer(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedDraft(t, api, ctx)

	_, _, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", strp("2000-01-01T00:00:00Z"))
	assert.ErrorIs(t, err, ErrConflict)
	assert.Nil(t, pointerOf(t, api, ctx, "d"))
}

// Activating an older version re-serves it and touches nothing of the draft.
func TestActivateReservesAnOlderVersionWithoutTouchingTheDraft(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedDraft(t, api, ctx)
	_, _, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", nil) // v1 = defA
	require.NoError(t, err)
	_, err = api.UpdateDashboard(ctx, "d", &DashboardUpdateRequest{Definition: util.OptionalStringOf(defB)}, nil)
	require.NoError(t, err)
	_, _, err = api.PublishDashboard(ctx, "d", nil, nil, "alice", nil) // v2 = defB
	require.NoError(t, err)
	_, err = api.UpdateDashboard(ctx, "d", &DashboardUpdateRequest{
		Definition: util.OptionalStringOf(`{"schemaVersion":1,"widgets":[{"id":"draft-only"}]}`)}, nil)
	require.NoError(t, err)
	draftBefore, err := api.DashboardsByToken(ctx, []string{"d"})
	require.NoError(t, err)

	time.Sleep(20 * time.Millisecond)
	activated, err := api.ActivateDashboardVersion(ctx, "d", 1)
	require.NoError(t, err)
	if assert.NotNil(t, activated.PublishedVersion) {
		assert.Equal(t, int32(1), *activated.PublishedVersion)
	}

	draftAfter, err := api.DashboardsByToken(ctx, []string{"d"})
	require.NoError(t, err)
	assert.JSONEq(t, string(draftBefore[0].Definition), string(draftAfter[0].Definition), "activate rewrote the draft")
	assert.Equal(t, *util.FormatTime(draftBefore[0].UpdatedAt), *util.FormatTime(draftAfter[0].UpdatedAt), "activate moved updatedAt")
	assert.Equal(t, *util.FormatTime(draftBefore[0].UpdatedAt), *util.FormatTime(activated.UpdatedAt))

	_, served, err := api.PublishedDashboard(ctx, "d")
	require.NoError(t, err)
	assert.JSONEq(t, defA, string(served.Definition))
}

func TestActivateAVersionThatDoesNotExistIsNotFound(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedDraft(t, api, ctx)
	_, _, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", nil)
	require.NoError(t, err)

	_, err = api.ActivateDashboardVersion(ctx, "d", 99)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	if p := pointerOf(t, api, ctx, "d"); assert.NotNil(t, p) {
		assert.Equal(t, int32(1), *p, "a refused activation moved the pointer")
	}
	_, err = api.ActivateDashboardVersion(ctx, "nope", 1)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// The published read serves the snapshot, not the draft, and refuses a never-published
// board with a typed error rather than a blank one.
func TestPublishedDashboardServesTheSnapshotNotTheDraft(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedDraft(t, api, ctx)

	_, _, err := api.PublishedDashboard(ctx, "d")
	assert.ErrorIs(t, err, ErrNotPublished)

	_, _, err = api.PublishDashboard(ctx, "d", nil, nil, "alice", nil)
	require.NoError(t, err)
	_, err = api.UpdateDashboard(ctx, "d", &DashboardUpdateRequest{Definition: util.OptionalStringOf(defB)}, nil)
	require.NoError(t, err)

	dash, version, err := api.PublishedDashboard(ctx, "d")
	require.NoError(t, err)
	assert.Equal(t, "d", dash.Token)
	assert.Equal(t, int32(1), version.Version)
	assert.JSONEq(t, defA, string(version.Definition))
}

func TestPublishedDashboardUnknownTokenIsNotFound(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, _, err := api.PublishedDashboard(ctx, "nope")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// Replace the dashboard after the caller has read its ID and published pointer.
// Version 1 of the replacement is history by the time the caller resumes.
func replaceAfterDashboardLookup(t *testing.T, api *Api, ctx context.Context) *Dashboard {
	t.Helper()
	seedDraft(t, api, ctx)
	_, original, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", nil)
	require.NoError(t, err)
	api.ShareTargets = allSharesExist{}
	var replacement Dashboard
	fired := false
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:reuse_token", func(tx *gorm.DB) {
		if fired || tx.Statement.Table != "dashboards" {
			return
		}
		fired = true
		ok, err := api.DeleteDashboard(ctx, "d")
		require.NoError(t, err)
		require.True(t, ok)
		d, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: defB})
		require.NoError(t, err)
		require.NotEqual(t, original.ID, d.ID)
		_, _, err = api.PublishDashboard(ctx, "d", nil, nil, "bob", nil)
		require.NoError(t, err)
		_, err = api.UpdateDashboard(ctx, "d", &DashboardUpdateRequest{Definition: util.OptionalStringOf(defA)}, nil)
		require.NoError(t, err)
		_, current, err := api.PublishDashboard(ctx, "d", nil, nil, "bob", nil)
		require.NoError(t, err)
		_, err = api.ShareDashboard(ctx, "d", []string{"customer:acme"})
		require.NoError(t, err)
		replacement = *current
	}))
	return &replacement
}

func TestDraftWritesNeverReturnAReusedToken(t *testing.T) {
	for _, tc := range []struct {
		name              string
		rollback, guarded bool
	}{
		{"update", false, false},
		{"guarded update", false, true},
		{"rollback", true, false},
		{"guarded rollback", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestApi(t)
			ctx := core.WithTenant(t.Context(), "acme")
			seedDraft(t, api, ctx)
			_, original, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", nil)
			require.NoError(t, err)
			var expected *string
			if tc.guarded {
				expected = util.FormatTime(original.UpdatedAt)
			}

			var replacement *Dashboard
			require.NoError(t, api.RDB.Database.Callback().Update().After("gorm:commit_or_rollback_transaction").
				Register("test:replace_after_write", func(tx *gorm.DB) {
					if tx.Statement.Table != "dashboards" || replacement != nil {
						return
					}
					require.NoError(t, tx.Error)
					require.EqualValues(t, 1, tx.RowsAffected)
					ok, err := api.DeleteDashboard(ctx, "d")
					require.NoError(t, err)
					require.True(t, ok)
					replacement, err = api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: `{"replacement":true}`})
					require.NoError(t, err)
				}))

			var got *Dashboard
			if tc.rollback {
				got, err = api.RollbackDashboard(ctx, "d", 1, expected)
			} else {
				got, err = api.UpdateDashboard(ctx, "d", &DashboardUpdateRequest{Definition: util.OptionalStringOf(defB)}, expected)
			}
			require.NotNil(t, replacement)
			require.NotEqual(t, original.ID, replacement.ID)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			assert.Nil(t, got)
			rows, err := api.DashboardsByToken(ctx, []string{"d"})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, replacement.ID, rows[0].ID)
			assert.JSONEq(t, string(replacement.Definition), string(rows[0].Definition))
			assert.True(t, rows[0].UpdatedAt.Equal(replacement.UpdatedAt))
		})
	}
}

func TestPublishedDashboardRechecksScopeBeforeReadingSnapshot(t *testing.T) {
	api := newTestApi(t)
	api.ShareTargets = allSharesExist{}
	author := core.WithTenant(t.Context(), "tenant-a")
	seedDraft(t, api, author)
	_, dash, err := api.PublishDashboard(author, "d", nil, nil, "alice", nil)
	require.NoError(t, err)
	_, err = api.ShareDashboard(author, "d", []string{"customer:acme"})
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(core.WithTenant(t.Context(), "tenant-b")).Create(&DashboardShare{
		DashboardID: dash.ID, AnchorKind: "customer", AnchorToken: "acme",
	}).Error)
	member := auth.WithClaims(author, &auth.Claims{TokenType: auth.TokenTypeAccess,
		Authorities: []string{string(auth.DashboardRead)}, ScopeAnchors: []string{"customer:acme"}})
	_, _, err = api.PublishedDashboard(member, "d")
	require.NoError(t, err)

	removed := false
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:unshare", func(tx *gorm.DB) {
		if !removed && tx.Statement.Table == "dashboards" && tx.RowsAffected == 1 {
			removed = true
			_, err := api.ShareDashboard(author, "d", nil)
			require.NoError(t, err)
		}
	}))
	got, snapshot, err := api.PublishedDashboard(member, "d")
	require.True(t, removed)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, got)
	require.Nil(t, snapshot)
	_, snapshot, err = api.PublishedDashboard(author, "d")
	require.NoError(t, err)
	require.JSONEq(t, defA, string(snapshot.Definition))
}

func TestPublishedDashboardDoesNotFollowAReusedToken(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	replacement := replaceAfterDashboardLookup(t, api, ctx)

	dash, version, err := api.PublishedDashboard(ctx, "d")
	require.NotZero(t, replacement.ID, "replacement hook did not run")
	if err == nil {
		assert.Equal(t, dash.ID, version.DashboardID)
		assert.Equal(t, *dash.PublishedVersion, version.Version)
		assert.JSONEq(t, defA, string(version.Definition), "replacement version 1 is author-only")
		return
	}
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Nil(t, dash)
	require.Nil(t, version)
}

func TestDeleteDashboardDoesNotFollowAReusedToken(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	replacement := replaceAfterDashboardLookup(t, api, ctx)

	deleted, err := api.DeleteDashboard(ctx, "d")
	require.NotZero(t, replacement.ID, "replacement hook did not run")
	require.NoError(t, err)
	assert.False(t, deleted)
	dash, current, err := api.PublishedDashboard(ctx, "d")
	require.NoError(t, err)
	assert.Equal(t, replacement.ID, dash.ID)
	assert.Equal(t, int32(2), current.Version)
	first, err := api.DashboardVersion(ctx, "d", 1)
	require.NoError(t, err)
	assert.JSONEq(t, defB, string(first.Definition))
	var shares []DashboardShare
	require.NoError(t, api.RDB.DB(ctx).Where("dashboard_id = ?", replacement.ID).Find(&shares).Error)
	require.Len(t, shares, 1)
	assert.Equal(t, "customer:acme", shares[0].Anchor())
}

func TestDashboardVersionReadsOneSnapshotBody(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedDraft(t, api, ctx)
	_, _, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", nil)
	require.NoError(t, err)

	v, err := api.DashboardVersion(ctx, "d", 1)
	require.NoError(t, err)
	assert.JSONEq(t, defA, string(v.Definition))
	_, err = api.DashboardVersion(ctx, "d", 2)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// Tenant scope: another tenant resolves none of the new reads or writes.
func TestPublishPointerIsTenantScoped(t *testing.T) {
	api := newTestApi(t)
	acme := core.WithTenant(context.Background(), "acme")
	other := core.WithTenant(context.Background(), "other")
	seedDraft(t, api, acme)
	_, _, err := api.PublishDashboard(acme, "d", nil, nil, "alice", nil)
	require.NoError(t, err)

	_, _, err = api.PublishedDashboard(other, "d")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.DashboardVersion(other, "d", 1)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.ActivateDashboardVersion(other, "d", 1)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// The lifecycle gate covers activate like every other write.
func TestActivateIsRefusedForADeletedTenant(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedDraft(t, api, ctx)
	_, _, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", nil)
	require.NoError(t, err)
	_, _, err = api.PublishDashboard(ctx, "d", nil, nil, "alice", nil)
	require.NoError(t, err)

	api.TenantDeleted = func(string) bool { return true }
	_, err = api.ActivateDashboardVersion(ctx, "d", 1)
	var deleted *TenantDeletedError
	assert.ErrorAs(t, err, &deleted)
}

// Two dashboards in ONE tenant: every version lookup must be confined to its own
// dashboard, not just to the tenant.
func TestVersionsAreConfinedToTheirOwnDashboard(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "a", Definition: defA})
	require.NoError(t, err)
	_, err = api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "b", Definition: defB})
	require.NoError(t, err)

	// a gets versions 1 and 2; b gets only version 1. Numbering is per dashboard.
	for i := 0; i < 2; i++ {
		_, _, err = api.PublishDashboard(ctx, "a", nil, nil, "alice", nil)
		require.NoError(t, err)
	}
	vb, _, err := api.PublishDashboard(ctx, "b", nil, nil, "alice", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(1), vb.Version, "b's first version was numbered from a's history")

	// Version 2 exists only on a: b may not activate it, nor read its body.
	_, err = api.ActivateDashboardVersion(ctx, "b", 2)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.DashboardVersion(ctx, "b", 2)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	if p := pointerOf(t, api, ctx, "b"); assert.NotNil(t, p) {
		assert.Equal(t, int32(1), *p)
	}

	// Each serves its own body at the same version number.
	_, served, err := api.PublishedDashboard(ctx, "a")
	require.NoError(t, err)
	assert.JSONEq(t, defA, string(served.Definition))
	_, served, err = api.PublishedDashboard(ctx, "b")
	require.NoError(t, err)
	assert.JSONEq(t, defB, string(served.Definition))
	body, err := api.DashboardVersion(ctx, "b", 1)
	require.NoError(t, err)
	assert.JSONEq(t, defB, string(body.Definition))

	// publishedAt is read from the right dashboard's row too.
	var a, b Dashboard
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "a").First(&a).Error)
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "b").First(&b).Error)
	at, err := api.PublishedAt(ctx, b.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, vb.CreatedAt.UnixMicro(), at.UnixMicro())
	_, err = api.PublishedAt(ctx, b.ID, 2)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.PublishedAt(ctx, a.ID, 2)
	assert.NoError(t, err)
}
