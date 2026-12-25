// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

const (
	// ReconcileInterval is the gap between a replica's passes (core.NewPeriodicTask, default jitter).
	ReconcileInterval = 15 * time.Second
	// ReconcileWorkers is how many evaluations one replica runs at once. It is a constant: the
	// seam's own admission bounds what the instance spends, and this bounds what one pod asks of it.
	ReconcileWorkers = 2
)

// Reconciler is the SHADOW reconciler's tick: each Pass offers due intents to a pool of
// ReconcileWorkers evaluations.
//
// 🔴 A PASS BEGINS AT THE BROKER BOUNDARY. While the boundary is not held (BoundaryHeld is false,
// or there is none) a pass acquires nothing and sends nothing, and reports core.ErrPassSkipped: it
// correctly did not run. Reported as success it would advance the task's last-success time on a
// pod that is doing no work; the boundary is checked again before every acquisition, so a pass
// stops claiming the moment it is lost.
//
// 🔴 A CLAIM IS TAKEN ONLY WHEN A WORKER IS FREE. A pass never queues a claim behind a busy
// worker: a claim that waits is a lease running out with nobody evaluating. A pass therefore
// returns as soon as its workers are busy or its candidates are exhausted, and the evaluations it
// started run on, under the pass's context (the periodic task's process context), until they
// complete or that context ends. Wait blocks until they have.
type Reconciler struct {
	API       *Api
	Evaluator *Evaluator
	// BoundaryHeld is the broker precondition (the area's boundary.Held).
	BoundaryHeld func() bool
	// Report, when set, receives every evaluation a pass started, as it ends: for logs and
	// metrics. It is called from the worker's goroutine.
	Report func(TickCandidate, Evaluation, error)
	// Wave, when set, receives each answer to a request for an acting intent's next bulk change.
	Wave func(TickCandidate, string, error)
	// Backlog receives a bounded aggregate, including when both workers are occupied.
	Backlog func(DueBacklog)

	pass  string
	slots chan struct{}
	wg    sync.WaitGroup
}

// NewReconciler builds the tick over the intent resource, an evaluator and the boundary gate.
func NewReconciler(api *Api, evaluator *Evaluator, boundaryHeld func() bool) (*Reconciler, error) {
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return nil, fmt.Errorf("naming the reconciler's claims: %w", err)
	}
	return &Reconciler{
		API: api, Evaluator: evaluator, BoundaryHeld: boundaryHeld,
		pass: hex.EncodeToString(id), slots: make(chan struct{}, ReconcileWorkers),
	}, nil
}

func (r *Reconciler) held() bool { return r.BoundaryHeld != nil && r.BoundaryHeld() }

// Pass is one tick. See Reconciler.
func (r *Reconciler) Pass(ctx context.Context) error {
	if !r.held() {
		if r.Backlog != nil {
			r.Backlog(DueBacklog{})
		}
		return core.ErrPassSkipped
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(r.slots) == cap(r.slots) {
		if r.Backlog != nil {
			_, err := r.API.intentTickCandidates(ctx, 0, r.Backlog)
			return err
		}
		return nil
	}
	var reports []func(DueBacklog)
	if r.Backlog != nil {
		reports = append(reports, r.Backlog)
	}
	candidates, err := r.API.intentTickCandidates(ctx, MaxCandidatesPerPass, reports...)
	if err != nil {
		return err
	}
	visited, failed := 0, 0
	var lastErr error
	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case r.slots <- struct{}{}:
		default:
			// Every worker is busy: the rest stay due and the next pass offers them again.
			return core.PassResult(visited, failed, lastErr)
		}
		if !r.held() {
			<-r.slots
			break
		}
		visited++
		claim, outcome, err := r.API.AcquireIntent(ctx, cand.TenantID, cand.IntentID, r.pass)
		if err != nil || outcome != AcquireClaimed {
			<-r.slots
			if err != nil {
				failed, lastErr = failed+1, err
			}
			continue
		}
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			defer func() { <-r.slots }()
			ev, err := r.Evaluator.Evaluate(ctx, claim)
			if r.Report != nil {
				r.Report(cand, ev, err)
			}
			if waveDue(ev, err) && r.held() {
				if code, err := r.API.requestWave(ctx, cand); r.Wave != nil {
					r.Wave(cand, code, err)
				}
			}
		}()
	}
	if failed > 0 && lastErr == nil {
		lastErr = errors.New("a candidate could not be claimed")
	}
	return core.PassResult(visited, failed, lastErr)
}

// Wait blocks until every evaluation started by earlier passes has ended. A stopping pod cancels
// the pass context first; the evaluations then abandon their work and write nothing.
func (r *Reconciler) Wait() { r.wg.Wait() }
