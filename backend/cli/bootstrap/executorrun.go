// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	dcapi "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/executor"
	"github.com/devicechain-io/dcctl/releasemanifest"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

const (
	runnerPollInterval = 10 * time.Second
	// runnerReportInterval is how often a run in progress says it is still going, and
	// runnerStepInterval how soon a new step is reported.
	runnerReportInterval = 20 * time.Second
	runnerStepInterval   = 2 * time.Second
	maxOperationStep     = 256
)

// ExecutorRunOptions is one runner: the worker that executes the requests the in-cluster executor
// accepted, on the machine that holds the instances' infrastructure state and escrow.
type ExecutorRunOptions struct {
	Provider     Provider
	KubeContext  string
	DcctlVersion string
	// EscrowDir holds <instance>-rootkey.escrow; empty means dcctl's own escrow directory.
	EscrowDir string
	// Once handles what is waiting and returns, instead of waiting for more.
	Once bool
}

// executorRunner is a running worker. Its fields that are functions are the seams a test
// replaces: everything around them is reads and compare-and-set writes of the request.
type executorRunner struct {
	opts ExecutorRunOptions
	// release is the tag this dcctl's own release manifest carries, which is how a request and an
	// approval name a release. opts.DcctlVersion is the same number without its "v".
	release string
	id      string
	dyn     dynamic.Interface
	typed   kubernetes.Interface
	claimNS string
	out     io.Writer
	upgrade func(context.Context, Provider, UpgradeOptions) error
	sleep   func(context.Context, time.Duration) error
	now     func() time.Time
}

// RunExecutor executes accepted requests one at a time until ctx ends. It takes the runner lease
// first, so a cluster has one runner, and the in-cluster executor accepts requests only while that
// lease is live.
//
// 🔴 IT IS NOT AN IN-CLUSTER JOB, because the work needs the instance's OpenTofu state, its escrow
// and its owner's credentials, and all three live with the operator. Running dcctl's own Upgrade
// here means a console upgrade has every check, the cluster lock and the re-run rules of one typed
// by hand, and nothing about the instance's keys leaves this machine.
func RunExecutor(ctx context.Context, opts ExecutorRunOptions, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	release, err := runnerReleaseOf(StampedReleaseManifest())
	if err != nil {
		return err
	}
	// 🔴 THE CONTEXT IS NAMED ONCE AND PASSED TO EVERY RUN. A request read from this cluster must
	// never act on whatever cluster this machine's record names for an instance of that name;
	// Upgrade refuses the two disagreeing only when it is told where the request came from.
	target, err := freezeKubeTarget(opts.KubeContext)
	if err != nil {
		return err
	}
	opts.KubeContext = target.Context
	dyn, enrollment, err := readEnrolledExecutor(ctx, opts.KubeContext, "run")
	if err != nil {
		return err
	}
	claimNS, typed, err := ClaimClients(opts.KubeContext)
	if err != nil {
		return err
	}
	id, err := newRunnerID()
	if err != nil {
		return err
	}
	r := &executorRunner{opts: opts, release: release, id: id, dyn: dyn, typed: typed, claimNS: claimNS, out: out,
		upgrade: Upgrade, sleep: sleepCtx, now: time.Now}
	approved, err := enrollmentApprovedReleases(enrollment)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(approved, func(a dcapi.ApprovedRelease) bool { return a.Release == release }) {
		fmt.Fprintf(out, "Release %s is not approved on this enrollment yet, so every request will be refused until you run dcctl executor releases allow.\n", release)
	}
	lease, err := takeRunnerLease(ctx, typed, id, release, r.sleep, out)
	if err != nil {
		return err
	}
	defer lease.release()
	fmt.Fprintf(out, "Runner %s is ready on context %s for release %s. Leave it running; stop it with Ctrl+C.\n", id, operatorValue(opts.KubeContext), release)
	return r.loop(lease.ctx)
}

// runnerReleaseOf is the release a runner deploys: the one its own manifest records, the same record
// 'dcctl executor releases allow' approves.
func runnerReleaseOf(m releasemanifest.Manifest, err error) (string, error) {
	if errors.Is(err, releasemanifest.ErrNotStamped) {
		return "", errors.New("refusing to run: this dcctl is not a release build, and a runner deploys only its own release")
	}
	if err != nil {
		return "", fmt.Errorf("refusing to run: %w", err)
	}
	return m.Release, nil
}

// newRunnerID names a runner without naming its user or machine: the id is shown to the provider.
func newRunnerID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generating a runner id: %w", err)
	}
	return "runner-" + hex.EncodeToString(b[:]), nil
}

func (r *executorRunner) loop(ctx context.Context) error {
	for {
		err := r.pass(ctx)
		if ctx.Err() != nil {
			if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
				return cause
			}
			return nil
		}
		if r.opts.Once {
			return err
		}
		if err != nil {
			fmt.Fprintf(r.out, "%s; trying again.\n", err)
		}
		if r.sleep(ctx, runnerPollInterval) != nil {
			continue
		}
	}
}

// pass settles what a run left unfinished, then executes what is accepted, oldest first.
func (r *executorRunner) pass(ctx context.Context) error {
	objects, err := listExecutorResource(ctx, r.dyn, operationGVR)
	if err != nil {
		return fmt.Errorf("reading requests: %w", err)
	}
	ops := make([]dcapi.InstanceOperation, 0, len(objects))
	for _, object := range objects {
		var op dcapi.InstanceOperation
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &op); err != nil {
			return fmt.Errorf("reading request %s: %w", object.GetName(), err)
		}
		if op.Spec.ProtocolVersion <= dcapi.ExecutorProtocolVersion {
			ops = append(ops, op)
		}
	}
	slices.SortFunc(ops, func(a, b dcapi.InstanceOperation) int {
		return a.CreationTimestamp.Compare(b.CreationTimestamp.Time)
	})
	var problems []error
	for i := range ops {
		// Nothing runs between passes, so this includes a request of this runner whose end could not
		// be written.
		if ops[i].Status.Phase == dcapi.OperationRunning && ctx.Err() == nil {
			if err := r.settle(ctx, &ops[i]); err != nil {
				problems = append(problems, fmt.Errorf("settling %s: %w", ops[i].Name, err))
			}
		}
	}
	for i := range ops {
		if ops[i].Status.Phase == dcapi.OperationPending && ops[i].Status.Reason == dcapi.OperationReasonAccepted && ctx.Err() == nil {
			if err := r.execute(ctx, &ops[i]); err != nil {
				problems = append(problems, fmt.Errorf("running %s: %w", ops[i].Name, err))
			}
		}
	}
	return errors.Join(problems...)
}

// verdict is how a request ended.
type operationVerdict struct {
	phase           dcapi.OperationPhase
	reason, message string
}

func failed(reason, message string) operationVerdict {
	return operationVerdict{phase: dcapi.OperationFailed, reason: reason, message: message}
}

// execute takes one accepted request and runs it. The authority is checked again here, with the
// executor's own rules against what the cluster holds now: the acceptance may be a minute old, and
// the owner may have withdrawn the instance since.
func (r *executorRunner) execute(ctx context.Context, op *dcapi.InstanceOperation) error {
	ready, refusal, err := r.recheck(ctx, op)
	if err != nil || !ready {
		return err
	}
	now := metav1.NewTime(r.now())
	taken := op.DeepCopy()
	taken.Status.Phase, taken.Status.Reason = dcapi.OperationRunning, "Executing"
	taken.Status.Message = "A runner is executing the request."
	taken.Status.Runner, taken.Status.StartedAt, taken.Status.ReportedAt, taken.Status.Step = r.id, &now, &now, "Checking the instance"
	// Compare-and-set on the revision that was read as accepted: whoever wins runs it.
	taken, err = r.writeOperationStatus(ctx, taken)
	if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if refusal != "" {
		return r.finish(ctx, taken, failed("NotAllowed", "Nothing was changed. "+refusal))
	}
	fmt.Fprintf(r.out, "\n%s: %s of %s to %s\n", taken.Name, taken.Spec.Action, taken.Spec.Instance, taken.Spec.Release)
	verdict := r.run(ctx, taken)
	fmt.Fprintf(r.out, "\n%s: %s (%s)\n", taken.Name, verdict.phase, verdict.reason)
	return r.finish(ctx, taken, verdict)
}

// recheck asks the executor's rules about op again. ready is false when they cannot answer yet.
func (r *executorRunner) recheck(ctx context.Context, op *dcapi.InstanceOperation) (ready bool, refusal string, err error) {
	object, err := readExecutorEnrollment(ctx, r.dyn)
	if err != nil {
		return false, "", err
	}
	if object == nil {
		return true, "The executor is no longer enrolled.", nil
	}
	var enrollment dcapi.ExecutorEnrollment
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &enrollment); err != nil {
		return false, "", err
	}
	instance, err := readInstanceCR(ctx, r.dyn, op.Spec.Instance)
	if err != nil {
		return false, "", err
	}
	undecided := op.DeepCopy()
	undecided.Status = dcapi.InstanceOperationStatus{}
	runner := &executor.Runner{Release: r.release}
	verdict := executor.Decide(executor.DecideInput{Enrollment: &enrollment, Verification: executor.Verification{Ready: true},
		Operation: undecided, Instance: instance,
		Registry: executor.Registry{dcapi.ActionUpgrade: runner, dcapi.ActionAreaChange: runner}})
	switch verdict.Phase {
	case dcapi.OperationPending:
		return true, "", nil
	case dcapi.OperationRefused:
		return true, verdict.Message, nil
	}
	return false, "", nil
}

// run performs the request: a rehearsal, whose refusals leave the instance untouched, then the
// run itself. It never forces, skips or accepts anything an operator would be asked about.
func (r *executorRunner) run(ctx context.Context, op *dcapi.InstanceOperation) operationVerdict {
	report := r.startReporting(ctx, op)
	defer report.stop()
	saved := stdConsole.step
	stdConsole.step = report.step
	defer func() { stdConsole.step = saved }()

	opts := UpgradeOptions{Options: Options{Instance: op.Spec.Instance, KubeContext: r.opts.KubeContext}, DcctlVersion: r.opts.DcctlVersion}
	if r.opts.EscrowDir != "" {
		opts.EscrowFile = filepath.Join(r.opts.EscrowDir, filepath.Base(mustDefaultEscrowPath(op.Spec.Instance)))
	}
	done := "The instance runs " + op.Spec.Release + "."
	switch change := op.Spec.AreaChange; {
	case op.Spec.Action == dcapi.ActionUpgrade:
		opts.ImageVersion = op.Spec.Release
	case op.Spec.Action == dcapi.ActionAreaChange && change != nil && change.Disable != "":
		opts.DisableArea = string(change.Disable)
		done = "Area " + opts.DisableArea + " is disabled. Its data is kept."
	case op.Spec.Action == dcapi.ActionAreaChange && change != nil:
		for _, area := range change.Enable {
			opts.EnableAreas = append(opts.EnableAreas, string(area))
		}
		done = "Enabled: " + strings.Join(opts.EnableAreas, ", ") + "."
	default:
		return failed("NotAllowed", "Nothing was changed. This runner does not perform "+string(op.Spec.Action)+".")
	}
	ctx = withExecutingOperation(ctx, string(op.UID))
	rehearsal := opts
	rehearsal.DryRun = true
	if err := r.upgrade(ctx, r.opts.Provider, rehearsal); err != nil {
		return r.failedHere(op, err, "PreflightFailed", "Nothing was changed. The rehearsal was refused.")
	}
	if ctx.Err() != nil {
		return failed("RunnerStopped", "Nothing was changed. The runner was stopped before it began.")
	}
	// A rehearsal takes a while, and the owner may have withdrawn the instance during it.
	switch ready, refusal, err := r.recheck(ctx, op); {
	case err != nil:
		return r.failedHere(op, err, "RecheckFailed", "Nothing was changed. The approval could not be read again after the rehearsal.")
	case !ready:
		return failed("RecheckFailed", "Nothing was changed. The executor was not ready after the rehearsal.")
	case refusal != "":
		return failed("NotAllowed", "Nothing was changed. "+refusal)
	}
	opts.AssumeYes = true
	if err := r.upgrade(ctx, r.opts.Provider, opts); err != nil {
		if began, readErr := r.began(ctx, op); readErr == nil && !began {
			return r.failedHere(op, err, "RefusedBeforeChange", "Nothing was changed. The run was refused before it began.")
		}
		return r.failedHere(op, err, "RunFailed", "It failed while "+report.last()+". The instance may be part changed; correct the cause and request it again.")
	}
	return operationVerdict{phase: dcapi.OperationSucceeded, reason: "Completed", message: done}
}

// failedHere prints err on this terminal and answers the provider with fixed text. An error of a run
// can name this machine's user, host and files, and quote a tool's output; none of it is the
// provider's to read.
func (r *executorRunner) failedHere(op *dcapi.InstanceOperation, err error, reason, message string) operationVerdict {
	fmt.Fprintf(r.out, "\n%s: %v\n", op.Name, err)
	return failed(reason, message+" The owner of the cluster can read the cause where the runner runs.")
}

// began reports whether the instance's declaration names this request, which the run writes in the
// same update that moves the instance.
func (r *executorRunner) began(ctx context.Context, op *dcapi.InstanceOperation) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	instance, err := readInstanceCR(ctx, r.dyn, op.Spec.Instance)
	if err != nil {
		return false, err
	}
	return instance != nil && instance.Annotations[dcapi.AnnotationLastOperation] == string(op.UID), nil
}

// settle decides how a request ended whose runner is gone or could not report, from what the instance itself records.
// It leaves the request alone while the run that took it still holds the cluster lock.
func (r *executorRunner) settle(ctx context.Context, op *dcapi.InstanceOperation) error {
	held, err := r.runStillHoldsTheLock(ctx, op)
	if err != nil || held {
		return err
	}
	instance, err := readInstanceCR(ctx, r.dyn, op.Spec.Instance)
	if err != nil {
		return err
	}
	verdict := judgeInterrupted(op, instance)
	fmt.Fprintf(r.out, "%s was left without a result: %s (%s)\n", op.Name, verdict.phase, verdict.reason)
	return r.finish(ctx, op, verdict)
}

func judgeInterrupted(op *dcapi.InstanceOperation, instance *dcapi.Instance) operationVerdict {
	if instance == nil || string(instance.UID) != op.Spec.InstanceUID {
		return failed("InstanceNotFound", "The runner stopped, and the instance is no longer there.")
	}
	if instance.Annotations[dcapi.AnnotationLastOperation] != string(op.UID) {
		return failed("InterruptedBeforeChange", "The runner stopped before it changed the instance's declaration. Request it again.")
	}
	switch instance.Annotations[dcapi.AnnotationPhase] {
	case dcapi.PhaseReady:
		return operationVerdict{phase: dcapi.OperationSucceeded, reason: "Completed", message: "The instance finished the change. The runner stopped before it could report it."}
	case dcapi.PhaseFailed:
		return failed("RunFailed", "The run ended with a failure, and the runner stopped before it could report the cause. The instance may be part changed; request it again.")
	}
	return failed("Interrupted", "The runner stopped while it was changing the instance, which may be part changed. The owner of the cluster must release the stopped run's lock (dcctl instances reclaim); then request it again.")
}

// runStillHoldsTheLock reports whether a live run holds the cluster lock for op's instance. A lock
// that looks stale is watched for its whole duration before it is believed to be abandoned.
func (r *executorRunner) runStillHoldsTheLock(ctx context.Context, op *dcapi.InstanceOperation) (bool, error) {
	lease, err := PeekClaim(ctx, r.typed, r.claimNS)
	if err != nil || lease == nil || lease.Annotations[annotationClaimInstance] != op.Spec.Instance {
		return false, err
	}
	if !looksStale(lease, r.now()) {
		return true, nil
	}
	abandoned, watched, err := confirmAbandoned(ctx, r.typed, r.claimNS, r.sleep)
	return err == nil && watched != nil && !abandoned, err
}

// finish writes the verdict. It outlives a cancelled run: the end of a stopped run is exactly what
// has to be recorded.
func (r *executorRunner) finish(ctx context.Context, op *dcapi.InstanceOperation, verdict operationVerdict) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	return r.updateRunning(ctx, op, func(s *dcapi.InstanceOperationStatus) {
		now := metav1.NewTime(r.now())
		s.Phase, s.Reason, s.Message = verdict.phase, verdict.reason, verdict.message
		s.ReportedAt, s.FinishedAt = &now, &now
	})
}

var errOperationMoved = errors.New("the request is no longer this runner's")

// updateRunning edits the status of a request that is still Running under the runner op names.
func (r *executorRunner) updateRunning(ctx context.Context, op *dcapi.InstanceOperation, edit func(*dcapi.InstanceOperationStatus)) error {
	return retry.OnError(retry.DefaultBackoff, func(err error) bool {
		return apierrors.IsConflict(err) || apierrors.IsServerTimeout(err) || apierrors.IsTooManyRequests(err)
	}, func() error {
		object, err := r.dyn.Resource(operationGVR).Get(ctx, op.Name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		var live dcapi.InstanceOperation
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &live); err != nil {
			return err
		}
		if live.UID != op.UID || live.Status.Phase != dcapi.OperationRunning || live.Status.Runner != op.Status.Runner {
			return errOperationMoved
		}
		edit(&live.Status)
		_, err = r.writeOperationStatus(ctx, &live)
		return err
	})
}

func (r *executorRunner) writeOperationStatus(ctx context.Context, op *dcapi.InstanceOperation) (*dcapi.InstanceOperation, error) {
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(op)
	if err != nil {
		return nil, err
	}
	stored, err := r.dyn.Resource(operationGVR).UpdateStatus(ctx, &unstructured.Unstructured{Object: raw}, metav1.UpdateOptions{})
	if err != nil {
		return nil, err
	}
	var out dcapi.InstanceOperation
	return &out, runtime.DefaultUnstructuredConverter.FromUnstructured(stored.Object, &out)
}

func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	const mark = "..."
	return strings.ToValidUTF8(s[:limit-len(mark)], "") + mark
}
