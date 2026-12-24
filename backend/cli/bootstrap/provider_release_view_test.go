// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kt "k8s.io/client-go/testing"
)

// checkRelease remembers decoded revisions between guarded writes. Another writer that rewrites
// the latest revision in place (same Secret, same UID, same version), or adds a newer one, between
// two checks must still be refused, and the view must pick the same revision Helm's Storage.Last does
// and agree with it on the fields checkRelease compares.
//
// Each change is judged by checkRelease FIRST, on the memo the previous check left, and that check
// must have listed the history; only then does agree() read through the view again. A view that
// served anything it did not just list fails at the guard assertion, not in the comparison helper.
func TestProviderCheckReleaseSeesEveryHistoryChange(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	r, ctx := f.r, t.Context()
	secrets := f.k.CoreV1().Secrets("fleet")
	// Another writer: a plain Helm driver, not dcctl's guarded one.
	other := storage.Init(driver.NewSecrets(secrets))
	lists := 0
	prependFakeReactor(&f.k.Fake, "list", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if a.(kt.ListAction).GetListRestrictions().Labels.String() == releaseHistorySelector {
			lists++
		}
		return false, nil, nil
	})
	guard := func(t *testing.T, want error) {
		t.Helper()
		n := lists
		if want == nil {
			require.NoError(t, r.checkRelease(ctx))
		} else {
			require.ErrorIs(t, r.checkRelease(ctx), want)
		}
		require.Equal(t, n+1, lists, "checkRelease must list the release history exactly once")
	}
	agree := func() {
		t.Helper()
		helm, err := other.Last(FleetManagerReleaseName)
		require.NoError(t, err)
		view, err := r.view.last(ctx, &revisionSecrets{SecretInterface: secrets, work: ctx})
		require.NoError(t, err)
		helm.Labels = nil
		got := *view
		got.Labels = nil
		require.Equal(t, helm, &got)
	}
	// Warm the memo: every revision decoded at least once.
	require.NoError(t, r.checkRelease(ctx))
	require.NoError(t, r.checkRelease(ctx))
	require.NotEmpty(t, r.view.decoded)
	agree()
	original, err := other.Get(FleetManagerReleaseName, r.last.Version)
	require.NoError(t, err)
	key := helmReleaseSecretName(FleetManagerReleaseName, r.last.Version)
	before, err := secrets.Get(ctx, key, metav1.GetOptions{})
	require.NoError(t, err)
	for _, change := range []struct {
		name   string
		apply  func(*release.Release)
		create bool
	}{
		{name: "status", apply: func(rel *release.Release) { rel.Info.Status = release.StatusSuperseded }},
		{name: "notes", apply: func(rel *release.Release) {
			rel.Info.Notes = publicationRecord{Operation: "another", Workload: r.workload}.notes()
		}},
		{name: "description", apply: func(rel *release.Release) { rel.Info.Description = "foreign" }},
		{name: "manifest", apply: func(rel *release.Release) { rel.Manifest += "\n# changed\n" }},
		{name: "config", apply: func(rel *release.Release) { rel.Config = map[string]any{"changed": true} }},
		// Only the version differs: same status, description, notes, manifest and config.
		{name: "version", create: true, apply: func(rel *release.Release) { rel.Version++ }},
		{name: "newer", create: true, apply: func(rel *release.Release) {
			rel.Version++
			rel.Info.Status = release.StatusPendingUpgrade
		}},
	} {
		t.Run(change.name, func(t *testing.T) {
			changed, err := other.Get(FleetManagerReleaseName, r.last.Version)
			require.NoError(t, err)
			change.apply(changed)
			if change.create {
				require.NoError(t, other.Create(changed))
			} else {
				require.NoError(t, other.Update(changed))
				// Rewritten in place: the Secret the receipt names is still there under its UID.
				after, err := secrets.Get(ctx, key, metav1.GetOptions{})
				require.NoError(t, err)
				require.Equal(t, before.UID, after.UID)
			}
			// Put the history back even when an assertion stops this case, so the next one starts clean.
			restored := false
			restore := func() {
				if restored {
					return
				}
				restored = true
				if change.create {
					require.NoError(t, secrets.Delete(ctx, helmReleaseSecretName(FleetManagerReleaseName, changed.Version), metav1.DeleteOptions{}))
				} else {
					require.NoError(t, other.Update(original))
				}
			}
			t.Cleanup(restore)
			guard(t, errRevision)
			guard(t, errRevision)
			agree()
			// Restored, the check passes again from the same memo.
			restore()
			guard(t, nil)
			agree()
		})
	}
}

var secretsGVR = v1.SchemeGroupVersion.WithResource("secrets")

// Helm's Query skips a revision whose body does not decode, and the view does too. Two revisions
// claiming the same version are a tie Helm resolves arbitrarily; the view refuses instead. An empty
// history refuses and clears the memo.
func TestProviderReleaseViewUndecodableAndTies(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	r, ctx := f.r, t.Context()
	secrets := f.k.CoreV1().Secrets("fleet")
	api := &revisionSecrets{SecretInterface: secrets, work: ctx}
	latest, err := secrets.Get(ctx, helmReleaseSecretName(FleetManagerReleaseName, r.last.Version), metav1.GetOptions{})
	require.NoError(t, err)

	junk := latest.DeepCopy()
	junk.Name, junk.UID, junk.ResourceVersion = "junk", "junk", ""
	junk.Data = map[string][]byte{"release": []byte("not base64!")}
	// Straight into the tracker: the fixture's reactor admits only dcctl's own revision names.
	require.NoError(t, f.k.Tracker().Add(junk))
	got, err := r.view.last(ctx, api)
	require.NoError(t, err)
	require.Equal(t, r.last.Version, got.Version)
	require.NoError(t, r.checkRelease(ctx))
	require.NoError(t, f.k.Tracker().Delete(secretsGVR, "fleet", "junk"))

	twin := latest.DeepCopy()
	twin.Name, twin.UID, twin.ResourceVersion = "twin", "twin", ""
	// Straight into the tracker: the fixture's reactor admits only dcctl's own revision names.
	require.NoError(t, f.k.Tracker().Add(twin))
	_, err = r.view.last(ctx, api)
	require.ErrorIs(t, err, errRevision)
	require.ErrorIs(t, r.checkRelease(ctx), errRevision)
	require.NoError(t, f.k.Tracker().Delete(secretsGVR, "fleet", "twin"))
	require.NoError(t, r.checkRelease(ctx))

	// A successful LIST that finds no revision refuses and empties the memo.
	require.NotEmpty(t, r.view.decoded)
	all, err := secrets.List(ctx, metav1.ListOptions{LabelSelector: releaseHistorySelector})
	require.NoError(t, err)
	require.NotEmpty(t, all.Items)
	saved := all.Items
	for _, item := range all.Items {
		require.NoError(t, f.k.Tracker().Delete(secretsGVR, "fleet", item.Name))
	}
	_, err = r.view.last(ctx, api)
	require.ErrorIs(t, err, errRevision)
	require.Nil(t, r.view.decoded)
	for i := range saved {
		require.NoError(t, f.k.Tracker().Add(&saved[i]))
	}

	// A nil view still answers, decoding every body.
	var none *releaseView
	got, err = none.last(ctx, api)
	require.NoError(t, err)
	require.Equal(t, r.last.Version, got.Version)
}
