// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/internal/tofujson"
	"github.com/hashicorp/terraform-exec/tfexec"
)

// tofuExec is the one way dcctl builds a tofu runner. It embeds terraform-exec's
// Terraform and overrides only the commands whose stdout an operator wants to watch:
// Init, Apply, Destroy and StateRm stream it for their own duration; everything else
// — Show, Output, Import, Version — is promoted unchanged and prints nothing.
//
// 🔴 A READ MUST NEVER STREAM STDOUT. terraform-exec copies the stdout of EVERY
// command to the writer SetStdout names, and a read's stdout is its result: `show
// -json` is the whole state and `output -json` every output, verbatim — sensitive
// attributes included, on the operator's terminal and in CI logs. So stdout goes to
// io.Discard by default and is pointed at the terminal for the duration of one
// progress command, never left on. Stderr stays streamed for everything; it carries
// tofu's diagnostics.
//
// Not safe for concurrent use: the destination is one per runner, not one per
// command. Every root runs its commands one after another.
type tofuExec struct {
	*tfexec.Terraform
	// stdout is what terraform-exec was handed at construction and never after, so the
	// per-command switch below is a change of DESTINATION rather than a write to a
	// field terraform-exec reads from another goroutine. See streamSwitch.
	stdout *streamSwitch
	// abandonBudget is how long an INTERRUPTED progress command is waited for before
	// runUntilAbandoned gives up on it. A field rather than the constant so a test can
	// exercise the giving-up without waiting out a real budget; newTofuExec is the only
	// thing that sets it in production.
	abandonBudget time.Duration
	waitDelay     time.Duration
	stderr        io.Writer
	// stderrFilter is stderr's URL stream filter, flushed when each command ends.
	stderrFilter *installflow.URLRedactingWriter
	// target is the cluster this runner acts on, frozen at construction. Every command
	// that configures a provider re-resolves it into a kubePin and hands tofu that
	// explicit file and context: see kubePin.
	target kubeTarget
	// planned is the identity of the cluster the last Plan was made against, so applying
	// that saved plan can be refused if the cluster dcctl now reaches is another one.
	planned string
	// beforeApply, when set, runs before EVERY apply attempt this runner makes: the first, each
	// chart-download retry and the CloudNativePG retry (which is another Apply call). An error from it
	// stops that attempt, and nothing has been applied by it.
	beforeApply func(context.Context) error
	// nginxFence remembers what the install's ingress-nginx checks saw in this runner's workspace.
	nginxFence *ingressNginxFence
	// parked is set once a command has been abandoned (runUntilAbandoned). It may
	// still drain inherited pipes, so never attach another observer to this runner:
	// late output could belong to the abandoned apply. See Apply.
	parked bool
}

// streamSwitch is the one writer terraform-exec is ever given for stdout. Pointing a
// command at the terminal moves the DESTINATION behind this writer instead of calling
// SetStdout again.
//
// 🔴 SetStdout AFTER A COMMAND HAS STARTED IS A DATA RACE, and runUntilAbandoned is
// what turned that from theory into fact: terraform-exec reads tf.stdout when it
// starts a command, and an abandoned command is still inside terraform-exec when
// streaming returns and restores the quiet default from the OTHER goroutine. The race
// detector sees it, and the memory model means the parked command could go on writing
// to a destination nobody chose. Moving the target behind a mutex the writer itself
// holds makes the restore safe while a parked command is still holding the writer —
// and its writes land in io.Discard, which is where an abandoned command's output
// belongs.
type streamSwitch struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *streamSwitch) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func (s *streamSwitch) to(w io.Writer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.w = w
}

// tofuOutputsHeader is the line OpenTofu and terraform print, at column 0, above the
// output values a plan changes. hack/check-tofu-destroy-outputs.sh reads this constant
// out of this file and fails CI if the pinned OpenTofu stops printing exactly this line
// on a destroy, which is the one way the filter below can quietly stop working.
const tofuOutputsHeader = "Changes to Outputs:"

// destroyOutputsNotShown replaces that block in a destroy's output.
const destroyOutputsNotShown = "Changes to Outputs: not shown. A destroy works these values out " +
	"without this instance's settings, so several of the values OpenTofu would print here " +
	"are the configuration's defaults, not this instance's."

// outputsBlockFilter passes a destroy's stdout through line by line, except the
// "Changes to Outputs:" block, which it replaces with destroyOutputsNotShown.
//
// 🔴 WHY THE BLOCK IS FALSE, NOT MERELY NOISY. A destroy first refreshes in normal mode,
// and that works every output out again from the configuration and the variables it was
// given. destroyOpenedInstanceRoot passes two, so every output that depends on anything
// else is printed at the configuration's default: one broker server for a three-server
// instance, the default backup path for a restored one. The resource lines above the
// block come from state and are true, which is why only the block goes. It goes whole
// rather than line by line because a default can equal the instance's value by chance,
// so no single line can be told apart as true.
//
// The block is the header line and every line after it that starts with a space,
// including a multi-line value's continuation lines. The first line that does not start
// with a space ends it and is printed; a blank line ends it too. An outputs-only destroy
// (a resumed one whose resources are already gone) follows the block with OpenTofu's
// "You can apply this plan to save these new output values" paragraph, which is kept
// although the list it refers to is not shown: cosmetic, and matching more of a third
// party's prose would be the more brittle trade.
//
// Write reports len(p) unless writing to the terminal fails: dropping a line is not a
// short write.
type outputsBlockFilter struct {
	w       io.Writer
	pending []byte // an incomplete last line, held until its newline or Flush
	inBlock bool
}

func newOutputsBlockFilter(w io.Writer) *outputsBlockFilter { return &outputsBlockFilter{w: w} }

func (f *outputsBlockFilter) Write(p []byte) (int, error) {
	f.pending = append(f.pending, p...)
	for {
		i := bytes.IndexByte(f.pending, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := f.pending[:i+1]
		f.pending = f.pending[i+1:]
		if err := f.line(line); err != nil {
			return 0, err
		}
	}
}

// Flush handles a last line that has no newline. Call it only once nothing can write
// any more; see Destroy.
func (f *outputsBlockFilter) Flush() error {
	if len(f.pending) == 0 {
		return nil
	}
	line := f.pending
	f.pending = nil
	return f.line(line)
}

func (f *outputsBlockFilter) line(line []byte) error {
	text := strings.TrimRight(string(line), "\r\n")
	if f.inBlock {
		if strings.HasPrefix(text, " ") {
			return nil
		}
		f.inBlock = false
	}
	if text == tofuOutputsHeader {
		f.inBlock = true
		_, err := io.WriteString(f.w, destroyOutputsNotShown+"\n")
		return err
	}
	_, err := f.w.Write(line)
	return err
}

// newTofuExec builds the runner for one root with stdout quiet and stderr streamed.
//
// kubeContext is the cluster the runner is allowed to act on. There is no way to build
// a runner that resolves its own: Apply, Plan, Import and Destroy pin it (kubePin).
func newTofuExec(rootdir, tofuBin, kubeContext string) (*tofuExec, error) {
	target, err := freezeKubeTarget(kubeContext)
	if err != nil {
		return nil, err
	}
	tf, err := tfexec.NewTerraform(rootdir, tofuBin)
	if err != nil {
		return nil, err
	}
	stdout := &streamSwitch{w: io.Discard}
	tf.SetStdout(stdout)
	// stderr is a tool's output dcctl prints, so it passes the URL stream filter: a
	// diagnostic quoting a restore source or an endpoint quotes its credential too.
	stderr := installflow.NewURLRedactingWriter(os.Stderr)
	tf.SetStderr(stderr)
	return &tofuExec{Terraform: tf, stdout: stdout, abandonBudget: tofuAbandonBudget, waitDelay: time.Minute,
		stderr: stderr, stderrFilter: stderr, target: target}, nil
}

// useConsole sends the runner's stderr to c rather than the process's own. Called
// once, straight after newTofuExec and before any command: terraform-exec reads the
// writer when a command starts, so setting it afterwards would race a running one.
func (t *tofuExec) useConsole(c console) {
	t.stderrFilter = installflow.NewURLRedactingWriter(c.stderr())
	t.stderr = t.stderrFilter
	t.Terraform.SetStderr(t.stderr)
}

// Both apply runners use the same graceful-stop budget.
func (t *tofuExec) SetWaitDelay(delay time.Duration) error {
	if err := t.Terraform.SetWaitDelay(delay); err != nil {
		return err
	}
	t.waitDelay = delay
	return nil
}

// tofuAbandonBudget is how long dcctl goes on waiting for an INTERRUPTED tofu command
// before it stops waiting and says so. It is armed only once the context is cancelled
// and never while a run is live, so a long legitimate apply is not on a clock.
//
// 🔴 IT MUST EXCEED tofuGracefulStopBudget, and not by a rounding error. Until that
// budget expires the interrupted tofu is legitimately still working — finishing the
// helm_release in flight and writing its state — and terraform-exec has not yet
// escalated to SIGKILL. A budget shorter than that would report a graceful stop still
// in progress as abandoned, which is the same wrong answer pointing the other way: it
// would tell an operator their infrastructure is in an unknown state while tofu was
// about to tell them exactly what it did. The extra minute is for the pipe to reach
// EOF after the SIGKILL lands.
const tofuAbandonBudget = tofuGracefulStopBudget + time.Minute

// errTofuAbandoned is what a cancelled progress command becomes when it never
// returned. It carries the operator sentence itself, because "apply failed" and
// "apply was left mid-flight" call for different next moves and only one of them is
// true here: dcctl stopped LOOKING, it did not stop the work.
var errTofuAbandoned = errors.New(
	"dcctl stopped waiting for the interrupted OpenTofu command. OpenTofu itself has " +
		"gone, but something it started — a provider plugin, most likely — outlived it and " +
		"is still holding the pipe dcctl reads its output from, so dcctl cannot see the " +
		"command end. It was asked to stop gracefully and to write its state before this " +
		"point and very probably did, but nothing here witnessed that: treat this " +
		"instance's infrastructure as PARTIALLY APPLIED rather than untouched. Re-run the " +
		"same command — the apply is idempotent and reconciles whatever was left half " +
		"done. Assuming nothing happened is the one reading that is not safe")

// runUntilAbandoned runs a tofu command and, if the context has been cancelled, stops
// waiting for it after budget.
//
// 🔴 THE TIMER IS ARMED ONLY AFTER ctx IS DONE. A budget armed at entry is a kill
// switch on every long apply, which is the opposite of what this is for: an apply that
// nobody interrupted is waited for forever, exactly as before.
//
// The abandoned goroutine is LEAKED on purpose. It is reading a pipe a third
// process holds open, so there is nothing to cancel and no
// way to unblock it; dcctl is a short-lived CLI on its way to exit, and one parked
// goroutine costs it nothing. The result channel is buffered for the same reason — a
// leaked goroutine that eventually DOES finish must be able to send and go away rather
// than block on a send nobody will ever receive.
func runUntilAbandoned(ctx context.Context, budget time.Duration, run func() error) error {
	res := make(chan error, 1)
	go func() { res <- run() }()

	select {
	case err := <-res:
		return err
	case <-ctx.Done():
	}

	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case err := <-res:
		return err
	case <-timer.C:
		// A result that arrived in the same instant the budget expired wins. Go picks
		// a ready select case at random, so without this a command that finished
		// exactly on the boundary would sometimes be reported as abandoned — telling
		// an operator their infrastructure is in an unknown state when the command had
		// just said what it did.
		select {
		case err := <-res:
			return err
		default:
		}
		return fmt.Errorf("%w (dcctl waited %s after the interrupt)", errTofuAbandoned, budget)
	}
}

// errTofuInterruptedUnseen is what a command interrupted at the edge of its run
// becomes: see tofuCmdErr.
var errTofuInterruptedUnseen = errors.New(
	"the OpenTofu command was interrupted, and dcctl could not see how it ended: treat " +
		"this instance's infrastructure as PARTIALLY APPLIED rather than untouched, and " +
		"re-run the same command")

// tofuCmdErr makes an error terraform-exec returned safe to print.
//
// 🔴 terraform-exec CAN RETURN AN ERROR WHOSE Error() PANICS. When the context is
// cancelled it wraps whatever the command itself returned in its own context error
// type, and that inner error is nil in two cases: the cancel landed just after the
// process started (the start succeeded), or the command was interrupted and still
// exited 0. Error() then dereferences the nil inner error, and the first thing that
// prints it — the URL redaction on the way out of every progress command — takes dcctl
// down with a nil-pointer panic in place of the stop the operator asked for.
//
// The type is unexported, so it is recognised by its shape: a context error (errors.Is
// answers for context.Canceled or DeadlineExceeded) that unwraps to nothing. It becomes
// errTofuInterruptedUnseen wrapping the context's own error, so errors.Is keeps
// answering for it. That is read from ctx, not from err: terraform-exec's type answers
// errors.Is for BOTH context errors whichever one it holds. Neither case says what the
// command did — in the first dcctl never waited for it at all — so the words claim
// nothing about it either way.
func tofuCmdErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	u, ok := err.(interface{ Unwrap() error })
	if !ok || u.Unwrap() != nil ||
		!(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return err
	}
	cause := ctx.Err()
	if cause == nil {
		cause = context.Canceled // the shape only ever comes from a done context
	}
	return fmt.Errorf("%w: %w", errTofuInterruptedUnseen, cause)
}

// streaming runs a progress command with stdout on the terminal, so a long apply is
// not a silent wait.
//
// 🔴 THE VERSION IS READ FIRST, WHILE STDOUT IS STILL QUIET. terraform-exec runs
// `version -json` inside Init (and inside other commands for some options) the first
// time it needs the version, and that command's stdout is merged into the same
// writer — so without this the first Init prints a JSON document. The result is
// cached on the runner, so this costs one call per root, not one per command.
//
// 🔴 IT IS ALSO WHERE AN INTERRUPTED COMMAND IS GIVEN UP ON. See runUntilAbandoned
// and the WaitDelay paragraph in applyInfra for why terraform-exec cannot be relied
// on to return here at all. The cover is deliberately the four PROGRESS commands and
// not every tofu call: those are the ones that run for minutes, so those are the ones
// an operator interrupts, and they are the ones that leave a provider plugin running
// long enough to orphan the pipe. The version read above is outside it on purpose —
// `version -json` starts no providers, so it has nothing to orphan the pipe TO.
//
// 🔴 WHAT IT STREAMS PASSES THE URL STREAM FILTER (installflow.URLRedactingWriter): a
// plan or an apply prints the restore source and the backup endpoint it was given,
// and a credential written into either is printed with it, on every presenter.
func (t *tofuExec) streaming(ctx context.Context, run func() error) error {
	w := installflow.NewURLRedactingWriter(out(ctx).stdout())
	err := t.streamingTo(ctx, w, run)
	if ferr := w.Flush(); ferr != nil && err == nil {
		err = ferr
	}
	return err
}

// streamingTo is streaming with stdout sent to w instead of straight to the terminal.
func (t *tofuExec) streamingTo(ctx context.Context, w io.Writer, run func() error) error {
	if _, _, err := t.Version(ctx, false); err != nil {
		return tofuCmdErr(ctx, err)
	}
	t.stdout.to(w)
	// Restored on the way out even when the command below is abandoned, so a read that
	// follows an abandoned apply still cannot print the state — and safely, because the
	// parked command holds the same writer rather than a field this is overwriting.
	defer t.stdout.to(io.Discard)
	// runTool is runUntilAbandoned plus the engine run's books on the command: see it
	// for why an abandoned command keeps a re-run out until it really exits.
	err := runTool(ctx, t.abandonBudget, tofuGracefulStopBudget, func() error { return tofuCmdErr(ctx, run()) })
	if errors.Is(err, errTofuAbandoned) {
		t.parked = true
	}
	if t.stderrFilter != nil {
		_ = t.stderrFilter.Flush()
	}
	// A failed command's error carries what it wrote to stderr.
	return installflow.RedactURLsInError(err)
}

// Init initialises the root and moves its lock file onto the provider versions the
// embedded configuration pins.
//
// 🔴 -upgrade IS NOT OPTIONAL HERE, AND THERE IS NO WAY TO PASS AN OPTION THAT TURNS
// IT OFF. The lock file is machine-local (nothing ships one), so without -upgrade it
// freezes whatever the FIRST init on this machine resolved, and a dcctl that needs a
// newer provider then fails every command on every existing cluster with "locked
// provider ... does not match configured version constraint" -- install, upgrade and
// destroy alike. That was not hypothetical: the kubernetes provider a cluster first
// resolved (2.38.0) is the one that makes a failed install unrecoverable, so the
// clusters the newer pin exists for are exactly the ones whose lock holds the old one.
// The versions.tf pins are exact, so -upgrade selects exactly them and moves nothing
// the shipped configuration did not move.
//
// The cost is that every init asks the provider registry (or a configured mirror)
// which versions exist, including a destroy whose providers are already cached.
func (t *tofuExec) Init(ctx context.Context) error {
	return t.streaming(ctx, func() error { return t.Terraform.Init(ctx, tfexec.Upgrade(true)) })
}

// pin resolves the cluster for one provider-configuring command. The merged kubeconfig
// a multi-file KUBECONFIG needs lives beside the root's directory, which is owner-only.
func (t *tofuExec) pin() (kubePin, error) {
	return resolveKubePin(t.target, filepath.Dir(t.WorkingDir()))
}

// pinVars are the two -var settings that make a command act on the pin. They are
// appended AFTER the caller's, and OpenTofu takes the last -var of a name, so a
// kubeconfig_context the caller's list carries cannot outrank the pin.
func pinVars(p kubePin) (path, kctx *tfexec.VarOption) {
	return tfexec.Var("kubeconfig_path=" + p.Path), tfexec.Var("kubeconfig_context=" + p.Context)
}

func (t *tofuExec) Apply(ctx context.Context, opts ...applyOption) error {
	run := runFrom(ctx)
	saved := usesSavedPlan(opts)
	attempt := func() error {
		// The state this attempt would act on is judged here, at the one place every attempt passes,
		// so a retry cannot apply what the first attempt's check never saw.
		if t.beforeApply != nil {
			if err := t.beforeApply(ctx); err != nil {
				return err
			}
		}
		// The kubeconfig can change during backoff. Resolve it afresh and keep the
		// merged file and its arguments only for this attempt.
		pin, err := t.pin()
		if err != nil {
			return err
		}
		defer pin.release()
		args := opts
		if saved {
			// A saved plan carries its variables and rejects -var. Only apply a
			// plan this runner made against the same cluster.
			if t.planned == "" || t.planned != pin.identity {
				return fmt.Errorf("refusing to apply a saved plan: it was made against %q but dcctl "+
					"now reaches %q. Plan again", t.planned, pin.identity)
			}
		} else {
			args = append(opts[:len(opts):len(opts)],
				applyVar("kubeconfig_path="+pin.Path), applyVar("kubeconfig_context="+pin.Context))
		}
		// 🔴 FROM HERE THE STAGE MAY HAVE CHANGED THE CLUSTER, whatever happens next. An
		// apply interrupted, failed or abandoned may have applied part of its plan, so a
		// stop from now on can never be reported as having changed nothing.
		run.mayChange()
		if p := run.tofuProgress(); p != nil && !t.parked {
			return t.applyObserved(ctx, p, args)
		}
		return t.streaming(ctx, func() error { return t.Terraform.Apply(ctx, plainApplyOptions(args)...) })
	}
	var err error
	if saved {
		// A saved plan was made before the chart was read, so a chart download cannot fail
		// inside its apply, and repeating one over a partly applied plan is refused anyway.
		err = attempt()
	} else {
		err = retryChartDownload(ctx, attempt, func(line string) { out(ctx).printf("  %s\n", line) },
			chartDownloadSleep, time.Now, run.chartDownloadAdvice)
	}
	if err == nil {
		run.changeApplied()
	}
	return err
}

// applyObserved is Apply in OpenTofu's -json mode, read by a tofujson.Observer that
// counts the apply's resource actions for p and writes the messages' own lines to the
// console. It runs only when the presenter asked for its tools to be observed
// (installflow.Runtime.ObserveTools); otherwise Apply is what it always was.
//
// What does NOT change: the pin and its -var settings (applied by Apply above), the
// streaming switch and when it points where, the version read first, the graceful
// stop and the abandon budget, and stderr.
//
// 🔴 THE OBSERVER IS BUILT HERE, PER APPLY, AND NEVER KEPT. A second apply — the
// CloudNativePG retry — plans again, and its count is against its own plan. A runner
// that held one observer across applies would show the retry's progress against the
// failed apply's denominator.
//
// 🔴 IN -json MODE OPENTOFU'S DIAGNOSTICS ARE IN THE STREAM, NOT ON STDERR, so the
// command's error says only that it exited non-zero. The
// observer's error diagnostics are appended to it: the CNPG admission retry, and
// anything else that reads an apply error's text, sees the words it always saw.
//
// The observed command drains stdout in chunks before any line is buffered.
// terraform-exec's ApplyJSON buffers a whole line before calling its writer, so
// handing it a capped writer cannot bound memory. See observedApply.
func (t *tofuExec) applyObserved(ctx context.Context, p *stageProgress, opts []applyOption) error {
	c := out(ctx)
	p.tofu(tofujson.Progress{}) // observed, total not yet known
	// The observer's own lines pass the URL stream filter. The JSON it reads does not:
	// cutting inside a JSON string could cut an escape, and change what it parses.
	stdout, stderr := installflow.NewURLRedactingWriter(c.stdout()), installflow.NewURLRedactingWriter(c.stderr())
	o := tofujson.New(stdout, stderr, p.tofu)
	err := t.streamingTo(ctx, o, func() error { return t.observedApply(ctx, opts) })
	// After streamingTo: the switch points at io.Discard again, so no command can
	// still be writing to o.
	o.Close()
	_, _ = stdout.Flush(), stderr.Flush()
	if err != nil {
		if diags := o.Errors(); diags != "" {
			err = fmt.Errorf("%w\n%s", err, installflow.RedactURLsInText(diags))
		}
	}
	return err
}

// usesSavedPlan reports whether an apply is of a saved plan file.
func usesSavedPlan(opts []applyOption) bool {
	for _, o := range opts {
		if o.plan != "" {
			return true
		}
	}
	return false
}

// Plan pins like Apply. Its stdout stays quiet (the plan is read back from the file).
// The merged kubeconfig, if any, is removed when Plan returns, like every other command's:
// a plan that is never applied (a rehearsal, a refusal, an error) must not leave
// credentials on disk. The saved plan names that path, and the apply of it re-pins,
// which writes the file again.
func (t *tofuExec) Plan(ctx context.Context, opts ...tfexec.PlanOption) (bool, error) {
	p, err := t.pin()
	if err != nil {
		return false, err
	}
	defer p.release()
	path, kctx := pinVars(p)
	opts = append(append([]tfexec.PlanOption(nil), opts...), path, kctx)
	changed, err := t.Terraform.Plan(ctx, opts...)
	if err != nil {
		return changed, tofuCmdErr(ctx, err)
	}
	t.planned = p.identity
	return changed, nil
}

// Import pins like Apply.
func (t *tofuExec) Import(ctx context.Context, address, id string, opts ...tfexec.ImportOption) error {
	p, err := t.pin()
	if err != nil {
		return err
	}
	defer p.release()
	path, kctx := pinVars(p)
	opts = append(append([]tfexec.ImportOption(nil), opts...), path, kctx)
	// An import writes state: not the cluster, but not nothing.
	runFrom(ctx).mayChange()
	return tofuCmdErr(ctx, t.Terraform.Import(ctx, address, id, opts...))
}

// Destroy streams like every progress command, except the plan's list of output
// values: see outputsBlockFilter. Apply keeps its list, because bootstrap and upgrade
// apply with the instance's own variables, so the values it prints are the instance's.
//
// 🔴 FLUSH ONLY AFTER streamingTo RETURNS. By then it has pointed the switch back at
// io.Discard under the switch's own mutex, so even an abandoned command still holding
// the writer can no longer reach the filter, and Flush is the filter's only user.
func (t *tofuExec) Destroy(ctx context.Context, opts ...tfexec.DestroyOption) error {
	p, err := t.pin()
	if err != nil {
		return err
	}
	defer p.release()
	path, kctx := pinVars(p)
	opts = append(append([]tfexec.DestroyOption(nil), opts...), path, kctx)
	w := installflow.NewURLRedactingWriter(out(ctx).stdout())
	f := newOutputsBlockFilter(w)
	runFrom(ctx).mayChange()
	err = t.streamingTo(ctx, f, func() error { return t.Terraform.Destroy(ctx, opts...) })
	if ferr := f.Flush(); ferr != nil && err == nil {
		err = ferr
	}
	if ferr := w.Flush(); ferr != nil && err == nil {
		err = ferr
	}
	return err
}

func (t *tofuExec) StateRm(ctx context.Context, address string, opts ...tfexec.StateRmCmdOption) error {
	return t.streaming(ctx, func() error { return t.Terraform.StateRm(ctx, address, opts...) })
}
