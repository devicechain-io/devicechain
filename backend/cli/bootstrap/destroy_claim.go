// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/fatih/color"
	"k8s.io/client-go/dynamic"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

var destroyClaimClients = ClaimClients

// Record local intent even if the cluster is unreachable. A marker is
// useful for recovery, but it never authorizes a deletion.
//
// The second return takes back a marker THIS run wrote, for a destroy refused before its
// first change: bootstrap and upgrade refuse while the marker stands, and a destroy that
// only met another operator's lock (or a plan gone stale under it) removed nothing that a
// re-run would need to resume. A marker an earlier, unfinished destroy left is never
// taken back here: that teardown did start.
func beginDestroy(ctx context.Context, kubeContext, instance string) (*Claim, func(), error) {
	retract := func() {}
	if existed, err := DestroyInProgress(instance); err == nil && !existed {
		retract = func() {
			if path, err := destroyMarkerPath(instance); err == nil {
				_ = os.Remove(path)
			}
		}
	}
	if err := writeDestroyMarker(instance); err != nil {
		retract = func() {}
		fmt.Println(color.YellowString(
			"warning: could not record on this machine that instance %q is being destroyed (%v);\n"+
				"  continuing — but if this run dies part-way, nothing local will say a teardown started",
			instance, err))
	}
	ns, typed, err := destroyClaimClients(kubeContext)
	if err != nil {
		return nil, retract, fmt.Errorf("could not reach the cluster to take the lock before destroying: %w", err)
	}
	claim, err := AcquireClaim(ctx, typed, ns, instance, kubeContext)
	var held *ClaimHeldError
	if errors.As(err, &held) {
		retract()
	}
	return claim, retract, err
}

// errDestroyPlanStale marks a destroy refused under the lease, before its first change,
// because what it confirmed no longer describes the instance there (sameDeclaration).
var errDestroyPlanStale = errors.New("the destroy plan is stale")

func (c *Claim) confirmDestroy(ctx context.Context) error {
	if c == nil {
		return fmt.Errorf("refusing to destroy without the cluster lock: %w", ErrClaimLost)
	}
	return c.ConfirmHeld(ctx)
}

type destroyTarget struct {
	dyn      dynamic.Interface
	original *dcv1beta1.Instance
}

func (d destroyTarget) release(ctx context.Context, claim *Claim) error {
	if err := claim.confirmDestroy(ctx); err != nil {
		return err
	}
	if d.original == nil {
		return nil
	}
	_, err := releaseDeclaration(ctx, d.dyn, d.original.Name, d.original, claim.confirmDestroy)
	return err
}

// endDestroy clears the declaration's finalizer and gives the lock back.
//
// 🔴 CLEARING THE FINALIZER IS NOT OPTIONAL TIDYING — IT IS WHAT KEEPS THE
// FINALIZER FROM BEING A TRAP. Declarations carry one so that a hand-deleted CR
// cannot orphan an instance and reset the immutability baseline with it. The price
// of that is an object which only dcctl can finish deleting, and destroy is the
// one path that is supposed to. A destroy that removed everything else and left
// the declaration behind would leave every cluster it ran on holding an object
// nobody could remove, which is worse than the problem the finalizer solves.
//
// It runs only when the cluster survives the destroy. When the cluster itself is
// being deleted the declaration goes with it, and reaching into a cluster that is
// mid-teardown to tidy one object is a way to fail at the last step for no gain.
func endDestroy(ctx context.Context, claim *Claim, target destroyTarget, instance string, clusterSurvives bool, failed *error) {
	// 🔴 A FAILED DESTROY MUST NOT DELETE THE DECLARATION, and the first version of
	// this function did exactly that. It ran as an unconditional defer, so a destroy
	// that died at the Helm uninstall stripped the finalizer and removed the CR
	// while every workload was still running — manufacturing the orphaned instance
	// with no declaration that the finalizer was added to prevent, from inside the
	// change that added it.
	//
	// The declaration is only removed when the destroy actually finished. Otherwise
	// it stays, still reading Destroying, which is true and is what a resumed
	// destroy needs to find.
	// Detached for the same reason Claim.Release is: an interrupted destroy still
	// has to clear the finalizer it set, and the caller's context is dead by then.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	// 🔴 A NIL OUTCOME POINTER MEANS "NOT TOLD", AND NOT-TOLD MUST NOT MEAN SUCCESS.
	// The first version read `failed == nil || *failed == nil`, so a caller that
	// passed nothing got the DELETING branch — the exact direction this function
	// exists to prevent, reachable by omission rather than by decision. Requiring
	// the pointer makes the safe answer the default.
	switch {
	// 🔴 A THIRD OUTCOME, AND BOTH MESSAGES BELOW ARE FALSE OF IT. When a destroy meets
	// the foreign-release refusal and establishes that the instance it named has NOTHING
	// in this cluster, there is no declaration to release — that absence is the very
	// thing that was established — and nothing was left behind either. The first branch
	// would warn that the declaration "could not be removed", naming a command that
	// would also fail; the second would report a destroy that did not finish, when it
	// finished. Saying nothing is the only true answer.
	case failed != nil && errors.Is(*failed, errInstanceNotInCluster):
	// Refused under the lease before the first change: nothing was started, so there is no
	// unfinished destroy to report, and the declaration is the one a re-run confirms against.
	case failed != nil && errors.Is(*failed, errDestroyPlanStale):
	case clusterSurvives && failed != nil && *failed == nil:
		if err := target.release(ctx, claim); err != nil {
			*failed = fmt.Errorf("finishing destroy: %w", err)
			fmt.Println(color.YellowString(
				"warning: the declaration for %q could not be removed (%v). Check the current lock holder and declaration before retrying.", instance, err))
		}
	case clusterSurvives:
		fmt.Println(color.YellowString(
			"the declaration for %q was left in place because this destroy did not finish.\n"+
				"  It still records which cluster the instance lives in, which is what a re-run needs.", instance))
	}
	if claim != nil {
		claim.Release(ctx)
	}
}
