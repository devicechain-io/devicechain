// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	dcapi "github.com/devicechain-io/dc-k8s/api/v1beta1"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	runnerLeaseDuration = 90 * time.Second
	runnerLeaseRenewal  = 15 * time.Second
)

var errRunnerReplaced = errors.New("another runner took over this cluster; this one stopped")

// runnerLease is the held lease. ctx ends when the caller's does, or when the lease is lost: a
// runner that can no longer show it is alive must not keep executing, because the next one will
// settle its request.
type runnerLease struct {
	ctx     context.Context
	client  kubernetes.Interface
	id      string
	cancel  context.CancelCauseFunc
	stopped chan struct{}
	stop    chan struct{}
}

// takeRunnerLease takes the cluster's runner lease. A lease whose holder looks gone is watched for
// its whole duration, on this machine's clock, before it is taken.
func takeRunnerLease(ctx context.Context, client kubernetes.Interface, id, release string, sleep func(context.Context, time.Duration) error, out io.Writer) (*runnerLease, error) {
	leases := client.CoordinationV1().Leases(executorNamespace)
	fill := func(l *coordinationv1.Lease) {
		seconds, now := int32(runnerLeaseDuration/time.Second), metav1.NowMicro()
		if l.Annotations == nil {
			l.Annotations = map[string]string{}
		}
		l.Annotations[dcapi.ExecutorRunnerReleaseAnnotation] = release
		l.Spec.HolderIdentity, l.Spec.LeaseDurationSeconds, l.Spec.AcquireTime, l.Spec.RenewTime = &id, &seconds, &now, &now
	}
	fresh := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: dcapi.ExecutorRunnerLease, Namespace: executorNamespace}}
	fill(fresh)
	_, err := leases.Create(ctx, fresh, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		existing, getErr := leases.Get(ctx, dcapi.ExecutorRunnerLease, metav1.GetOptions{})
		if getErr != nil {
			return nil, fmt.Errorf("reading the runner lease: %w", getErr)
		}
		if holder := ptrString(existing.Spec.HolderIdentity); holder != "" {
			if !looksStale(existing, time.Now()) {
				return nil, fmt.Errorf("another runner (%s) is already working on this cluster; stop it first. If it was killed, start this one again in %s", holder, runnerLeaseDuration)
			}
			fmt.Fprintf(out, "An earlier runner (%s) did not stop cleanly; checking for %s that it is gone.\n", holder, runnerLeaseDuration)
			abandoned, watched, watchErr := leaseAbandoned(ctx, client, executorNamespace, dcapi.ExecutorRunnerLease, runnerLeaseDuration, sleep)
			if watchErr != nil {
				return nil, fmt.Errorf("checking the runner lease: %w", watchErr)
			}
			if !abandoned || watched == nil {
				return nil, fmt.Errorf("another runner (%s) is still working on this cluster; stop it first", holder)
			}
			existing = watched
		}
		fill(existing)
		_, err = leases.Update(ctx, existing, metav1.UpdateOptions{})
	}
	if err != nil {
		return nil, fmt.Errorf("taking the runner lease: %w", err)
	}
	l := &runnerLease{client: client, id: id, stop: make(chan struct{}), stopped: make(chan struct{})}
	l.ctx, l.cancel = context.WithCancelCause(ctx)
	go l.renew()
	return l, nil
}

// renew keeps the lease until release, and past a cancelled run: a run that was told to stop is
// still unwinding, and must not look dead while it does.
func (l *runnerLease) renew() {
	defer close(l.stopped)
	ticker := time.NewTicker(runnerLeaseRenewal)
	defer ticker.Stop()
	held := time.Now()
	for {
		select {
		case <-l.stop:
			return
		case <-ticker.C:
		}
		err := l.update(func(s *coordinationv1.LeaseSpec) { now := metav1.NowMicro(); s.RenewTime = &now })
		switch {
		case err == nil:
			held = time.Now()
		case errors.Is(err, errRunnerReplaced):
			l.cancel(err)
			return
		case time.Since(held) > runnerLeaseDuration-2*runnerLeaseRenewal:
			l.cancel(fmt.Errorf("the runner lease could not be renewed: %w", err))
			return
		}
	}
}

func (l *runnerLease) update(edit func(*coordinationv1.LeaseSpec)) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(l.ctx), runnerLeaseRenewal)
	defer cancel()
	leases := l.client.CoordinationV1().Leases(executorNamespace)
	lease, err := leases.Get(ctx, dcapi.ExecutorRunnerLease, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if ptrString(lease.Spec.HolderIdentity) != l.id {
		return errRunnerReplaced
	}
	edit(&lease.Spec)
	_, err = leases.Update(ctx, lease, metav1.UpdateOptions{})
	return err
}

// release stops renewing and gives the lease back, so the executor stops accepting at once.
func (l *runnerLease) release() {
	close(l.stop)
	<-l.stopped
	_ = l.update(func(s *coordinationv1.LeaseSpec) { none := ""; s.HolderIdentity = &none })
	l.cancel(context.Canceled)
}

// operationReport writes what a run is doing onto its request.
type operationReport struct {
	mu      sync.Mutex
	current string
	changed chan struct{}
	stop    func()
}

func (p *operationReport) step(s string) {
	p.mu.Lock()
	p.current = truncateUTF8(s, maxOperationStep)
	p.mu.Unlock()
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

func (p *operationReport) last() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.current
}

// startReporting reports each step, and that the run is alive between steps, until stop. A report
// that cannot be written is only a missed report; the run goes on and the next one is tried.
func (r *executorRunner) startReporting(ctx context.Context, op *dcapi.InstanceOperation) *operationReport {
	p := &operationReport{current: op.Status.Step, changed: make(chan struct{}, 1)}
	quit, stopped := make(chan struct{}), make(chan struct{})
	p.stop = sync.OnceFunc(func() { close(quit); <-stopped })
	go func() {
		defer close(stopped)
		alive := time.NewTicker(runnerReportInterval)
		defer alive.Stop()
		for {
			select {
			case <-quit:
				return
			case <-alive.C:
			case <-p.changed:
				// Several steps in a moment are one report.
				select {
				case <-quit:
					return
				case <-time.After(runnerStepInterval):
				}
			}
			write, cancel := context.WithTimeout(context.WithoutCancel(ctx), runnerReportInterval)
			_ = r.updateRunning(write, op, func(s *dcapi.InstanceOperationStatus) {
				now := metav1.NewTime(r.now())
				s.Step, s.ReportedAt = p.last(), &now
			})
			cancel()
		}
	}()
	return p
}
