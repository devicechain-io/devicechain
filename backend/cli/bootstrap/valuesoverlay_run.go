// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/fatih/color"
	"k8s.io/client-go/dynamic"
)

// applyUpgradeValuesOverlay settles the overlay an upgrade renders with.
//
//   - --values replaces whatever the declaration records;
//   - --reset-values clears it;
//   - neither carries the recorded overlay forward unchanged.
//
// 🔴 A CARRIED OVERLAY IS RE-JUDGED AGAINST THIS RELEASE. It was valid when it was
// written; the chart this dcctl embeds may since have renamed a key or tightened a type,
// or the allowlist may have changed. Applying it blind would turn a version bump into a
// failed install ten minutes in; refusing here, with the key named and the two ways out,
// costs nothing.
func applyUpgradeValuesOverlay(st *State, inst *dcv1beta1.Instance, opts UpgradeOptions) error {
	st.ValuesOverlayIntent = opts.ResetValues || opts.ValuesOverlay != nil
	recorded, err := decodeValuesOverlay(inst.Annotations)
	if err != nil {
		// 🔴 THE TWO WAYS OUT HAVE TO WORK ON THE ONE CASE THAT NAMES THEM. An unreadable
		// record is refused when it would be carried; --values and --reset-values do not
		// carry it, so they replace it, and the record is rewritten whatever it held.
		if !opts.ResetValues && opts.ValuesOverlay == nil {
			return err
		}
		recorded, st.ValuesOverlayUnreadable = nil, true
	}
	if !st.ValuesOverlayIntent {
		if err := refuseCarriedUnavailableValues(recorded, "the stored overlay annotation "+AnnotationValuesOverlay, "upgrade"); err != nil {
			return err
		}
	}
	st.ValuesOverlayRecorded = recorded
	switch {
	case opts.ResetValues:
		st.ValuesOverlay = nil
	case opts.ValuesOverlay != nil:
		st.ValuesOverlay = opts.ValuesOverlay
	default:
		st.ValuesOverlay = recorded
		if len(recorded) > 0 {
			// The Ingress-only keys the chart no longer has are dropped, with a warning, by
			// checkNginxOnlyOverlay; judged here they would stop the upgrade before it gets there.
			if err := ValidateValuesOverlay(withoutNginxOnlyKeys(recorded)); err != nil {
				return fmt.Errorf("the values overlay recorded on instance %q is not accepted by this release: %w\n"+
					"Nothing has been changed. Replace it with `--values <file>` or remove it with `--reset-values`",
					st.Instance, err)
			}
		}
	}
	// A freshly typed value that contradicts the recorded device-uplinks choice is refused
	// with the overlay settled and nothing written.
	if err := checkShardGroupsRemoval(st, recorded); err != nil {
		return err
	}
	return checkDeviceUplinksOverlay(st)
}

// valuesOverlayChanges is whether this run changes the recorded overlay.
func valuesOverlayChanges(st *State) bool {
	return st.ValuesOverlayUnreadable || len(diffOverlays(st.ValuesOverlayRecorded, st.ValuesOverlay)) > 0
}

// sayValuesOverlay reports the overlay in effect and, under --dry-run, exactly what the
// run would change in the recorded one.
func sayValuesOverlay(c console, st *State) {
	lines := diffOverlays(st.ValuesOverlayRecorded, st.ValuesOverlay)
	if st.ValuesOverlayUnreadable {
		c.printf("  %s %s\n", color.WhiteString("Overlay:"),
			color.YellowString("the recorded overlay cannot be read; this run replaces it"))
	}
	switch {
	case len(st.ValuesOverlay) == 0 && len(lines) == 0 && !st.ValuesOverlayUnreadable:
		return
	case len(st.ValuesOverlay) == 0:
		c.printf("  %s %s\n", color.WhiteString("Overlay:"),
			color.YellowString("cleared (--reset-values); the instance returns to what dcctl computes"))
	case len(lines) == 0:
		c.printf("  %s %s\n", color.WhiteString("Overlay:"),
			color.GreenString(fmt.Sprintf("%d tuned value(s), carried unchanged", len(overlayLeaves(st.ValuesOverlay)))))
	default:
		c.printf("  %s %s\n", color.WhiteString("Overlay:"), color.GreenString("changes to the recorded tuning:"))
	}
	for _, l := range lines {
		c.printf("    %s\n", l)
	}
	if st.DryRun && valuesOverlayChanges(st) {
		c.wouldDo("record the values overlay in the instance declaration")
	}
	if line := scopeRuleNotice(st); line != "" {
		c.println(color.YellowString("  warning: %s", line))
	}
}

// firstScopeRuleRelease is the first release whose user-management reads the OAuth scope rule.
const firstScopeRuleRelease = "1.18.0"

// scopeRuleNotice says that the overlay asks user-management to refuse unscoped
// client_credentials requests while the images this run deploys are too old to do it: an older
// pod ignores the setting and keeps issuing the tokens. A build that is not a release tag is
// outside the release order and is not judged.
func scopeRuleNotice(st *State) string {
	areas, _ := st.ValuesOverlay["functionalAreas"].(map[string]interface{})
	identity, _ := areas["user-management"].(map[string]interface{})
	if identity["unscopedClientCredentials"] != "enforce" {
		return ""
	}
	target, ok := releaseCore(st.ImageVersion)
	first, _ := releaseCore(firstScopeRuleRelease)
	if !ok || compareCore(target, first) >= 0 {
		return ""
	}
	return fmt.Sprintf("functionalAreas.user-management.unscopedClientCredentials is enforce, but user-management %s "+
		"ignores it and still issues these tokens. Move to v%s or later (--version) for it to take effect.",
		st.ImageVersion, firstScopeRuleRelease)
}

// precheckValuesOverlay renders the chart with the overlay in place, before anything is
// written, so a combination the chart refuses at render time (a request above its limit,
// two pods on a one-pod volume) stops the run while it still costs nothing.
func precheckValuesOverlay(ctx context.Context, st *State) error {
	// Historical values must be checked even with no overlay, unless this run
	// explicitly replaces them with --values or --reset-values.
	if st.Evolving {
		if err := precheckTokenAudienceRelease(st); err != nil {
			return err
		}
	}
	if len(st.ValuesOverlay) == 0 {
		return nil
	}
	ch, err := loadEmbeddedChart()
	if err != nil {
		return fmt.Errorf("loading the chart to check the values overlay: %w", err)
	}
	if _, err := renderChartClientSide(ctx, ch, renderOnlyAuthoring(st)); err != nil {
		return fmt.Errorf("the chart refuses the values overlay in combination with this instance, "+
			"so nothing has been changed: %w", err)
	}
	return nil
}

// setValuesOverlay puts the run's overlay into a declaration's annotations, or removes the
// annotation when the overlay is empty.
func setValuesOverlay(a map[string]string, overlay map[string]interface{}) error {
	if len(overlay) == 0 {
		delete(a, AnnotationValuesOverlay)
		return nil
	}
	enc, err := encodeValuesOverlay(overlay)
	if err != nil {
		return err
	}
	a[AnnotationValuesOverlay] = enc
	return nil
}

// recordValuesOverlay writes the overlay onto the declaration. A compare-and-swap, like every
// declaration write -- one that an operator status write does not lose (updateInstanceMetadata).
// The bootstrap uses it; an upgrade records the overlay with its version (setUpgradeAnnotations).
func recordValuesOverlay(ctx context.Context, dyn dynamic.Interface, instance string, overlay map[string]interface{},
	confirm func(context.Context) error) error {
	return updateInstanceMetadata(ctx, dyn, instance, "the values overlay", confirm, func(inst *dcv1beta1.Instance) (bool, error) {
		if inst.Annotations == nil {
			inst.Annotations = map[string]string{}
		}
		_, had := inst.Annotations[AnnotationValuesOverlay]
		err := setValuesOverlay(inst.Annotations, overlay)
		return had || len(overlay) > 0, err
	})
}

// recordValuesOverlayFor is the bootstrap path's entry: it builds its own client, and is a
// seam so the step that calls it can be tested without a cluster.
var recordValuesOverlayFor = func(ctx context.Context, kubeContext, instance string, overlay map[string]interface{},
	confirm func(context.Context) error) error {
	dyn, _, _, err := kubeClients(kubeContext)
	if err != nil {
		return fmt.Errorf("connecting to the cluster to record the values overlay: %w", err)
	}
	return recordValuesOverlay(ctx, dyn, instance, overlay, confirm)
}

// adoptRecordedValuesOverlay is the bootstrap side of carrying: a bootstrap that is given no
// --values over a declaration that already records an overlay (a restore re-run, or the
// finish of a bootstrap that never completed) keeps that overlay rather than rendering
// without it. It also records what the declaration holds, for the diff.
func adoptRecordedValuesOverlay(st *State, existing *dcv1beta1.Instance) error {
	if existing == nil {
		return nil
	}
	recorded, err := decodeValuesOverlay(existing.Annotations)
	if err != nil {
		// Given --values, the unreadable record is replaced rather than carried.
		if st.ValuesOverlay == nil {
			return err
		}
		recorded, st.ValuesOverlayUnreadable = nil, true
	}
	if st.ValuesOverlay == nil {
		if err := refuseCarriedUnavailableValues(recorded, "the stored overlay annotation "+AnnotationValuesOverlay, "bootstrap"); err != nil {
			return err
		}
	}
	st.ValuesOverlayRecorded = recorded
	if st.ValuesOverlay == nil && len(recorded) > 0 {
		if err := ValidateValuesOverlay(recorded); err != nil {
			return fmt.Errorf("the values overlay recorded on instance %q is not accepted by this release: %w\n"+
				"Nothing has been changed", st.Instance, err)
		}
		st.ValuesOverlay = recorded
	}
	return nil
}
