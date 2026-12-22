// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/yaml"
)

const (
	unscopedEnforceYAML = "functionalAreas:\n  user-management:\n    unscopedClientCredentials: enforce\n"
	unscopedEnv         = "DC_UNSCOPED_CLIENT_CREDENTIALS"
)

func unscopedEnforceOverlay(t *testing.T) map[string]interface{} {
	t.Helper()
	overlay, err := LoadValuesOverlay([]string{writeOverlayFile(t, "unscoped.yaml", unscopedEnforceYAML)})
	require.NoError(t, err)
	return overlay
}

// v117TokenAudienceModes is v1.17.0's rule for the token-audience modes, as its services apply
// it at startup (TokenAudienceConfiguration.Validate in core/config/tokenaudience.go). It is a
// copy of a released build: never update it to match the live rule.
func v117TokenAudienceModes(doc []byte) error {
	var cfg struct {
		Infrastructure struct {
			TokenAudience struct{ Enforcement, UnscopedClientCredentials string }
		}
	}
	if err := json.Unmarshal(doc, &cfg); err != nil {
		return err
	}
	ta := cfg.Infrastructure.TokenAudience
	if ta.Enforcement != "" && ta.Enforcement != "enforce" {
		return fmt.Errorf("enforcement is %q", ta.Enforcement)
	}
	if ta.UnscopedClientCredentials != "" && ta.UnscopedClientCredentials != "observe" {
		return fmt.Errorf("unscopedClientCredentials cannot be %q in this release", ta.UnscopedClientCredentials)
	}
	return nil
}

func TestV117TokenAudienceModesRefusesEnforceInTheDocument(t *testing.T) {
	require.NoError(t, v117TokenAudienceModes([]byte(`{"infrastructure":{"tokenAudience":{"unscopedClientCredentials":"observe"}}}`)))
	require.Error(t, v117TokenAudienceModes([]byte(`{"infrastructure":{"tokenAudience":{"unscopedClientCredentials":"enforce"}}}`)))
}

// ROLLING UPGRADE. dcctl writes the shared instance document before any pod rolls, and a v1.17
// pod that starts after that reads it. So turning enforcement on must leave the document byte
// for byte as it was, in every profile, and change the user-management Deployment alone.
func TestEnforcingTheScopeRuleLeavesTheSharedDocumentAlone(t *testing.T) {
	snapshot := loadV130ConfigSnapshot(t)
	check := func(t *testing.T, i int, p renderProfile) {
		ch := chartForTest(t)
		overlay := unscopedEnforceOverlay(t)
		render := func(on bool) ([]byte, map[string]string) {
			st := p.st(profileInstance(i))
			if on {
				merged := map[string]interface{}{}
				mergeOverlay(merged, st.ValuesOverlay)
				mergeOverlay(merged, overlay)
				st.ValuesOverlay = merged
			}
			vals, doc, err := releaseValues(t.Context(), ch, st, nil)
			require.NoError(t, err)
			return doc, renderedObjects(t, ch, vals)
		}
		before, off := render(false)
		after, on := render(true)
		require.Equal(t, string(before), string(after), "enforcement changed the document every pod mounts")
		require.NoError(t, v117TokenAudienceModes(after), "a v1.17 pod would not start on this document")
		hooks := 0
		for name := range on {
			if strings.HasPrefix(name, "hook ") {
				hooks++
			}
		}
		require.NotZero(t, hooks, "the comparison left the hooks out")
		var document map[string]any
		require.NoError(t, json.Unmarshal(after, &document))
		require.Empty(t, unknownV130ConfigPaths(document, snapshot.Tree, snapshot.Retired, ""))

		require.Len(t, on, len(off))
		changed := onlyIn(on, off)
		require.Len(t, changed, 1, "enforcement must change one object")
		for _, doc := range changed {
			var dep appsv1.Deployment
			require.NoError(t, yaml.Unmarshal([]byte(doc), &dep))
			require.Equal(t, "Deployment", dep.Kind)
			require.Equal(t, "user-management", dep.Labels["devicechain.io/functional-area"])
			env := envOf(dep, unscopedEnv)
			require.NotNil(t, env)
			require.Equal(t, "enforce", env.Value)
		}
		// One container reads it, and only user-management's: unset anywhere else.
		require.Equal(t, 1, strings.Count(strings.Join(slices.Collect(maps.Values(on)), "\n"), "name: "+unscopedEnv))
	}

	// Wait here so the parent elapsed time includes the profile renders.
	slots := make(chan struct{}, min(3, runtime.GOMAXPROCS(0)))
	var profiles sync.WaitGroup
	for i, p := range renderProfiles {
		slots <- struct{}{}
		profiles.Go(func() {
			defer func() { <-slots }()
			t.Run(p.name, func(t *testing.T) { check(t, i, p) })
		})
	}
	profiles.Wait()
}

// renderedObjects is everything an install of these values creates: the release's manifest and
// its hooks, which Helm keeps apart. The hooks run before any pod rolls, and some of them carry a
// copy of the instance document.
func renderedObjects(t *testing.T, ch *chart.Chart, vals map[string]interface{}) map[string]string {
	t.Helper()
	inst := action.NewInstall(&action.Configuration{})
	inst.ReleaseName, inst.Namespace, inst.DryRun, inst.ClientOnly = "render", "default", true, true
	rel, err := inst.RunWithContext(t.Context(), ch, vals)
	require.NoError(t, err)
	out := splitManifests(rel.Manifest)
	for i, h := range rel.Hooks {
		out[fmt.Sprintf("hook %d %s", i, h.Path)] = h.Manifest
	}
	return out
}

// onlyIn returns the objects of a whose text is not in b.
func onlyIn(a, b map[string]string) map[string]string {
	have := map[string]bool{}
	for _, doc := range b {
		have[doc] = true
	}
	out := map[string]string{}
	for k, doc := range a {
		if !have[doc] {
			out[k] = doc
		}
	}
	return out
}

// An upgrade, a bootstrap retry and a re-render given no --values all start from the overlay
// recorded on the declaration, so none of them may turn enforcement off.
func TestEnforcingTheScopeRuleSurvivesRunsWithoutValues(t *testing.T) {
	inst := declarationWithOverlay(t, unscopedEnforceOverlay(t))
	for name, settle := range map[string]func(*State) error{
		"upgrade":         func(st *State) error { return applyUpgradeValuesOverlay(st, inst, UpgradeOptions{}) },
		"bootstrap retry": func(st *State) error { return adoptRecordedValuesOverlay(st, inst) },
	} {
		t.Run(name, func(t *testing.T) {
			st := compactState(false)
			require.Contains(t, renderFor(t, st), "name: "+unscopedEnv+"\n              value: \"observe\"", "the default is observe")
			require.NoError(t, settle(st))
			require.Contains(t, renderFor(t, st), "name: "+unscopedEnv+"\n              value: \"enforce\"")
		})
	}
}

// A failed rollout leaves the old Helm revision deployed. The retry must get
// the new choice from the declaration written by the first run.
func TestUpgradeRetryDeploysTheRecordedScopeRule(t *testing.T) {
	ctx := t.Context()
	const registry = "localhost:5000"
	before := atVersion(t, registry, "v1.17.0")
	dyn := declaring(t, before)
	first := compactState(false)
	first.Instance, first.Evolving = before.Name, true
	opts := UpgradeOptions{Options: Options{Instance: before.Name, ImageVersion: "v1.18.0", ValuesOverlay: unscopedEnforceOverlay(t)}}
	require.NoError(t, applyUpgradeDeclaration(first, before, opts))
	require.NoError(t, applyUpgradeValuesOverlay(first, before, opts))
	require.NoError(t, recordUpgradedVersion(ctx, dyn, before.Name, first))
	finishUpgradePhase(ctx, dyn, before.Name, first, nil, errors.New("rollout interrupted before Helm upgraded"))
	require.Equal(t, dcv1beta1.PhaseFailed, phaseOf(t, dyn))

	retry := compactState(false)
	retry.Instance, retry.Evolving = before.Name, true
	recorded := readBack(t, dyn, before.Name)
	noFlags := UpgradeOptions{Options: Options{Instance: before.Name}}
	require.NoError(t, applyUpgradeDeclaration(retry, recorded, noFlags))
	require.NoError(t, applyUpgradeValuesOverlay(retry, recorded, noFlags))
	dep := renderedDeployment(t, renderFor(t, retry), "user-management")
	require.Equal(t, registry+"/user-management:v1.18.0", dep.Spec.Template.Spec.Containers[0].Image)
	env := envOf(*dep, unscopedEnv)
	require.NotNil(t, env)
	require.Equal(t, "enforce", env.Value)
}

func TestTheScopeRuleValueIsChecked(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"an unnamed mode": {"functionalAreas:\n  user-management:\n    unscopedClientCredentials: refuse\n", "unscopedClientCredentials"},
		"an explicit null": {"functionalAreas:\n  user-management:\n    unscopedClientCredentials: null\n",
			"functionalAreas.user-management.unscopedClientCredentials must be observe or enforce"},
		"another area": {"functionalAreas:\n  device-management:\n    unscopedClientCredentials: enforce\n", "unscopedClientCredentials"},
		// The refusal has to name the key that works.
		"the shared document": {"instance:\n  config:\n    infrastructure:\n      tokenAudience:\n        unscopedClientCredentials: enforce\n",
			"set functionalAreas.user-management.unscopedClientCredentials to \"enforce\" instead"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := LoadValuesOverlay([]string{writeOverlayFile(t, "bad.yaml", tc.body)})
			require.ErrorContains(t, err, tc.want)
		})
	}
	st := compactState(false)
	st.ValuesOverlay = map[string]interface{}{"functionalAreas": map[string]interface{}{"user-management": map[string]interface{}{
		"extraEnv": []interface{}{map[string]interface{}{"name": unscopedEnv, "value": "observe"}}}}}
	_, _, err := releaseValues(t.Context(), chartForTest(t), st, nil)
	require.ErrorContains(t, err, "remove the duplicate entry from extraEnv")
}

// An image older than the setting ignores it, so recording enforce on one changes nothing. The
// run says so, on a first bootstrap and on an upgrade that carries the overlay, and goes on.
func TestEnforcingTheScopeRuleOnAnOlderImageIsSaid(t *testing.T) {
	observe := map[string]interface{}{"functionalAreas": map[string]interface{}{
		"user-management": map[string]interface{}{"unscopedClientCredentials": "observe"}}}
	for _, tc := range []struct {
		version string
		overlay map[string]interface{}
		warned  bool
	}{
		{"v1.17.0", unscopedEnforceOverlay(t), true},
		{"1.17.9", unscopedEnforceOverlay(t), true},
		{"v1.18.0-rc.1", unscopedEnforceOverlay(t), false},
		{"v1.18.0", unscopedEnforceOverlay(t), false},
		{"v2.0.0", unscopedEnforceOverlay(t), false},
		{"dev", unscopedEnforceOverlay(t), false},
		{"v1.17.0", observe, false},
		{"v1.17.0", nil, false},
	} {
		for _, carried := range []bool{false, true} {
			st := &State{Instance: "prod", ImageVersion: tc.version, ValuesOverlay: tc.overlay}
			if carried {
				st.ValuesOverlayRecorded = tc.overlay
			}
			printed := captureStdout(t, func() { sayValuesOverlay(stdConsole, st) })
			want := 0
			if tc.warned {
				want = 1
				require.Contains(t, printed, "user-management "+tc.version+" ignores it")
			}
			require.Equal(t, want, strings.Count(printed, "warning:"), "%s, carried %v:\n%s", tc.version, carried, printed)
		}
	}
}

// A real bootstrap says it as its dry run does, before it writes the declaration.
func TestBootstrapSaysTheScopeRuleNeedsNewerImages(t *testing.T) {
	prevRead, prevWrite, prevRecord := readInstanceDeclaration, writeInstanceDeclaration, recordValuesOverlayFor
	t.Cleanup(func() {
		readInstanceDeclaration, writeInstanceDeclaration, recordValuesOverlayFor = prevRead, prevWrite, prevRecord
	})
	overlay := unscopedEnforceOverlay(t)
	for _, dryRun := range []bool{true, false} {
		var declared *dcv1beta1.Instance
		readInstanceDeclaration = func(context.Context, string, string) (*dcv1beta1.Instance, error) { return declared, nil }
		writeInstanceDeclaration = func(_ context.Context, _, _ string, spec dcv1beta1.InstanceSpec, _ string, _ bool) error {
			fmt.Println("WROTE")
			declared = aDeclaration(dcv1beta1.PhaseBootstrapping, "")
			declared.UID, declared.Spec = "7f0d4f2e-0000-4000-8000-000000000001", spec
			return nil
		}
		recordValuesOverlayFor = func(context.Context, string, string, map[string]interface{}, func(context.Context) error) error {
			return nil
		}
		st := &State{Instance: "prod", Provider: "kind", Profile: "default", ImageVersion: "v1.17.0", ValuesOverlay: overlay, DryRun: dryRun}
		printed := captureStdout(t, func() { require.NoError(t, stepDeclareInstance(t.Context(), st)) })
		require.Equal(t, 1, strings.Count(printed, "user-management v1.17.0 ignores it"), "dry run %v:\n%s", dryRun, printed)
		require.Equal(t, !dryRun, strings.Contains(printed, "WROTE"))
		if !dryRun {
			require.Less(t, strings.Index(printed, "ignores it"), strings.Index(printed, "WROTE"))
		}
	}
}
