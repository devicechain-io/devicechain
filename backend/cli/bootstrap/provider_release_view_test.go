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
)

// checkRelease remembers decoded revisions between guarded writes. Another writer that rewrites
// the latest revision in place (same Secret, same UID, same version), or adds a newer one, between
// two checks must still be refused, and the view must answer exactly what Helm's Storage.Last does.
func TestProviderCheckReleaseSeesEveryHistoryChange(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	r, ctx := f.r, t.Context()
	secrets := f.k.CoreV1().Secrets("fleet")
	// Another writer: a plain Helm driver, not dcctl's guarded one.
	other := storage.Init(driver.NewSecrets(secrets))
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
			agree()
			require.ErrorIs(t, r.checkRelease(ctx), errRevision)
			require.ErrorIs(t, r.checkRelease(ctx), errRevision)
			// Put the history back; the check passes again from the same memo.
			if change.create {
				require.NoError(t, secrets.Delete(ctx, helmReleaseSecretName(FleetManagerReleaseName, changed.Version), metav1.DeleteOptions{}))
			} else {
				require.NoError(t, other.Update(original))
			}
			agree()
			require.NoError(t, r.checkRelease(ctx))
		})
	}
}

// Helm's Query skips a revision whose body does not decode, and the view does too. Two revisions
// claiming the same version are a tie Helm resolves arbitrarily; the view refuses instead.
var secretsGVR = v1.SchemeGroupVersion.WithResource("secrets")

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

	// A nil view still answers, decoding every body.
	var none *releaseView
	got, err = none.last(ctx, api)
	require.NoError(t, err)
	require.Equal(t, r.last.Version, got.Version)
}
