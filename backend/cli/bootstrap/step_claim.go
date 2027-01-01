// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"

	"github.com/fatih/color"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// stepDeclareInstance records what this run is about to build, then reads it back
// as the input to everything downstream.
//
// 🔴 THIS STEP IS WHAT MAKES THE INSTANCE CR REAL. The type, its closed-list
// guards and the read/write functions all landed with the schema, and until this
// step existed NOTHING CALLED THEM — a declaration that no run ever wrote and no
// run ever read. The pipeline went on deriving everything from flags, so every
// property the schema enforces (immutability across re-runs, the restore fact
// carried forward, validation against the area catalog) was enforced against an
// object that did not exist outside its own tests.
//
// The order inside the step is deliberate: lock, then declare. Writing the
// declaration first would mean the write itself is the race — two operators
// producing two different specs on one object, with the loser's values lingering
// in whichever fields the winner did not set.
func stepDeclareInstance(ctx context.Context, st *State) error {
	st.MqttDeviceUplinksGiven = st.MqttDeviceUplinks != nil
	// 🔴 THE DECLARED STORE IS CARRIED FORWARD WHEN THIS RUN NAMED NO STORE, the way the restore
	// fact is. A re-run over a live instance (a restore retry, --allow-legacy-db-removal, the
	// finish of a bootstrap that never completed) builds its declaration from FLAGS, and a
	// flagless one would resolve the defaults over the instance's real store: no store on a
	// cluster dcctl was pointed at, a fresh default one on a cluster it created. Either rewrites
	// what the instance is built on, and a store dropped from the declaration is a volume Helm
	// would then remove along with every logo and artifact on it.
	var existing *dcv1beta1.Instance
	if !st.DryRun {
		var err error
		existing, err = readInstanceDeclaration(ctx, st.KubeContext, st.Instance)
		if err != nil {
			return err
		}
		if err := checkRecoveryDeclaration(existing, st.RecoveryHold); err != nil {
			return err
		}
		// 🔴 A RE-RUN THAT MOVES THE IMAGE VERSION OF AN EXISTING DECLARATION is a version move like
		// `dcctl upgrade`'s, and is refused the same way: never to an earlier release (there is no
		// downgrade), and not while event envelopes may remain.
		if existing != nil {
			if err := refuseADowngrade(st.Instance, existing.Spec.ImageRegistry, existing.Spec.ImageVersion,
				st.ImageRegistry, st.ImageVersion); err != nil {
				return err
			}
		}
		if err := precheckBootstrapEnvelopeDowngrade(ctx, st, existing); err != nil {
			return err
		}
		if existing != nil && !st.ObjectStoreExplicit {
			st.ObjectStore = existing.Spec.ObjectStore.DeepCopy()
		}
		// 🔴 AND FOR THE FAIL-CLOSED CHOICE: a re-run that names no --mqtt-fail-closed keeps the
		// one the declaration records, rather than writing "never chose" over a decision.
		// 🔴 AND FOR THE SIZE: a re-run that names no --size keeps the one the declaration records,
		// and one that names a different size is refused (an instance keeps the size it was
		// bootstrapped with). A retry of an interrupted `bootstrap --size perf-12k` would otherwise
		// write base over it and render the instance without its preset.
		if existing != nil {
			if err := adoptRecordedSize(st, existing.Spec); err != nil {
				return err
			}
			// 🔴 AND FOR THE SHARDING LEVEL, by the same rule: a re-run keeps the recorded level and
			// one that names another is refused. Nothing moves a tenant between groups.
			if err := adoptRecordedSharding(st, existing.Spec); err != nil {
				return err
			}
		}
		if existing != nil {
			st.ShardGroups = existing.Spec.ShardGroups.DeepCopy()
		}
		if existing != nil && st.MQTTWebSocket == nil {
			st.MQTTWebSocket = copyBoolPtr(existing.Spec.MQTTWebSocket)
		}
		if existing != nil && st.MqttDeviceUplinks == nil {
			st.MqttDeviceUplinks = copyBoolPtr(existing.Spec.MQTTDeviceUplinks)
		}
		if existing != nil && st.MqttFailClosed == nil {
			st.MqttFailClosed = copyBoolPtr(existing.Spec.MQTTFailClosed)
		}
		// 🔴 THE SAME RULE FOR THE OPERATOR'S TUNING: a re-run that names no --values keeps the
		// overlay the declaration records, rather than rendering the instance without it.
		if err := adoptRecordedValuesOverlay(st, existing); err != nil {
			return err
		}
	}
	// Refuse before the declaration write: a re-run keeps the recorded size via
	// adoptRecordedSize, so writing first would turn "use a smaller --size" into
	// a second refusal. The size is settled here, including on dry runs.
	// The level's combinations again, now that a re-run has adopted the recorded size, overlay and
	// fail-closed choice: what is judged is what the declaration will say.
	if err := checkSharding(st); err != nil {
		return err
	}
	if err := checkHaNodeCapacity(ctx, st); err != nil {
		return err
	}
	if err := checkDeviceUplinksOverlay(st); err != nil {
		return err
	}
	if err := settleBootstrapTrustedProxies(ctx, st); err != nil {
		return err
	}
	// Which front end serves the host: the Gateway on a cluster with Traefik, the Ingress
	// objects on one without. After the overlay is adopted, which the answer retires keys from.
	if err := settleFrontEnd(ctx, st); err != nil {
		return err
	}
	if err := checkMQTTWebSocket(st); err != nil {
		return err
	}
	// The MQTT exposure: this run's flags over the declaration's, judged while nothing has been
	// written. After the front end is settled because gateway mode rides on it.
	var recorded *dcv1beta1.InstanceSpec
	if existing != nil {
		recorded = &existing.Spec
	}
	if err := adoptMQTTExposure(st, recorded, st.MQTTExposureGiven, st.MQTTHostGiven); err != nil {
		return err
	}
	if !st.DryRun {
		if err := settleMQTTExposurePrereqs(ctx, st); err != nil {
			return err
		}
	}
	sayMQTTExposure(out(ctx), st)
	// The development egress allowance: this run's flag over the declaration's, judged against
	// the cluster while nothing has been written.
	var recordedDev []string
	if existing != nil {
		recordedDev = recordedDevAllowEgress(existing.Annotations)
	}
	if err := settleDevAllowEgress(st, recordedDev, st.DevAllowEgressGiven); err != nil {
		return err
	}
	sayDevAllowEgress(out(ctx), st)
	if existing != nil {
		recorded, err := recordedFailedReplay(existing.Annotations)
		if err != nil {
			return err
		}
		if err := settleBootstrapFailedReplay(ctx, st, recorded); err != nil {
			return err
		}
	}
	sayFailedReplay(out(ctx), st)
	var recordedCap int32
	if existing != nil {
		recordedCap = existing.Spec.BrokerMaxConnections
	}
	if err := adoptBrokerMaxConnections(st, int(recordedCap), st.BrokerMaxConnectionsGiven); err != nil {
		return err
	}
	spec := InstanceSpecFrom(st, st.Binding, st.Provider)
	sayMqttFailClosed(out(ctx), st)
	sayMqttDeviceUplinks(out(ctx), st)
	sayUpdateStoreMountless(out(ctx), st)

	if st.DryRun {
		// 🔴 A dry run takes no lock and writes no declaration, because both are
		// writes and a plan that mutates the cluster is not a plan. It still
		// REPORTS the claim it would have met — an operator asking "what would
		// this do" is asking a question whose answer includes "refuse, because
		// somebody else is already running".
		out(ctx).doing("declaring the instance")
		out(ctx).println()
		out(ctx).wouldDo(fmt.Sprintf("declare instance %q (provider %s, profile %s)",
			st.Instance, spec.Provider, spec.Profile))
		sayValuesOverlay(out(ctx), st)
		return nil
	}

	if err := ValidateInstanceSpec(spec); err != nil {
		return err
	}

	sayValuesOverlay(out(ctx), st)
	out(ctx).doing(fmt.Sprintf("declaring instance %q", st.Instance))
	// 🔴 !OverLiveInstance, NOT true. A run is BUILDING the instance when step 3 found
	// no configuration document or found the first-bootstrap record still there, and
	// only such a run marks the declaration unfinished. A carve-out re-run (a restore,
	// --allow-legacy-db-removal) over a LIVE instance clears the mark instead: had it
	// written one, its failure would hand the next plain bootstrap a running instance.
	st.DeclarationWritten = true
	if st.RecoveryHold {
		if err := writeHeldInstanceDeclaration(ctx, st, spec, existing == nil); err != nil {
			return err
		}
	} else {
		if err := writeInstanceDeclaration(ctx, st.KubeContext, st.Instance, spec, st.DcctlVersion, !st.OverLiveInstance); err != nil {
			return err
		}
	}
	// The operator's tuning rides on the declaration, so the first upgrade finds it there.
	if valuesOverlayChanges(st) {
		if err := recordValuesOverlayFor(ctx, st.KubeContext, st.Instance, st.ValuesOverlay, lockFence(st, "recording the values overlay")); err != nil {
			return err
		}
	}
	if st.DevAllowEgressChange {
		if err := recordDevAllowEgressFor(ctx, st.KubeContext, st.Instance, st.DevAllowEgress, lockFence(st, "recording the development egress allowance")); err != nil {
			return err
		}
	}
	if st.FailedReplayChange {
		if err := recordFailedReplayFor(ctx, st.KubeContext, st.Instance, st.FailedReplayActivation, lockFence(st, "recording failed-event replay")); err != nil {
			return err
		}
	}
	out(ctx).done()

	// 🔴 READ IT BACK, AND USE WHAT COMES BACK. A declaration that is written and
	// never read is a parallel copy of the flags, and copies drift: the API server
	// applies defaults, CEL rules and the immutability checks on the way in, so
	// what lands is not necessarily what was sent. Reading it is what makes the
	// object the source of truth rather than a log of it.
	inst, err := readInstanceDeclaration(ctx, st.KubeContext, st.Instance)
	if err != nil {
		return err
	}
	if inst == nil {
		// We wrote it one call ago. Its absence now is not a fresh install, it is
		// something deleting declarations underneath a running bootstrap.
		return fmt.Errorf("the declaration for instance %q was not there immediately after being written; "+
			"something else is deleting it", st.Instance)
	}
	if err := verifyMQTTWebSocketRecorded(st, inst.Spec.MQTTWebSocket); err != nil {
		return err
	}
	if err := verifyDeviceUplinksRecorded(st.MqttDeviceUplinks, inst.Spec.MQTTDeviceUplinks); err != nil {
		return err
	}
	if err := verifyFailClosedRecorded(st.MqttFailClosed, inst.Spec.MQTTFailClosed); err != nil {
		return err
	}
	if err := verifySizeRecorded(st.Size, inst.Spec.Size); err != nil {
		return err
	}
	if err := verifyShardingRecorded(recordedSharding(st), inst.Spec.Sharding); err != nil {
		return err
	}
	if err := ValidateInstanceSpec(inst.Spec); err != nil {
		return fmt.Errorf("the declaration read back from the cluster is not usable: %w", err)
	}
	// 🔴 THE UID IS TAKEN FROM THE READ-BACK, AND ONLY THE READ-BACK CAN SUPPLY IT.
	// It is assigned by the API server when the object is created, so the spec this
	// step sent does not carry one. Every Secret dcctl mints is stamped with it to
	// separate this instance from a previous one that had the same name, and the
	// writer refuses to mint without it — so an empty value here is a bootstrap that
	// stops at the first Secret rather than one that adopts a dead generation's
	// credentials.
	st.InstanceUID = string(inst.UID)
	if st.InstanceUID == "" {
		return fmt.Errorf("the declaration for instance %q came back from the cluster with no UID, "+
			"so a Secret left behind by a previous instance of the same name could not be told "+
			"from this one's", st.Instance)
	}
	applyDeclaration(st, inst.Spec)
	// From the read-back, like the UID: what the cluster holds is what the terminal
	// stamp has to clear (recordRunEnded), not what this step meant to write.
	st.UnfinishedBootstrap = bootstrapUnfinished(inst)
	return nil
}

// The two cluster calls this step makes, as seams.
//
// Both build their own client from the kube context, which is right for a step that
// runs against a real cluster and wrong for testing the step itself — and what this
// step does with what comes BACK is now load-bearing in a way it was not: the
// declaration's UID is what separates this instance from a previous one of the same
// name, and every minted Secret is stamped with it. A step whose only test is "the
// functions it calls are correct" cannot see that value being dropped on the floor.
var (
	writeInstanceDeclaration = WriteInstanceCR
	readInstanceDeclaration  = ReadInstanceCR
)

// reportExistingClaim prints who holds the cluster lock, without taking it.
func reportExistingClaim(ctx context.Context, st *State) error {
	c := out(ctx)
	_, _, typed, err := kubeClients(st.KubeContext)
	if err != nil {
		// A dry run against an unreachable cluster still has a plan worth
		// printing; the claim is the one part of it we cannot know.
		c.println(color.YellowString("  could not check whether another operator holds this cluster (%v)", err))
		return nil
	}
	if st.OperatorNamespace == "" {
		return nil
	}
	lease, err := PeekClaim(ctx, typed, st.OperatorNamespace)
	if err != nil {
		c.println(color.YellowString("  could not check whether another operator holds this cluster (%v)", err))
		return nil
	}
	if lease == nil {
		c.println("  the cluster lock is free")
		return nil
	}
	c.println(color.YellowString("  %s", heldError(lease, st.KubeContext).Error()))
	return nil
}

// applyDeclaration feeds the read-back declaration into the state the rest of the
// pipeline runs on, so downstream steps consume the DECLARATION and not the flags
// that produced it.
//
// Only the fields a re-run can legitimately inherit are taken. The cluster binding
// and provider are immutable and already match; the image source was resolved in
// the command layer and is what the declaration was built from.
func applyDeclaration(st *State, spec dcv1beta1.InstanceSpec) {
	st.Profile = spec.Profile
	st.HA = spec.HA
	st.Compact = spec.Compact
	st.Size = sizeFromSpec(spec)
	st.Sharding = spec.Sharding
	st.NoMonitoring = !spec.Monitoring
	st.NoCNPG = !spec.CNPG
	st.IngressHost = spec.Host
	st.NoTLS = !spec.TLS
	if len(spec.ExtraFunctionalAreas) > 0 {
		st.EnableAreas = append([]string(nil), spec.ExtraFunctionalAreas...)
	}
	// Taken from the declaration and not from the flags, so a re-run keeps the store it was
	// built with. nil is a real answer (no store) and is taken as one: an instance declared
	// before this field existed has no store, and an upgrade must not invent one.
	st.ObjectStore = spec.ObjectStore.DeepCopy()
	// Likewise: the declaration is the only place the choice survives an upgrade. nil is a
	// real answer (never chose), taken as one -- an instance declared before this field
	// existed keeps the platform default rather than being handed a decision.
	st.MqttFailClosed = copyBoolPtr(spec.MQTTFailClosed)
	st.MQTTWebSocket = copyBoolPtr(spec.MQTTWebSocket)
	st.MqttDeviceUplinks = copyBoolPtr(spec.MQTTDeviceUplinks)
	st.ShardGroups = spec.ShardGroups.DeepCopy()
	st.TrustedProxies = append([]string(nil), spec.TrustedProxies...)
	st.TrustedProxiesExplicit = spec.TrustedProxiesExplicit
	st.MQTTExposure, st.MQTTHost = spec.MQTTExposure, spec.MQTTHost
	st.BrokerMaxConnections = int(spec.BrokerMaxConnections)
}
