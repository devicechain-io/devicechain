// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func storedVersionAuthors(t *testing.T, r *rig, version int32) *string {
	t.Helper()
	var v intentAuthorship
	err := r.api.RDB.DB(tenantCtx(tenantA)).Where("intent_id = ? AND version = ?", r.id, version).Find(&v).Error
	require.NoError(t, err)
	if !v.Authors.Valid {
		return nil
	}
	return &v.Authors.String
}

// An older pod's publish leaves the draft binding of the window it closed in place, and an
// older pod's edit loses the set. A draft equal to the latest published version holds no
// unpublished work, so the next edit restarts the window with that editor alone.
func TestAuthorWindowRestartsWhenTheDraftEqualsThePublishedVersion(t *testing.T) {
	r := newRig(t, sqliteStorage(t), mixedFleet(), "window-restart", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	const alice, bob = "alice@example.test", "bob@example.test"

	// After an older pod's publish: the draft equals the published version but still carries
	// a binding that names Alice, who edited before the previous publication.
	require.NoError(t, r.st.raw("UPDATE intent_authorship SET draft_authors = ? WHERE version = 0 AND intent_id = ?",
		bindDraftAuthors(r.in.DraftDigest.String, []string{alice}).String, r.id))
	draft, err := api.ReplaceDraft(ctx, token, string(doc(spec{value: "41"})), r.in.DraftDigest.String, bob)
	require.NoError(t, err)
	authors, err := draft.authors(api.RDB.DB(ctx), 0)
	require.NoError(t, err)
	require.Equal(t, []string{bob}, authors)
	published, err := api.Publish(ctx, token, draft.DraftDigest.String, "publisher@example.test")
	require.NoError(t, err)
	require.JSONEq(t, `["`+bob+`"]`, *storedVersionAuthors(t, r, published.PublishedVersion.Int32))

	// A pre-upgrade state: published, draft equal to it, author set unknown. One changed
	// publication is enough to record authors.
	require.NoError(t, r.st.raw("UPDATE intent_authorship SET draft_authors = NULL WHERE version = 0 AND intent_id = ?", r.id))
	draft, err = api.ReplaceDraft(ctx, token, string(doc(spec{value: "42"})), published.DraftDigest.String, bob)
	require.NoError(t, err)
	published, err = api.Publish(ctx, token, draft.DraftDigest.String, "publisher@example.test")
	require.NoError(t, err)
	require.JSONEq(t, `["`+bob+`"]`, *storedVersionAuthors(t, r, published.PublishedVersion.Int32))
}

// An unpublished foreign edit is never trusted: an older pod's edit that leaves the draft
// different from the published version keeps the author set unknown through later edits.
func TestAuthorWindowStaysUnknownAfterAnOlderPodsUnpublishedEdit(t *testing.T) {
	r := newRig(t, sqliteStorage(t), mixedFleet(), "window-unknown", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	const bob = "bob@example.test"

	// An older pod edits to B (the trigger clears the binding) and a new pod continues from B.
	other := doc(spec{value: "41"})
	_, otherDigest, err := draftOf(string(other), api.admissionSnapshot())
	require.NoError(t, err)
	require.NoError(t, r.st.raw("UPDATE intents SET draft_spec = ?, draft_digest = ? WHERE id = ?", string(other), otherDigest, r.id))
	draft, err := api.ReplaceDraft(ctx, token, string(doc(spec{value: "42"})), otherDigest, bob)
	require.NoError(t, err)
	authors, err := draft.authors(api.RDB.DB(ctx), 0)
	require.NoError(t, err)
	require.Nil(t, authors, "the foreign edit was never published, so nobody may be trusted as its author")
	next, err := api.Publish(ctx, token, draft.DraftDigest.String, "publisher@example.test")
	require.NoError(t, err)
	require.Nil(t, storedVersionAuthors(t, r, next.PublishedVersion.Int32))

	// An older pod edits away and back (A -> B -> A): the draft equals the published version
	// again, so the work is gone and the next edit restarts the window with its editor alone.
	current := next.DraftDigest.String
	for _, step := range []struct{ spec, digest string }{{string(other), otherDigest}, {next.DraftSpec.String, current}} {
		require.NoError(t, r.st.raw("UPDATE intents SET draft_spec = ?, draft_digest = ? WHERE id = ?", step.spec, step.digest, r.id))
	}
	back, err := api.ReplaceDraft(ctx, token, string(doc(spec{value: "43"})), current, "carol@example.test")
	require.NoError(t, err)
	authors, err = back.authors(api.RDB.DB(ctx), 0)
	require.NoError(t, err)
	require.Equal(t, []string{"carol@example.test"}, authors)
}

// Two known-empty author sets merge to empty, not to unknown.
func TestRollbackOfKnownEmptyAuthorSetsStaysKnown(t *testing.T) {
	r := newRig(t, sqliteStorage(t), mixedFleet(), "rollback-empty", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	draft, err := api.ReplaceDraft(ctx, token, string(doc(spec{value: "41"})), r.in.DraftDigest.String, person)
	require.NoError(t, err)
	published, err := api.Publish(ctx, token, draft.DraftDigest.String, person)
	require.NoError(t, err)
	require.NoError(t, r.st.raw("UPDATE intent_authorship SET authors = '[]' WHERE intent_id = ? AND version = 1", r.id))
	rolled, err := api.Rollback(ctx, token, 1, person)
	require.NoError(t, err)
	require.Greater(t, rolled.PublishedVersion.Int32, published.PublishedVersion.Int32)
	got := storedVersionAuthors(t, r, rolled.PublishedVersion.Int32)
	require.NotNil(t, got, "two known-empty sets must not become unknown")
	require.JSONEq(t, `[]`, *got)
}

// A version published before authors were recorded is refused first, before the dwell and
// observation checks, and the refusal says what to do. Republishing it unchanged returns the
// same version and changes nothing.
func TestPromotionRefusesAnUnknownAuthorVersionFirstWithItsRemedy(t *testing.T) {
	r := newRig(t, sqliteStorage(t), mixedFleet(), "unknown-first", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	require.NoError(t, r.st.raw("UPDATE intent_authorship SET authors = NULL WHERE intent_id = ?", r.id))
	// No observation exists and the dwell has not passed: the authors refusal still comes first.
	_, err = api.PreviewIntentActivation(ctx, token, 1)
	wantCode(t, err, CodeUnknownAuthors)
	require.True(t, strings.Contains(err.Error(), "edit the draft and publish again"), err.Error())

	again, err := api.Publish(ctx, token, r.in.DraftDigest.String, person)
	require.NoError(t, err)
	require.EqualValues(t, 1, again.PublishedVersion.Int32)
	require.Nil(t, storedVersionAuthors(t, r, 1))
	_, err = api.PreviewIntentActivation(ctx, token, 1)
	wantCode(t, err, CodeUnknownAuthors)
}
