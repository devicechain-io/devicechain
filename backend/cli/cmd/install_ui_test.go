// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/devicechain-io/dcctl/internal/installjson"
	"github.com/devicechain-io/dcctl/internal/installplain"
	"github.com/devicechain-io/dcctl/internal/installtui"
	"github.com/devicechain-io/dcctl/internal/installtui/terminal"
	"github.com/spf13/cobra"
)

// installUIPairs are characterised runs repeated with a --ui flag. The child's streams are
// pipes, as they are under CI, a script or a redirect, so every one of them must take the
// plain path with the same stdout, exit status and engine options. An explicit TUI
// request adds one line to stderr once presenter selection is reached.
var installUIPairs = []struct {
	base   string
	ui     []string
	reason string
}{
	{base: "kind-prompt-piped-y", ui: []string{"--ui=tui"}, reason: stdinFallbackReason},
	{base: "kind-prompt-piped-n", ui: []string{"--ui", "tui", "--no-splash"}, reason: stdinFallbackReason},
	{base: "kind-prompt-no-stdin", ui: []string{"--ui=auto"}},
	{base: "kind-prompt-assume-yes", ui: []string{"--ui=tui"}, reason: stdinFallbackReason},
	{base: "dry-run", ui: []string{"--ui=tui"}, reason: dryRunFallbackReason},
	{base: "engine-error", ui: []string{"--ui=tui"}, reason: stdinFallbackReason},
	{base: "preflight-fail-undersized-docker", ui: []string{"--ui=tui"}, reason: stdinFallbackReason},
	{base: "plan-dev", ui: []string{"--ui=auto"}},
	{base: "plan-compact-ha", ui: []string{"--ui=plain"}},
	{base: "json-engine-exit-status", ui: []string{"--ui=auto"}},
	{base: "json-stdin-unreadable", ui: []string{"--ui=plain"}},
}

const (
	stdinFallbackReason  = "stdin is not a terminal"
	dryRunFallbackReason = "--dry-run uses plain output"
)

// installUIScenarios derives one scenario per pair from its base.
func installUIScenarios() []installScenario {
	var out []installScenario
	for _, p := range installUIPairs {
		for _, sc := range installScenarios {
			if sc.name == p.base {
				sc.name = "ui-" + p.base
				sc.args = append(append([]string(nil), sc.args...), p.ui...)
				out = append(out, sc)
			}
		}
	}
	return out
}

func TestInstallUIOffATerminal(t *testing.T) {
	derived := installUIScenarios()
	if len(derived) != len(installUIPairs) {
		t.Fatalf("%d of %d --ui pairs found their base scenario", len(derived), len(installUIPairs))
	}
	for i, sc := range derived {
		pair := installUIPairs[i]
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			var base installScenario
			for _, b := range installScenarios {
				if b.name == pair.base {
					base = b
				}
			}
			assertPlainUIFallback(t, sc, base, pair.reason)
		})
	}
}

func fallbackNotice(reason string) string {
	if reason == "" {
		return ""
	}
	return "dcctl: the terminal UI is unavailable (" + reason + "); continuing with plain output\n"
}

func assertPlainUIFallback(t *testing.T, sc, base installScenario, reason string) {
	t.Helper()
	got, want := runInstallChildRaw(t, sc), runInstallChildRaw(t, base)
	if got.exit != want.exit || got.engine != want.engine || !bytes.Equal(got.stdout, want.stdout) {
		t.Errorf("plain run changed: exit %d vs %d, stdout %q vs %q, engine %q vs %q",
			got.exit, want.exit, got.stdout, want.stdout, got.engine, want.engine)
	}
	if expected := fallbackNotice(reason) + string(want.stderr); string(got.stderr) != expected {
		t.Errorf("stderr = %q, want %q", got.stderr, expected)
	}
	if bytes.Contains(got.stdout, []byte("\x1b[?")) || bytes.Contains(got.stderr, []byte("\x1b[?")) {
		t.Fatal("a run off a terminal wrote a terminal mode sequence")
	}
}

var jsonTUIRefusalScenario = installScenario{
	name: "json-refuse-tui",
	args: []string{"install", "local", "--output=json", "--ui=tui"},
}

func TestInstallJSONRefusesExplicitTUIWithoutFallbackNotice(t *testing.T) {
	r := runInstallChildRaw(t, jsonTUIRefusalScenario)
	const want = "Error: --output json cannot be combined with --ui tui: the event stream is for a program " +
		"reading stdout, the terminal UI for a person at the terminal. Choose one\n"
	if r.exit != 1 || len(r.stdout) != 0 || string(r.stderr) != want || r.engine != "not called\n" {
		t.Fatalf("JSON/TUI refusal: exit %d, stdout %q, stderr %q, engine %q", r.exit, r.stdout, r.stderr, r.engine)
	}
}

func TestTerminalUIFallbackReasons(t *testing.T) {
	saveUI, saveDev, saveProbe, saveStderr := installUI, installDev, probeInstallTerminal, os.Stderr
	t.Cleanup(func() {
		installUI, installDev, probeInstallTerminal, os.Stderr = saveUI, saveDev, saveProbe, saveStderr
	})
	installDev = false
	for _, tc := range unattendedRuns {
		if tc.fallbackReason == "" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []struct{ name, value string }{
				{"tui", "tui"}, {"auto", "auto"}, {"default", installCmd.Flags().Lookup("ui").DefValue}, {"plain", "plain"},
			} {
				t.Run(mode.name, func(t *testing.T) {
					out, err := os.CreateTemp(t.TempDir(), "stderr")
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						os.Stderr = saveStderr
						out.Close()
					})
					os.Stderr, installUI = out, mode.value
					asked := 0
					probeInstallTerminal = probeOf(tc.terminal, &asked)
					p, err := installPresenterFor(bootstrap.InstallOptions{Options: bootstrap.Options{DryRun: tc.dryRun}}, nil)
					if err != nil {
						t.Fatal(err)
					}
					if _, plain := p.(installplain.Presenter); !plain {
						t.Fatalf("presenter = %T, want plain", p)
					}
					got, err := os.ReadFile(out.Name())
					if err != nil {
						t.Fatal(err)
					}
					var want string
					if mode.name == "tui" {
						want = fallbackNotice(tc.fallbackReason)
					}
					if string(got) != want {
						t.Errorf("stderr = %q, want %q", got, want)
					}
				})
			}
		})
	}
}

// fakeTUI stands in for the terminal UI, recording what it was built with.
type fakeTUI struct {
	installPresenter
	caps terminal.Capabilities
}

// TestInstallPresenterForWiresTheSelection checks the caller, not just the table: the
// flags the command parsed reach the selection, and an eligible terminal gets the UI.
func TestInstallPresenterForWiresTheSelection(t *testing.T) {
	saveUI, saveSplash, saveDev, saveProbe, saveNew := installUI, installNoSplash, installDev, probeInstallTerminal, newInstallTUI
	t.Cleanup(func() {
		installUI, installNoSplash, installDev, probeInstallTerminal, newInstallTUI = saveUI, saveSplash, saveDev, saveProbe, saveNew
	})
	probeInstallTerminal = eligibleTerminal
	newInstallTUI = func(c terminal.Capabilities, _ *installtui.Wizard) installPresenter { return fakeTUI{caps: c} }

	for _, c := range []struct {
		ui                         string
		noSplash, dev, yes, dryRun bool
		tui, progressOnly, splash  bool
	}{
		{ui: "plain"},
		{ui: "tui", tui: true, splash: true},
		{ui: "tui", noSplash: true, tui: true},
		{ui: "tui", yes: true, tui: true, progressOnly: true},
		{ui: "tui", dev: true, yes: true, tui: true, progressOnly: true},
		{ui: "tui", dryRun: true},
		{ui: "auto", tui: true, splash: true},
		{ui: "auto", dev: true, yes: true},
	} {
		installUI, installNoSplash, installDev = c.ui, c.noSplash, c.dev
		p, err := installPresenterFor(bootstrap.InstallOptions{Options: bootstrap.Options{AssumeYes: c.yes, DryRun: c.dryRun}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		f, isTUI := p.(fakeTUI)
		if isTUI != c.tui || f.caps.ProgressOnly != c.progressOnly || (f.caps.Splash != terminal.NoArt) != c.splash {
			t.Errorf("%+v: got %T %+v", c, p, f.caps)
		}
		if !c.tui {
			if _, plain := p.(installplain.Presenter); !plain {
				t.Errorf("%+v: got %T, want the plain presenter", c, p)
			}
		}
	}
	installUI = "fancy"
	if _, err := installPresenterFor(bootstrap.InstallOptions{}, nil); err == nil {
		t.Fatal("an unknown --ui reached a presenter")
	}
}

// The terminal UI the command builds owns the process's streams while its screen is up.
func TestTheCommandsTerminalUIOwnsTheProcessStreams(t *testing.T) {
	wiz := &installtui.Wizard{}
	p, ok := newInstallTUI(terminal.Capabilities{TUI: true}, wiz).(installtui.Presenter)
	if !ok {
		t.Fatalf("newInstallTUI built %T", p)
	}
	if !p.OwnProcessStreams || p.Stdin != os.Stdin || p.Stdout != os.Stdout || p.Stderr != os.Stderr || p.Wizard != wiz {
		t.Fatalf("the command's terminal UI: %+v", p)
	}
}

func TestParseInstallUI(t *testing.T) {
	for _, v := range []string{"plain", "tui", "auto"} {
		if ui, err := parseInstallUI(v); err != nil || string(ui) != v {
			t.Errorf("parseInstallUI(%q) = %q, %v", v, ui, err)
		}
	}
	for _, v := range []string{"", "TUI", "fancy", "plain "} {
		if _, err := parseInstallUI(v); err == nil {
			t.Errorf("parseInstallUI(%q) accepted", v)
		}
	}
}

// eligibleTerminal is an interactive truecolor terminal at 120x40.
func eligibleTerminal() terminal.Inputs {
	return terminal.Inputs{
		InputTTY: true, OutputTTY: true, ErrorTTY: true, GOOS: "linux",
		Env:   map[string]string{"TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
		Width: 120, Height: 40, SizeKnown: true, Profile: colorprofile.TrueColor,
	}
}

// unattendedRuns are the ways a run WITHOUT --ui is not a person at an interactive
// terminal. Each one must take the plain path: the default (auto) may open the terminal
// UI for nobody else. probes says whether the terminal is looked at on the way: a run its
// own flags already settle (--yes, --dev, --dry-run) never is.
var unattendedRuns = []struct {
	name             string
	yes, dev, dryRun bool
	terminal         func(*terminal.Inputs)
	probes           bool
	fallbackReason   string
}{
	{name: "--yes", yes: true},
	{name: "--dev", dev: true, yes: true},
	{name: "--dry-run", dryRun: true, fallbackReason: dryRunFallbackReason},
	{name: "stdin redirected", terminal: func(in *terminal.Inputs) { in.InputTTY = false }, probes: true, fallbackReason: stdinFallbackReason},
	{name: "stdout redirected", terminal: func(in *terminal.Inputs) { in.OutputTTY = false }, probes: true, fallbackReason: "stdout is not a terminal"},
	{name: "stderr redirected", terminal: func(in *terminal.Inputs) { in.ErrorTTY = false }, probes: true, fallbackReason: "stderr is not a terminal"},
	{name: "no stream a terminal", terminal: func(in *terminal.Inputs) {
		in.InputTTY, in.OutputTTY, in.ErrorTTY = false, false, false
	}, probes: true, fallbackReason: stdinFallbackReason},
	{name: "CI set", terminal: func(in *terminal.Inputs) { in.Env["CI"] = "true" }, probes: true, fallbackReason: "the CI environment variable is set"},
	{name: "CI set to false", terminal: func(in *terminal.Inputs) { in.Env["CI"] = "false" }, probes: true, fallbackReason: "the CI environment variable is set"},
	{name: "TERM=dumb", terminal: func(in *terminal.Inputs) { in.Env["TERM"] = "dumb" }, probes: true, fallbackReason: "TERM is set to dumb"},
	{name: "TERM unset", terminal: func(in *terminal.Inputs) { delete(in.Env, "TERM") }, probes: true, fallbackReason: "TERM is empty or unset"},
	{name: "legacy Windows console", terminal: func(in *terminal.Inputs) { in.GOOS = "windows" }, probes: true, fallbackReason: "the Windows console cannot use virtual terminal sequences"},
	{name: "Windows console with TERM=dumb", terminal: func(in *terminal.Inputs) {
		in.GOOS, in.WindowsVT, in.WindowsUnicode = "windows", true, true
		in.Env["TERM"] = "dumb"
	}, probes: true, fallbackReason: "TERM is set to dumb"},
}

// attendedRuns are interactive terminals the default opens the terminal UI on. NO_COLOR
// and SSH are a person's terminal still: they change how the screens are drawn, never
// whether there are screens.
var attendedRuns = []struct {
	name     string
	terminal func(*terminal.Inputs)
}{
	{name: "a local terminal", terminal: func(*terminal.Inputs) {}},
	{name: "NO_COLOR set", terminal: func(in *terminal.Inputs) { in.Env["NO_COLOR"] = "1" }},
	{name: "over SSH", terminal: func(in *terminal.Inputs) { in.Env["SSH_TTY"] = "/dev/pts/1" }},
	{name: "a modern Windows console", terminal: func(in *terminal.Inputs) {
		in.GOOS, in.WindowsVT, in.WindowsUnicode = "windows", true, true
		delete(in.Env, "TERM")
	}},
}

func unattendedRunsTerminals() []func(*terminal.Inputs) {
	var out []func(*terminal.Inputs)
	for _, c := range unattendedRuns {
		out = append(out, c.terminal)
	}
	return out
}

func attendedRunsTerminals() []func(*terminal.Inputs) {
	var out []func(*terminal.Inputs)
	for _, c := range attendedRuns {
		out = append(out, c.terminal)
	}
	return out
}

// probeOf is a terminal probe that returns an eligible terminal changed by mut, and
// counts how often it was asked.
func probeOf(mut func(*terminal.Inputs), asked *int) func() terminal.Inputs {
	return func() terminal.Inputs {
		*asked++
		in := eligibleTerminal()
		if mut != nil {
			mut(&in)
		}
		return in
	}
}

// 🔴 --ui DEFAULTS TO plain, ON install AND ON bootstrap (v1.11): the flag's own default.
// The default flips to auto in v2.0 and not before.
func TestUIDefaultsToPlain(t *testing.T) {
	if defaultInstallUI != terminal.Plain {
		t.Fatalf("defaultInstallUI is %q, want plain", defaultInstallUI)
	}
	for _, c := range []*cobra.Command{installCmd, bootstrapCmd} {
		f := c.Flags().Lookup("ui")
		if f == nil || f.DefValue != string(terminal.Plain) {
			t.Errorf("dcctl %s: --ui defaults to %v, want plain", c.Name(), f)
		}
	}
}

// 🔴 WITHOUT --ui, install IS PLAIN ON EVERY TERMINAL and never even looks at it.
func TestInstallWithoutUIIsPlainEverywhere(t *testing.T) {
	saveUI, saveSplash, saveDev, saveProbe, saveNew := installUI, installNoSplash, installDev, probeInstallTerminal, newInstallTUI
	t.Cleanup(func() {
		installUI, installNoSplash, installDev, probeInstallTerminal, newInstallTUI = saveUI, saveSplash, saveDev, saveProbe, saveNew
	})
	newInstallTUI = func(c terminal.Capabilities, _ *installtui.Wizard) installPresenter { return fakeTUI{caps: c} }
	installUI, installNoSplash = installCmd.Flags().Lookup("ui").DefValue, false
	for _, mut := range append(unattendedRunsTerminals(), attendedRunsTerminals()...) {
		asked := 0
		probeInstallTerminal, installDev = probeOf(mut, &asked), false
		p, err := installPresenterFor(bootstrap.InstallOptions{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, plain := p.(installplain.Presenter); !plain || asked != 0 {
			t.Errorf("an install without --ui got %T after %d probe(s), want the plain presenter, unprobed", p, asked)
		}
	}
}

// 🔴 --ui=auto STILL RESOLVES TO PLAIN ON EVERY UNATTENDED PATH, and to the terminal UI
// only for a person at an interactive terminal.
func TestExplicitAutoIsTheTerminalUIOnlyOnAnInteractiveTerminal(t *testing.T) {
	saveUI, saveSplash, saveDev, saveProbe, saveNew := installUI, installNoSplash, installDev, probeInstallTerminal, newInstallTUI
	t.Cleanup(func() {
		installUI, installNoSplash, installDev, probeInstallTerminal, newInstallTUI = saveUI, saveSplash, saveDev, saveProbe, saveNew
	})
	newInstallTUI = func(c terminal.Capabilities, _ *installtui.Wizard) installPresenter { return fakeTUI{caps: c} }
	installUI, installNoSplash = "auto", false

	for _, c := range unattendedRuns {
		asked := 0
		probeInstallTerminal, installDev = probeOf(c.terminal, &asked), c.dev
		p, err := installPresenterFor(bootstrap.InstallOptions{Options: bootstrap.Options{AssumeYes: c.yes, DryRun: c.dryRun}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, plain := p.(installplain.Presenter); !plain {
			t.Errorf("%s: an unattended install with --ui=auto got %T, want the plain presenter", c.name, p)
		}
		if (asked > 0) != c.probes {
			t.Errorf("%s: the terminal was probed %d time(s), want probed %t", c.name, asked, c.probes)
		}
	}
	for _, c := range attendedRuns {
		asked := 0
		probeInstallTerminal, installDev = probeOf(c.terminal, &asked), false
		p, err := installPresenterFor(bootstrap.InstallOptions{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		f, isTUI := p.(fakeTUI)
		if !isTUI || !f.caps.TUI || f.caps.ProgressOnly {
			t.Errorf("%s: --ui=auto at an interactive terminal got %T %+v, want the full terminal UI", c.name, p, f.caps)
		}
	}
}

// 🔴 THE HINT IS PRINTED ONLY ON AN INTERACTIVE RUN THAT TOOK THE DEFAULT --ui, and on
// stderr: never with --ui given (any value), --yes, --dev, --dry-run, --output json, a
// redirected stream, CI, or TERM empty or dumb.
func TestSuggestTerminalUI(t *testing.T) {
	saveOut, saveStream, saveRestore := terminalUIHintOut, activeInstallStream, restoreProbedConsole
	t.Cleanup(func() {
		terminalUIHintOut, activeInstallStream, restoreProbedConsole = saveOut, saveStream, saveRestore
	})
	restoreProbedConsole = func() {}
	run := func(given bool, r installUIRequest, mut func(*terminal.Inputs)) (string, int) {
		var buf bytes.Buffer
		terminalUIHintOut = &buf
		asked := 0
		suggestTerminalUI(given, r, probeOf(mut, &asked))
		return buf.String(), asked
	}
	for _, c := range attendedRuns {
		if got, _ := run(false, installUIRequest{}, c.terminal); got != terminalUIHint+"\n" {
			t.Errorf("%s: interactive default run printed %q, want the hint", c.name, got)
		}
	}
	for _, c := range unattendedRuns {
		got, _ := run(false, installUIRequest{Yes: c.yes, Dev: c.dev, DryRun: c.dryRun}, c.terminal)
		if got != "" {
			t.Errorf("%s: an unattended run printed %q", c.name, got)
		}
	}
	if got, asked := run(true, installUIRequest{}, nil); got != "" || asked != 0 {
		t.Errorf("--ui given (plain, tui or auto alike): printed %q after %d probe(s)", got, asked)
	}
	activeInstallStream = &installStream{}
	if got, asked := run(false, installUIRequest{}, nil); got != "" || asked != 0 {
		t.Errorf("--output json: printed %q after %d probe(s)", got, asked)
	}
}

// 🔴 --ui=plain IS PLAIN ON AN INTERACTIVE TERMINAL TOO, AND NEVER LOOKS AT IT: the
// permanent way back to the output dcctl has always printed.
func TestUIPlainNeverProbesOrOpensTheTerminalUI(t *testing.T) {
	saveUI, saveDev, saveProbe, saveNew := installUI, installDev, probeInstallTerminal, newInstallTUI
	t.Cleanup(func() {
		installUI, installDev, probeInstallTerminal, newInstallTUI = saveUI, saveDev, saveProbe, saveNew
	})
	newInstallTUI = func(c terminal.Capabilities, _ *installtui.Wizard) installPresenter { return fakeTUI{caps: c} }
	asked := 0
	installUI, installDev, probeInstallTerminal = "plain", false, probeOf(nil, &asked)
	for _, opts := range []bootstrap.Options{{}, {AssumeYes: true}, {DryRun: true}} {
		p, err := installPresenterFor(bootstrap.InstallOptions{Options: opts}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, plain := p.(installplain.Presenter); !plain || asked != 0 {
			t.Errorf("--ui=plain %+v: got %T after %d probe(s)", opts, p, asked)
		}
	}
}

// 🔴 --output json IS A PROGRAM'S RUN WHATEVER THE TERMINAL: the stream's presenter runs
// it, and the default --ui is never consulted, on an interactive terminal either.
func TestInstallJSONWithoutUINeverReachesTheTerminalUI(t *testing.T) {
	saveUI, saveProbe, saveNew, saveStream := installUI, probeInstallTerminal, newInstallTUI, activeInstallStream
	t.Cleanup(func() {
		installUI, probeInstallTerminal, newInstallTUI, activeInstallStream = saveUI, saveProbe, saveNew, saveStream
	})
	asked, built := 0, 0
	installUI, probeInstallTerminal = installCmd.Flags().Lookup("ui").DefValue, probeOf(nil, &asked)
	newInstallTUI = func(c terminal.Capabilities, _ *installtui.Wizard) installPresenter { built++; return fakeTUI{caps: c} }
	out, err := os.Create(filepath.Join(t.TempDir(), "stream"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	s := &installStream{presenter: installjson.Presenter{Stdout: out}}
	activeInstallStream = s
	// An engine with no provider is refused as its run starts: far enough to show which
	// presenter was handed it.
	if err := runInstallEngine(context.Background(), &bootstrap.InstallEngine{}, nil, nil); err == nil {
		t.Fatal("an engine with no provider ran")
	}
	if !s.ran || asked != 0 || built != 0 {
		t.Fatalf("--output json: stream ran %t, terminal probed %d time(s), terminal UI built %d time(s)", s.ran, asked, built)
	}
}

func TestSelectInstallPresenter(t *testing.T) {
	changed := func(mut func(*terminal.Inputs)) func() terminal.Inputs {
		return func() terminal.Inputs { in := eligibleTerminal(); mut(&in); return in }
	}
	cases := []struct {
		name         string
		req          installUIRequest
		probe        func() terminal.Inputs
		tui          bool
		progressOnly bool
		splash       bool
	}{
		{name: "plain on a terminal", req: installUIRequest{UI: terminal.Plain}, probe: eligibleTerminal},
		{name: "tui on a terminal", req: installUIRequest{UI: terminal.TUI}, probe: eligibleTerminal, tui: true, splash: true},
		{name: "tui --no-splash", req: installUIRequest{UI: terminal.TUI, NoSplash: true}, probe: eligibleTerminal, tui: true},
		{name: "auto on a terminal", req: installUIRequest{UI: terminal.Auto}, probe: eligibleTerminal, tui: true, splash: true},
		{name: "tui --yes is progress-only", req: installUIRequest{UI: terminal.TUI, Yes: true}, probe: eligibleTerminal, tui: true, progressOnly: true},
		{name: "tui --dev is progress-only", req: installUIRequest{UI: terminal.TUI, Dev: true, Yes: true}, probe: eligibleTerminal, tui: true, progressOnly: true},
		{name: "auto --yes stays plain", req: installUIRequest{UI: terminal.Auto, Yes: true}, probe: eligibleTerminal},
		{name: "auto --dev stays plain", req: installUIRequest{UI: terminal.Auto, Dev: true}, probe: eligibleTerminal},
		{name: "tui --dry-run", req: installUIRequest{UI: terminal.TUI, DryRun: true}, probe: eligibleTerminal},
		{name: "tui stdin redirected", req: installUIRequest{UI: terminal.TUI}, probe: changed(func(in *terminal.Inputs) { in.InputTTY = false })},
		{name: "tui stdout redirected", req: installUIRequest{UI: terminal.TUI}, probe: changed(func(in *terminal.Inputs) { in.OutputTTY = false })},
		{name: "tui stderr redirected", req: installUIRequest{UI: terminal.TUI}, probe: changed(func(in *terminal.Inputs) { in.ErrorTTY = false })},
		{name: "tui in CI", req: installUIRequest{UI: terminal.TUI}, probe: changed(func(in *terminal.Inputs) { in.Env["CI"] = "true" })},
		{name: "tui TERM=dumb", req: installUIRequest{UI: terminal.TUI}, probe: changed(func(in *terminal.Inputs) { in.Env["TERM"] = "dumb" })},
		{name: "tui legacy Windows console", req: installUIRequest{UI: terminal.TUI}, probe: changed(func(in *terminal.Inputs) { in.GOOS = "windows" })},
		{name: "tui modern Windows console", req: installUIRequest{UI: terminal.TUI}, probe: changed(func(in *terminal.Inputs) {
			in.GOOS, in.WindowsVT, in.WindowsUnicode = "windows", true, true
		}), tui: true, splash: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			probed := false
			caps, tui := selectInstallPresenter(c.req, func() terminal.Inputs { probed = true; return c.probe() })
			if tui != c.tui || caps.ProgressOnly != c.progressOnly || (caps.Splash != terminal.NoArt) != c.splash {
				t.Fatalf("tui=%v progressOnly=%v splash=%v, want %v %v %v",
					tui, caps.ProgressOnly, caps.Splash, c.tui, c.progressOnly, c.splash)
			}
			if c.req.UI == terminal.Plain && probed {
				t.Fatal("--ui=plain probed the terminal")
			}
		})
	}
}
