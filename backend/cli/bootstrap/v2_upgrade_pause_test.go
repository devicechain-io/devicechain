// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/operator"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestMajorPausePlanNeedsExplicitConsent(t *testing.T) {
	plan := &corev1.ConfigMap{Data: map[string]string{
		"bridgeRelease": "v1.18.2", "helmRevision": "7", "targetVersion": "v2.0.0",
	}}
	for _, tc := range []struct {
		name               string
		dry, accept, agree bool
		asked, refused     bool
	}{
		{name: "declined", asked: true, refused: true},
		{name: "prompt confirmed", agree: true, asked: true},
		{name: "flag", accept: true},
		{name: "dry run", dry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := false
			var err error
			printed := captureOutput(t, func() {
				err = acceptMajorPausePlan(t.Context(), plan, UpgradeOptions{
					Options: Options{DryRun: tc.dry, AssumeYes: true}, AcceptMajorPause: tc.accept,
				}, func(string) bool {
					asked = true
					return tc.agree
				})
			})
			require.Equal(t, tc.asked, asked)
			if tc.refused {
				require.ErrorContains(t, err, "declined")
			} else {
				require.NoError(t, err)
			}
			require.Contains(t, printed, "v1.18.2 at Helm revision 7 → v2.0.0")
			require.Contains(t, printed, "HTTP ingest and LoRaWAN webhooks are not accepted or stored")
			require.Contains(t, printed, "LwM2M, external MQTT or Sparkplug")
		})
	}
}

func TestMajorPauseRecordsOnlyTheAcceptedEntry(t *testing.T) {
	ctx := t.Context()
	plan := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "entry", Namespace: testClaimNS},
		Data: map[string]string{"targetVersion": "v2.0.0", "helmRevision": "7"}}
	cs := fake.NewClientset(heldLease(testClaimNS, "ours", "prod", time.Now(), "1"))
	claim := testClaim(cs, testClaimNS, "ours")
	changed := plan.DeepCopy()
	changed.Data["helmRevision"] = "8"
	require.ErrorContains(t, recordMajorPausePlan(ctx, cs, claim, plan, changed), "plan changed")
	entries := cs.CoreV1().ConfigMaps(testClaimNS)
	list, err := entries.List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, list.Items)

	require.NoError(t, recordMajorPausePlan(ctx, cs, claim, plan, plan))
	live, err := entries.Get(ctx, plan.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "7", live.Data["helmRevision"])
	require.Equal(t, "v2.0.0", live.Data["targetVersion"])
	require.Contains(t, live.Data[v2PauseKey], `"Phase":"preparing"`)
}

func TestMajorPauseFindsPinnedRecordAfterDeclarationMoves(t *testing.T) {
	target := testReleaseManifest("v2.0.0", 'a')
	stampRelease(t, target)
	digest, err := releasemanifest.Digest(target)
	require.NoError(t, err)
	ns, err := operator.Namespace()
	require.NoError(t, err)
	inst := atVersion(t, target.Registry, target.Release)
	dyn := declaring(t, inst)
	entry := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: v2EntryName(string(inst.UID)), UID: "pause-entry"},
		Data: map[string]string{
			"schema": "1", "instanceUID": string(inst.UID), "helmRevision": "7",
			"targetVersion": target.Release, "targetRegistry": target.Registry, "targetManifest": digest,
			v2PauseKey: `{"Phase":"migration-started"}`,
		},
	}
	cs := fake.NewClientset(entry)
	opts := UpgradeOptions{Options: Options{Instance: inst.Name, ImageVersion: target.Release}}
	p, err := findUpgradePause(t.Context(), dyn, cs, opts, true)
	require.NoError(t, err)
	require.NotNil(t, p)
	require.Equal(t, "migration-started", p.record.Phase)
	require.Equal(t, "7", p.entry.Data["helmRevision"])

	opts.ImageVersion = "v2.0.1"
	_, err = findUpgradePause(t.Context(), dyn, cs, opts, true)
	require.ErrorContains(t, err, "for v2.0.0")
}

func TestMajorPauseDoesNotChangeRollingSelection(t *testing.T) {
	require.False(t, majorPauseUpgradeEnabled)
	require.False(t, selectsMajorPause(majorPauseUpgradeEnabled, true), "the v1.18 crossing still rolls with the switch off")
	require.False(t, selectsMajorPause(true, false), "rolling minors and patches must still roll with the switch on")
	require.True(t, selectsMajorPause(true, true))
	// Nil clients prove the switch-off path performs no Instance or ConfigMap read.
	p, err := findUpgradePause(t.Context(), nil, nil, UpgradeOptions{}, majorPauseUpgradeEnabled)
	require.NoError(t, err)
	require.Nil(t, p)
}

func TestMajorPauseRecoveryPrecedesPendingAndDeployedChecks(t *testing.T) {
	data, err := os.ReadFile("upgrade.go")
	require.NoError(t, err)
	order := regexp.MustCompile(`(?s)findUpgradePause\(.*?upgradeHydrateState\(.*?precheckPendingRelease\(st\).*?resumeUpgradePauseAdmission\(.*?precheckV2Upgrade\(`)
	require.True(t, order.Match(data),
		"find the pause before pending Helm, keep pending Helm refusal, and route the pause before v2 entry")
}
