// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"time"

	"github.com/fatih/color"
	"k8s.io/client-go/dynamic"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// FinishBootstrapPhase records how a bootstrap run ENDED on its declaration. The
// command layer calls it before giving the cluster lock back (finishClaim).
//
// It returns an error only for the one case where the stamp is correctness rather
// than courtesy: see recordRunEnded.
func FinishBootstrapPhase(ctx context.Context, st *State, runErr error) error {
	return finishBootstrapPhase(ctx, st, runErr, func() (dynamic.Interface, error) {
		dyn, _, _, err := kubeClients(st.KubeContext)
		return dyn, err
	})
}

// finishBootstrapPhase is FinishBootstrapPhase with the connection supplied.
//
// 🔴 A run that failed before writing the declaration leaves the phase it found:
// it changed nothing, so it has no outcome to record.
//
// 🔴 SPLIT BECAUSE THIS IS NOW WHAT PROTECTS A LIVE INSTANCE. Bootstrap's Ready stamp is
// the only bootstrap write that removes the first-bootstrap record, so a version of this
// that returned without stamping — or stamped without the run's claim, over a reclaimer's
// declaration — would leave every successful bootstrap open to the next plain one. Built
// from a kubeconfig inside, none of it was reachable by a test. The connection is a
// function rather than a client so a dry run still connects to nothing.
func finishBootstrapPhase(ctx context.Context, st *State, runErr error, connect func() (dynamic.Interface, error)) error {
	if st.DryRun || st.RecoveryHold {
		return nil
	}
	if runErr != nil && !st.DeclarationWritten {
		out(ctx).println("The instance's recorded phase is unchanged: this run stopped before it wrote anything to the declaration.")
		return nil
	}
	dyn, err := connect()
	if err != nil {
		return runEndUnrecorded(out(ctx), "bootstrap", st, runErr,
			fmt.Errorf("connecting to the cluster to record the instance phase: %w", err))
	}
	return recordRunEnded(ctx, dyn, "bootstrap", st.Instance, st, st.Claim, runErr)
}

// recordRunEnded stamps Ready or Failed on the declaration at the end of a bootstrap
// or an upgrade — the one implementation both verbs' terminal stamps go through, so
// the rules below cannot be honoured by one verb and forgotten by the other.
//
// 🔴 A FENCED RUN WRITES NOTHING. Once the claim is lost the declaration belongs to
// whoever reclaimed it, and stamping Failed would overwrite the phase of a run that is
// live and doing well. ConfirmHeld is what establishes that — asked of the API server
// here, not read from the renewal loop's cached flag, which can be a full interval out
// of date at exactly this moment ("Wait for readiness" runs without a fence).
//
// 🔴 AND NOT OVER A TEARDOWN. Destroying is the phase value another command ACTS on —
// writeInstanceCR refuses a rebuild over it and hydrateUpgradeState refuses an upgrade
// over it — so stamping it out would remove the only cluster-side evidence that the
// cluster holds half an instance. The refusals upstream should mean this never fires;
// the guarantee is made local to the function that would do the damage.
//
// 🔴 THE STAMP IS A COURTESY — EXCEPT AFTER A RUN THAT ENDED WELL OVER AN INSTANCE
// WHOSE FIRST BOOTSTRAP HAD NOT FINISHED. Everywhere else a phase that did not land is
// a warning: a run that worked must not be reported as failed because an annotation
// did not. But that run's Ready write is what removes the first-bootstrap record
// (setInstancePhase), and a record left standing over the instance the run just made
// live is a later bootstrap let through over a running instance. So in that one case —
// fenced, unreadable, or a write that failed — the run is reported as failed, with the
// remedy: run the same command again, which reuses everything and records it.
func recordRunEnded(ctx context.Context, dyn dynamic.Interface, verb, instance string, st *State, claim *Claim, runErr error) error {
	// Detached from the caller's cancellation: Ctrl+C is when the terminal phase
	// matters most, and it is also when the run's context is already dead.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	phase := dcv1beta1.PhaseReady
	if runErr != nil {
		phase = dcv1beta1.PhaseFailed
	}
	// 🔴 A CONFLICT IS RE-READ, NOT REPORTED. The stamp names the revision it read, so a teardown
	// begun meanwhile is never overwritten; but the operator writes the declaration's status as a
	// matter of course, and that also moves the revision. One such write between the read and the
	// patch would otherwise leave an upgrade that succeeded saying Upgrading, with a warning. So a
	// conflict reads the declaration again, asks the lock again, honours a teardown, and tries again,
	// a bounded number of times.
	uid := st.InstanceUID
	for attempt := 1; ; attempt++ {
		current, readErr := readInstanceCR(cleanup, dyn, instance)
		if readErr != nil {
			return runEndUnrecorded(out(ctx), verb, st, runErr, readErr)
		}
		if claim != nil {
			if err := claim.ConfirmHeld(cleanup); err != nil {
				err = fmt.Errorf("could not confirm the cluster lock before recording the outcome: %w", err)
				if verb == "upgrade" {
					return err
				}
				return runEndUnrecorded(out(ctx), verb, st, runErr, err)
			}
		}
		if current == nil {
			if st.pause != nil && runErr == nil {
				return fmt.Errorf("Instance %q disappeared before recording Ready", instance)
			}
			return nil
		}
		if attempt == 1 && uid == "" {
			uid = string(current.UID)
		}
		if string(current.UID) != uid || current.DeletionTimestamp != nil {
			return fmt.Errorf("refusing to record %s on instance %q because its declaration was replaced or is being deleted", phase, instance)
		}
		if current.Annotations[dcv1beta1.AnnotationPhase] == dcv1beta1.PhaseDestroying {
			if st.pause != nil && runErr == nil {
				return fmt.Errorf("Instance %q is being destroyed and cannot be recorded Ready", instance)
			}
			out(ctx).println(color.YellowString(
				"warning: instance %q is part-way through being DESTROYED, so this %s left the "+
					"declaration saying so rather than recording itself as %s.\n"+
					"  Finish the teardown with `dcctl destroy %s`, which is resumable, and build it "+
					"again with `dcctl bootstrap` afterwards.", instance, verb, phase, instance))
			return nil
		}
		err := patchInstancePhase(cleanup, dyn, current, phase, true)
		if err == nil {
			return nil
		}
		if apierrors.IsConflict(err) && attempt < maxRunEndStampAttempts {
			continue
		}
		return runEndUnrecorded(out(ctx), verb, st, runErr, err)
	}
}

// maxRunEndStampAttempts bounds recordRunEnded's re-reads after a conflicting write.
const maxRunEndStampAttempts = 3

// runEndUnrecorded is what a terminal stamp that could not be made amounts to. After a
// FAILED run, or over an instance whose first bootstrap had already finished, it is a
// warning and nil, which is what it always was. After a SUCCESSFUL run over an
// unfinished one it is the run's error: see recordRunEnded.
func runEndUnrecorded(c console, verb string, st *State, runErr, err error) error {
	if st.pause != nil && runErr == nil {
		return fmt.Errorf("recording Ready for Instance %q: %w. Rerun the same dcctl upgrade", st.Instance, err)
	}
	if runErr != nil || !st.UnfinishedBootstrap {
		c.println(color.YellowString("warning: could not record the instance phase (%v)", err))
		return nil
	}
	return fmt.Errorf("instance %q is running, but dcctl could not record that its %s finished (%w). "+
		"Until it does, its declaration still says its first bootstrap never finished, so a later "+
		"`dcctl bootstrap` would run over it. Run `dcctl %s %s %s` again with the same flags: it reuses "+
		"everything the instance holds, and records it",
		st.Instance, verb, err, verb, st.Provider, st.Instance)
}
