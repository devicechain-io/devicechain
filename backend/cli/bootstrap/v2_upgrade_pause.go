// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"time"

	"github.com/devicechain-io/dcctl/operator"
	"github.com/devicechain-io/dcctl/releasemanifest"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const majorPauseUpgradeEnabled = false

func selectsMajorPause(enabled, crossing bool) bool {
	return enabled && crossing
}

type upgradePause struct {
	entry  *corev1.ConfigMap
	record pauseRecord
}

// Find the record by live Instance UID before hydration can derive a source
// from the updated declaration, or Helm can report an already deployed v2.
func findUpgradePause(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface,
	opts UpgradeOptions, enabled bool,
) (*upgradePause, error) {
	if !enabled {
		return nil, nil
	}
	inst, err := readInstanceCR(ctx, dyn, opts.Instance)
	if err != nil || inst == nil {
		return nil, err
	}
	if inst.UID == "" || inst.DeletionTimestamp != nil {
		return nil, fmt.Errorf("Instance %q has no stable identity for v2 pause recovery", opts.Instance)
	}
	ns, err := operator.Namespace()
	if err != nil {
		return nil, err
	}
	entry, err := typed.CoreV1().ConfigMaps(ns).Get(ctx, v2EntryName(string(inst.UID)), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the v2 pause entry for Instance %q: %w", opts.Instance, err)
	}
	if entry.Data[v2PauseKey] == "" {
		return nil, nil
	}
	revision, err := strconv.Atoi(entry.Data["helmRevision"])
	if err != nil || revision < 1 || entry.UID == "" || entry.DeletionTimestamp != nil ||
		entry.Data["schema"] != "1" || entry.Data["instanceUID"] != string(inst.UID) {
		return nil, fmt.Errorf("invalid v2 pause entry for Instance %q", opts.Instance)
	}
	p := &upgradePause{entry: entry}
	if err := json.Unmarshal([]byte(entry.Data[v2PauseKey]), &p.record); err != nil {
		return nil, fmt.Errorf("reading the v2 pause phase for Instance %q: %w", opts.Instance, err)
	}
	switch p.record.Phase {
	case "preparing", "stopping", "stopped", "restoring", "migration-started", "finalizing", "done":
	default:
		return nil, fmt.Errorf("unknown v2 pause phase %q for Instance %q", p.record.Phase, opts.Instance)
	}
	version, registry := opts.ImageVersion, opts.ImageRegistry
	if version == "" {
		version = inst.Spec.ImageVersion
	}
	if registry == "" {
		registry = inst.Spec.ImageRegistry
	}
	if err := p.matchTarget(opts, version, registry); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *upgradePause) matchTarget(opts UpgradeOptions, version, registry string) error {
	data := p.entry.Data
	if opts.areaChangeRequested() {
		return fmt.Errorf("Instance %q must finish its v2 pause before changing areas", opts.Instance)
	}
	if version != data["targetVersion"] || normalizeRegistry(registry) != normalizeRegistry(data["targetRegistry"]) ||
		DefaultImageVersion != data["targetVersion"] {
		return fmt.Errorf("Instance %q has a v2 pause in phase %q for %s from %s. Rerun the same dcctl upgrade with that target and its matching dcctl build",
			opts.Instance, p.record.Phase, data["targetVersion"], data["targetRegistry"])
	}
	target, err := StampedReleaseManifest()
	if err != nil {
		return err
	}
	digest, err := releasemanifest.Digest(target)
	if err != nil {
		return err
	}
	if digest != data["targetManifest"] {
		return fmt.Errorf("Instance %q has a v2 pause for a different build of %s. Rerun the same dcctl upgrade with the previously accepted build",
			opts.Instance, data["targetVersion"])
	}
	return nil
}

func acceptMajorPausePlan(ctx context.Context, plan *corev1.ConfigMap, opts UpgradeOptions, ask func(string) bool) error {
	if plan == nil {
		return fmt.Errorf("the approved v1.18 source revision changed before planning the pause")
	}
	out(ctx).printf(`
Planned service pause for %s at Helm revision %s → %s.
  The API and console will be unavailable. Check interrupted writes before retrying.
  Only publishes that reach the broker's bounded capture storage can be retained. A full buffer or leader change can lose acknowledged messages. MQTT QoS 0 is best effort. New connections and reconnects can fail.
  HTTP ingest and LoRaWAN webhooks are not accepted or stored during the pause. The pause does not buffer LwM2M, external MQTT or Sparkplug.
`, plan.Data["bridgeRelease"], plan.Data["helmRevision"], plan.Data["targetVersion"])
	if opts.DryRun || opts.AcceptMajorPause || ask("Accept the planned service pause?") {
		return nil
	}
	return fmt.Errorf("planned service pause declined. To accept without a prompt, rerun with --accept-major-pause")
}

func recordMajorPausePlan(ctx context.Context, typed kubernetes.Interface, claim *Claim, accepted, current *corev1.ConfigMap) error {
	if current == nil || accepted == nil || !maps.Equal(accepted.Data, current.Data) {
		return fmt.Errorf("the v2 pause plan changed before admission. Rerun dcctl upgrade to review the new plan")
	}
	writers, err := newWriters(ctx, claim)
	if err != nil {
		return err
	}
	current = current.DeepCopy()
	raw, err := json.Marshal(pauseRecord{Phase: "preparing"})
	if err != nil {
		return err
	}
	current.Data[v2PauseKey] = string(raw)
	if err := writers.Attempt(ctx, "recording the accepted v2 pause plan", 5*time.Second, func(ctx context.Context) error {
		return writeV2EntryAttempt(ctx, typed, current)
	}); err != nil {
		return fmt.Errorf("recording the accepted v2 pause plan: %w", err)
	}
	return nil
}

// Keep manual claim and Helm recovery on their existing paths. This slice
// admits the resume and pins its evidence. Execution is added at this boundary.
func resumeUpgradePauseAdmission(ctx context.Context, dyn dynamic.Interface, typed kubernetes.Interface,
	st *State, opts UpgradeOptions, install string, p *upgradePause,
) error {
	if err := p.matchTarget(opts, st.ImageVersion, st.ImageRegistry); err != nil {
		return err
	}
	check := func(ctx context.Context) error {
		crd, storage, err := readLiveInstanceCRD(ctx, dyn, false)
		if err != nil {
			return err
		}
		proof, err := checkInstanceStorageProof(ctx, typed, p.entry.Namespace, crd, storage)
		if err != nil {
			return err
		}
		data := p.entry.Data
		if st.InstanceUID != data["instanceUID"] || string(crd.UID) != data["crdUID"] ||
			proof.Data["clusterUID"] != data["clusterUID"] || proof.Data["rewriteID"] != data["rewriteID"] {
			return fmt.Errorf("the Instance or storage proof changed since the v2 pause plan was accepted")
		}
		return nil
	}
	if opts.DryRun {
		if err := check(ctx); err != nil {
			return err
		}
		out(ctx).printf("Would resume the accepted v2 pause in phase %q.\n", p.record.Phase)
		return nil
	}
	claim, err := takeUpgradeClaim(ctx, st.KubeContext, st.Instance, func(ctx context.Context) error {
		live, err := findUpgradePause(ctx, dyn, typed, opts, true)
		if err != nil {
			return err
		}
		if live == nil || live.entry.UID != p.entry.UID || live.entry.ResourceVersion != p.entry.ResourceVersion {
			return fmt.Errorf("the v2 pause entry changed before taking the upgrade claim. Rerun dcctl upgrade")
		}
		if err := requireOperatorFor(ctx, st.KubeContext, "an upgrade", install); err != nil {
			return err
		}
		if err := precheckPendingRelease(st); err != nil {
			return err
		}
		if err := precheckPublisherCensusWith(ctx, typed, st); err != nil {
			return err
		}
		if err := RefuseForPendingOperation(ctx, dyn, st.Instance, "an upgrade"); err != nil {
			return err
		}
		if err := recheckInstallRecord(ctx, typed, st, install); err != nil {
			return err
		}
		return check(ctx)
	})
	if err != nil {
		return err
	}
	defer giveBackUpgradeClaim(ctx, claim)
	return pauseExecutionUnavailable(p.record.Phase)
}

func pauseExecutionUnavailable(phase string) error {
	return fmt.Errorf("the accepted v2 pause is in phase %q. This build can record the plan but cannot execute it", phase)
}
