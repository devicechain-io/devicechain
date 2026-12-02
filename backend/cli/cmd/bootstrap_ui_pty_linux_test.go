// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/internal/installflow/testkit"
	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"
)

// dcctl bootstrap local acme --ui=tui on a real pseudo-terminal: the real command, its
// real flags, presenter selection, instance screens, review, passphrase form and screens
// after the run, with fakes standing in only for the cluster work (the engine's Target
// and the pipeline's steps). The escrow plan is the engine's own: its passphrase is asked
// on the form, twice, and must reach the run exactly and never the terminal.

const bootstrapUIPTYChildEnv = "DCCTL_BOOTSTRAP_UI_PTY_CHILD"

// bootstrapUIPTYMarkerEnv names the file the child's fakes record what they saw in. They
// never record the passphrase itself, only whether it arrived.
const bootstrapUIPTYMarkerEnv = "DCCTL_BOOTSTRAP_UI_PTY_MARKER"

// bootstrapUIPTYHoldEnv, when set, names a file the child's first pipeline step waits
// for before it returns. With the cluster work faked the run takes no time, so the
// progress screen is otherwise up only between two frames: whether the renderer drew
// it at all was a race. Held, the run stays on that screen until the test has seen it.
const bootstrapUIPTYHoldEnv = "DCCTL_BOOTSTRAP_UI_PTY_HOLD"

// bootstrapUIPTYHoldLimit bounds the hold: a test that never releases it fails the run,
// it does not hang it.
const bootstrapUIPTYHoldLimit = 30 * time.Second

// TestBootstrapUIPTYChild is dcctl in the child: the bootstrap command, with fakes for the
// cluster work.
func TestBootstrapUIPTYChild(t *testing.T) {
	n := os.Getenv(bootstrapUIPTYChildEnv)
	if n == "" {
		return
	}
	var args []string
	for i := 0; ; i++ {
		a, ok := os.LookupEnv(fmt.Sprintf("%s_%d", bootstrapUIPTYChildEnv, i))
		if !ok {
			break
		}
		args = append(args, a)
	}
	marker := os.Getenv(bootstrapUIPTYMarkerEnv)
	mark := func(s string) {
		f, err := os.OpenFile(marker, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintln(f, s)
			_ = f.Close()
		}
	}
	pass := bootstrapCanaryPassphrase()
	Version = "v1.11.0"
	bootstrapRunFor = func(c *cobra.Command, a []string, observe func(*bootstrap.State, error)) (*bootstrap.BootstrapEngine, installflow.PreflightRunner, error) {
		e, pf, err := bootstrapRun(c, a, observe)
		if err != nil {
			return nil, nil, err
		}
		e.Target = func(_ context.Context, _ bootstrap.Console, plan bootstrap.EscrowPlan) (*bootstrap.State, error) {
			if plan.Passphrase == pass {
				mark("the passphrase reached the run")
			}
			mark("target " + e.Instance)
			// EscrowOutcome stands in for what the render step records once it has written
			// the artifact and opened it back; the stubbed pipeline below writes nothing.
			return &bootstrap.State{Instance: e.Instance, KubeContext: "kind-devicechain", Escrow: plan,
				EscrowOutcome: "written",
				Values:        map[string]string{"ingressHost": "devicechain.local", "scheme": "https"}}, nil
		}
		return e, pf, nil
	}
	bootstrapPipeline = func() bootstrap.Pipeline {
		var p bootstrap.Pipeline
		for _, s := range bootstrap.NewDefaultPipeline().Steps {
			p.Steps = append(p.Steps, bootstrap.Step{Name: s.Name, Run: func(context.Context, *bootstrap.State) error { return nil }})
		}
		hold := os.Getenv(bootstrapUIPTYHoldEnv)
		p.Steps[0].Run = func(ctx context.Context, _ *bootstrap.State) error {
			mark("pipeline ran")
			if hold == "" {
				return nil
			}
			for deadline := time.Now().Add(bootstrapUIPTYHoldLimit); ; time.Sleep(20 * time.Millisecond) {
				if _, err := os.Stat(hold); err == nil {
					return nil
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if time.Now().After(deadline) {
					return fmt.Errorf("the test never released the held run (%s)", hold)
				}
			}
		}
		return p
	}
	rootCmd.SetArgs(args)
	Execute() // exits with the command's own status on an error
	os.Exit(0)
}

type bootstrapPTYRun struct {
	t      *testing.T
	m      *os.File
	tty    *os.File // the terminal's own side, as the child holds it
	cmd    *exec.Cmd
	marker string
	hold   string // the file that releases a held run; empty when the run is not held
	mu     sync.Mutex
	out    bytes.Buffer
	exited chan struct{}
	err    error
}

func startBootstrapUIPTY(t *testing.T, args ...string) *bootstrapPTYRun {
	t.Helper()
	return startBootstrapUIPTYRun(t, false, args...)
}

// startBootstrapUIPTYHeld is startBootstrapUIPTY with the run held on its first pipeline
// step until release is called.
func startBootstrapUIPTYHeld(t *testing.T, args ...string) *bootstrapPTYRun {
	t.Helper()
	return startBootstrapUIPTYRun(t, true, args...)
}

func startBootstrapUIPTYRun(t *testing.T, held bool, args ...string) *bootstrapPTYRun {
	t.Helper()
	return startBootstrapUIPTYEnv(t, held, nil, args...)
}

// startBootstrapUIPTYEnv is startBootstrapUIPTYRun with env added to the child's
// environment, after its own (so a TERM given here is the child's TERM).
func startBootstrapUIPTYEnv(t *testing.T, held bool, env []string, args ...string) *bootstrapPTYRun {
	t.Helper()
	m, s := openCmdPTY(t)
	dir := t.TempDir()
	r := &bootstrapPTYRun{t: t, m: m, marker: filepath.Join(dir, "marker"), exited: make(chan struct{})}
	r.cmd = exec.Command(os.Args[0], "-test.run=^TestBootstrapUIPTYChild$", "-test.count=1")
	r.cmd.Env = []string{bootstrapUIPTYChildEnv + "=1", bootstrapUIPTYMarkerEnv + "=" + r.marker,
		"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "TERM=xterm-256color", "LANG=C.UTF-8"}
	r.cmd.Env = append(r.cmd.Env, env...)
	r.tty = s
	if held {
		r.hold = filepath.Join(dir, "release")
		r.cmd.Env = append(r.cmd.Env, bootstrapUIPTYHoldEnv+"="+r.hold)
	}
	for i, a := range args {
		r.cmd.Env = append(r.cmd.Env, fmt.Sprintf("%s_%d=%s", bootstrapUIPTYChildEnv, i, a))
	}
	if d := os.Getenv("GOCOVERDIR"); d != "" {
		r.cmd.Env = append(r.cmd.Env, "GOCOVERDIR="+d)
	}
	r.cmd.Stdin, r.cmd.Stdout, r.cmd.Stderr = s, s, s
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := r.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := m.Read(buf)
			r.mu.Lock()
			r.out.Write(buf[:n])
			r.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() { r.err = r.cmd.Wait(); close(r.exited) }()
	t.Cleanup(func() {
		_ = r.cmd.Process.Kill()
		<-r.exited
	})
	return r
}

func (r *bootstrapPTYRun) screen() string { r.mu.Lock(); defer r.mu.Unlock(); return r.out.String() }

func (r *bootstrapPTYRun) markers() string { b, _ := os.ReadFile(r.marker); return string(b) }

// release lets a held run's pipeline go on.
func (r *bootstrapPTYRun) release() {
	r.t.Helper()
	if r.hold == "" {
		r.t.Fatal("release of a run that is not held")
	}
	if err := os.WriteFile(r.hold, nil, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *bootstrapPTYRun) press(s string) {
	r.t.Helper()
	if _, err := r.m.Write([]byte(s)); err != nil {
		r.t.Fatal(err)
	}
}

// waitShows waits for the screen to have drawn s since the stream began.
func (r *bootstrapPTYRun) waitShows(what, s string) {
	r.t.Helper()
	r.waitUntil(what, func() bool { return strings.Contains(stripCSI(r.screen()), s) })
}

func (r *bootstrapPTYRun) waitUntil(what string, ok func() bool) {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		select {
		case <-r.exited:
			if !ok() {
				r.t.Fatalf("dcctl exited (%v) while waiting for %s; terminal:\n%q", r.err, what, r.screen())
			}
		default:
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("waited for %s; terminal:\n%q", what, r.screen())
		}
	}
}

func (r *bootstrapPTYRun) exitCode() int {
	r.t.Helper()
	select {
	case <-r.exited:
	case <-time.After(30 * time.Second):
		r.t.Fatalf("dcctl did not exit; terminal:\n%q", r.screen())
	}
	var ee *exec.ExitError
	switch {
	case r.err == nil:
		return 0
	case errors.As(r.err, &ee):
		return ee.ExitCode()
	}
	r.t.Fatal(r.err)
	return -1
}

// stripCSI drops the terminal's control sequences, so text split by cursor moves and
// colours can be looked for whole.
func stripCSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// passphraseFormWords are the escrow passphrase form's first words.
const passphraseFormWords = "Choose the passphrase that protects the root-key escrow"

// settle waits out a review's quiet period: keys typed sooner are dropped by design.
func settle() { time.Sleep(900 * time.Millisecond) }

// 🔴 THE WHOLE INSTANCE JOURNEY UNDER dcctl bootstrap --ui=tui, ON A REAL TERMINAL. The
// review's approval, given only once it has settled, is what starts the run; a key typed
// the moment it appears approves nothing. The passphrase is asked on the form during the
// run, twice, reaches the run exactly, and never appears on the terminal. Exit 0, with the
// terminal handed back.
func TestBootstrapUIPTYTheInstanceJourney(t *testing.T) {
	r := startBootstrapUIPTYHeld(t, "bootstrap", "local", "acme", "--ui=tui", "--skip-preflight")
	r.waitShows("the instance screen", "Choose the instance to create")
	if !strings.Contains(stripCSI(r.screen()), "(from the command line)") {
		t.Fatalf("the instance screen is not seeded with the command line's name:\n%q", r.screen())
	}
	r.press(strings.Repeat("\t", 7) + "\r") // name .. Continue
	r.waitShows("the escrow screen", "Root-key escrow")
	r.press(strings.Repeat("\t", 4) + "\r") // write .. Continue
	r.waitShows("the instance review", "Approve and create the instance")
	// Typed the moment the review appears: Tab to Approve, Enter. Neither may act.
	r.press("\t\r")
	time.Sleep(300 * time.Millisecond)
	// The run's first question is the passphrase: had the keys approved the review, the
	// form would be up by now.
	if m := r.markers(); m != "" || strings.Contains(stripCSI(r.screen()), passphraseFormWords) {
		t.Fatalf("a key typed before the review settled started the run: %q; terminal: %q", m, r.screen())
	}
	settle()
	r.press("\t\r") // Back -> Approve: it asks once more
	r.waitShows("the question", "Create this instance now?")
	settle()
	r.press("y")
	r.waitShows("the passphrase form", passphraseFormWords)
	pass := bootstrapCanaryPassphrase()
	r.press(pass)
	time.Sleep(300 * time.Millisecond) // drawn, if the form ever drew what was typed
	r.press("\r")
	r.waitShows("the confirmation", "Type the same passphrase again.")
	r.press(pass)
	time.Sleep(300 * time.Millisecond)
	r.press("\r")
	// The run is held on its first pipeline step: the progress screen is what is up, and
	// it names the bootstrap, not an install.
	r.waitUntil("the held pipeline", func() bool { return strings.Contains(r.markers(), "pipeline ran") })
	r.waitShows("the progress screen", "Creating the instance")
	r.release()
	r.waitShows("the escrow receipt", "Root-key escrow written and checked")
	r.press("\r")
	r.waitShows("the instance success", "Instance acme is ready.")
	r.press("\r")
	if code := r.exitCode(); code != 0 {
		t.Fatalf("exit %d; terminal:\n%q", code, r.screen())
	}
	if m := r.markers(); m != "the passphrase reached the run\ntarget acme\npipeline ran\n" {
		t.Fatalf("the run saw %q", m)
	}
	out := r.screen()
	testkit.AssertNoCanary(t, "the terminal", []byte(out))
	end := strings.LastIndex(out, "dcctl bootstrap: succeeded")
	if end < 0 {
		t.Fatalf("no exit summary:\n%q", out)
	}
	if before := out[:end]; strings.LastIndex(before, "\x1b[?1049l") < strings.LastIndex(before, "\x1b[?1049h") {
		t.Errorf("the alternate screen was not left before the exit summary:\n%q", out)
	}
}

// Exit on the instance review starts nothing and changes nothing: the bootstrap's exit
// status for a run that did not happen is 1, as for any bootstrap that did not finish.
func TestBootstrapUIPTYExitOnTheReviewStartsNothing(t *testing.T) {
	r := startBootstrapUIPTY(t, "bootstrap", "local", "acme", "--ui=tui", "--skip-preflight", "--no-escrow")
	r.waitShows("the instance screen", "Choose the instance to create")
	r.press(strings.Repeat("\t", 7) + "\r")
	r.waitShows("the escrow screen", "Root-key escrow")
	r.press(strings.Repeat("\t", 3) + "\r") // none .. Continue
	r.waitShows("the instance review", "Approve and create the instance")
	settle()
	r.press("\t\t\r") // Back -> Approve -> Exit
	if code := r.exitCode(); code != 1 {
		t.Fatalf("exit %d; terminal:\n%q", code, r.screen())
	}
	if m := r.markers(); m != "" {
		t.Fatalf("the run started: %q", m)
	}
	if !strings.Contains(r.screen(), "the instance was not created") {
		t.Fatalf("leaving did not say nothing was created:\n%q", r.screen())
	}
}

// --ui=tui --yes is the progress-only screen for the command line's own run: no choices,
// no review, the passphrase still asked on the form and never drawn.
func TestBootstrapUIPTYProgressOnly(t *testing.T) {
	r := startBootstrapUIPTY(t, "bootstrap", "local", "acme", "--ui=tui", "--yes", "--skip-preflight")
	r.waitShows("the passphrase form", passphraseFormWords)
	if strings.Contains(stripCSI(r.screen()), "Choose the instance to create") {
		t.Fatal("a progress-only run showed the instance choices")
	}
	pass := bootstrapCanaryPassphrase()
	r.press(pass + "\r")
	r.waitShows("the confirmation", "Type the same passphrase again.")
	r.press(pass + "\r")
	if code := r.exitCode(); code != 0 {
		t.Fatalf("exit %d; terminal:\n%q", code, r.screen())
	}
	if m := r.markers(); m != "the passphrase reached the run\ntarget acme\npipeline ran\n" {
		t.Fatalf("the run saw %q", m)
	}
	testkit.AssertNoCanary(t, "the terminal", []byte(r.screen()))
	if !strings.Contains(r.screen(), "dcctl bootstrap: succeeded") {
		t.Fatalf("no exit summary:\n%q", r.screen())
	}
}

// 🔴 dcctl bootstrap WITHOUT --ui, ON A REAL TERMINAL, IS THE PLAIN OUTPUT PLUS ONE HINT
// LINE: no instance screen opens, the run goes ahead as it always has, and the person is
// told about --ui=auto.
func TestBootstrapPTYWithoutUIStaysPlainAndSuggestsTheTerminalUI(t *testing.T) {
	r := startBootstrapUIPTYHeld(t, "bootstrap", "local", "acme", "--skip-preflight", "--no-escrow")
	r.waitUntil("the run to start", func() bool { return strings.Contains(r.markers(), "pipeline ran") })
	r.release()
	if code := r.exitCode(); code != 0 {
		t.Fatalf("exit %d; terminal:\n%q", code, r.screen())
	}
	got := r.screen()
	if strings.Contains(got, "Choose the instance to create") {
		t.Fatalf("the default opened the terminal UI:\n%q", got)
	}
	if !strings.Contains(got, terminalUIHint) {
		t.Fatalf("no hint on an interactive default run:\n%q", got)
	}
}

// 🔴 AN UNATTENDED BOOTSTRAP WITHOUT --ui, AND --ui=plain, NEVER TOUCH A REAL TERMINAL.
// Every stream here IS an interactive terminal, so only the run's own flags or its
// environment make it unattended: it must print as dcctl always has, write no terminal
// query or mode sequence, and leave the line discipline alone from start to end.
func TestBootstrapPTYUnattendedRunsWithoutUIStayPlain(t *testing.T) {
	for _, c := range []struct {
		name string
		env  []string
		args []string
		ran  bool
	}{
		{name: "yes", args: []string{"--yes"}, ran: true},
		{name: "dry-run", args: []string{"--dry-run"}, ran: true},
		{name: "CI", env: []string{"CI=true"}, ran: true},
		{name: "TERM-dumb", env: []string{"TERM=dumb"}, ran: true},
		{name: "TERM-empty", env: []string{"TERM="}, ran: true},
		{name: "ui-plain", args: []string{"--ui=plain"}, ran: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			args := append([]string{"bootstrap", "local", "acme", "--skip-preflight", "--no-escrow"}, c.args...)
			// The run is held on its first step when it has one, so that the terminal is
			// watched while dcctl is certainly past its presenter choice.
			r := startBootstrapUIPTYEnv(t, c.ran, c.env, args...)
			fd := int(r.tty.Fd())
			before, err := unix.IoctlGetTermios(fd, unix.TCGETS)
			if err != nil {
				t.Fatal(err)
			}
			changed := make(chan string, 1)
			stop, watched := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(watched)
				for {
					select {
					case <-stop:
						return
					default:
					}
					if now, err := unix.IoctlGetTermios(fd, unix.TCGETS); err == nil && now.Lflag != before.Lflag {
						select {
						case changed <- fmt.Sprintf("lflag %#x -> %#x", before.Lflag, now.Lflag):
						default:
						}
					}
					time.Sleep(time.Millisecond)
				}
			}()
			if c.ran {
				r.waitUntil("the run to start", func() bool { return strings.Contains(r.markers(), "pipeline ran") })
				r.release()
			}
			code := r.exitCode()
			close(stop)
			<-watched
			time.Sleep(50 * time.Millisecond)
			got := r.screen()
			if code != 0 {
				t.Fatalf("exit %d; terminal:\n%q", code, got)
			}
			if c.ran != strings.Contains(r.markers(), "pipeline ran") {
				t.Errorf("the run started: %t, want %t (%q)", !c.ran, c.ran, r.markers())
			}
			if strings.Contains(got, "--ui=auto") {
				t.Errorf("an unattended run printed the terminal UI hint:\n%q", got)
			}
			for _, q := range []string{"\x1b]", "\x1b[6n", "\x1b[?", "Choose the instance to create"} {
				if strings.Contains(got, q) {
					t.Errorf("an unattended bootstrap wrote %q to the terminal:\n%q", q, got)
				}
			}
			select {
			case ch := <-changed:
				t.Errorf("an unattended bootstrap changed the terminal's modes while it ran: %s", ch)
			default:
			}
		})
	}
}
