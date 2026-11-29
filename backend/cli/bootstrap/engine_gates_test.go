// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/internal/installflow/testkit"
)

// runBootstrapWithPreflight is runEngineRaw with a preflight runner in the runtime, and
// a responder that answers nothing: a run that asks a person anything fails the test.
func runBootstrapWithPreflight(t *testing.T, e *BootstrapEngine, pf installflow.PreflightRunner) *bootstrapRawRun {
	t.Helper()
	r := &bootstrapRawRun{raw: &rawReporter{}, replies: testkit.NewScriptedResponder()}
	rt := installflow.Runtime{
		Events: r.raw, Prompts: installflow.NewBroker(r.raw, r.replies, false), Preflight: pf,
		Clock: installflow.SystemClock{}, Console: installflow.Console{Stdout: &r.con, Stderr: &r.con},
	}
	r.sum, r.err = e.Run(context.Background(), installflow.Request{Operation: installflow.OperationBootstrap}, rt)
	return r
}

// failedSteps is every stage the run reported failed, in order.
func (r *rawReporter) failedSteps() []installflow.StepID {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []installflow.StepID
	for _, ev := range r.events {
		if _, ok := ev.Payload.(installflow.StepFailed); ok {
			ids = append(ids, ev.Step)
		}
	}
	return ids
}

// unreachableBootstrap is a bootstrap engine whose every stage past the up-front checks
// fails the test if it is reached, with a passphrase file so the escrow stage would not
// need to ask anyone.
func unreachableBootstrap(t *testing.T) *BootstrapEngine {
	t.Helper()
	isolateEscrow(t)
	pw := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pw, []byte("a-long-enough-escrow-passphrase\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &BootstrapEngine{Instance: "acme", Escrow: EscrowFlags{PassphraseFile: pw},
		Target: func(context.Context, Console, EscrowPlan) (*State, error) {
			t.Error("the target ran")
			return goldenBootstrapState(nil), nil
		},
		Pipeline: Pipeline{Steps: []Step{{Name: "Something", Run: func(context.Context, *State) error {
			t.Error("the pipeline ran")
			return nil
		}}}},
	}
}

// 🔴 A FAILED PREFLIGHT STOPS THE BOOTSTRAP AT THE PREFLIGHT: before the escrow stage
// (which may ask for a passphrase and mint a root key) and before any cluster stage.
func TestBootstrapEngineStopsOnAFailedPreflight(t *testing.T) {
	ran := 0
	pf := installflow.PreflightFunc(func(context.Context, func(installflow.PreflightObservation)) (installflow.PreflightResult, error) {
		ran++
		return installflow.PreflightResult{Fails: 1}, nil
	})
	r := runBootstrapWithPreflight(t, unreachableBootstrap(t), pf)
	if r.err == nil || r.err.Error() != ErrPreflightFailed(1).Error() {
		t.Fatalf("err = %v, want %v", r.err, ErrPreflightFailed(1))
	}
	if ran != 1 {
		t.Errorf("the preflight ran %d times", ran)
	}
	for _, s := range r.raw.steps() {
		if s == installflow.StepBootstrapEscrow || s == installflow.StepBootstrapCluster {
			t.Errorf("stage %s was entered after a failed preflight: %v", s, r.raw.steps())
		}
	}
	if got := r.raw.failedSteps(); len(got) != 1 || got[0] != installflow.StepBootstrapPreflight {
		t.Errorf("failed stages = %v, want only %s", got, installflow.StepBootstrapPreflight)
	}
	if r.sum.Succeeded() {
		t.Errorf("summary = %+v", r.sum)
	}
}

// Warnings alone do not stop it: the control that the stop above is the failure's, not
// the preflight's mere presence.
func TestBootstrapEnginePreflightWarningsProceedToEscrow(t *testing.T) {
	pf := installflow.PreflightFunc(func(context.Context, func(installflow.PreflightObservation)) (installflow.PreflightResult, error) {
		return installflow.PreflightResult{Warns: 3}, nil
	})
	e := unreachableBootstrap(t)
	e.Escrow = EscrowFlags{NoEscrow: true}
	targeted := false
	e.Target = func(context.Context, Console, EscrowPlan) (*State, error) {
		targeted = true
		return goldenBootstrapState(nil), nil
	}
	e.Pipeline = reportOnlyPipeline(t)
	r := runBootstrapWithPreflight(t, e, pf)
	if r.err != nil || !targeted {
		t.Fatalf("err = %v, target ran %v", r.err, targeted)
	}
}

// 🔴 FAIL CLOSED: a bootstrap asked for a preflight and handed no runner refuses.
func TestBootstrapEngineWithoutAPreflightRunnerRefuses(t *testing.T) {
	r := runBootstrapWithPreflight(t, unreachableBootstrap(t), nil)
	if r.err == nil || !strings.Contains(r.err.Error(), "no preflight runner") {
		t.Fatalf("err = %v", r.err)
	}
	for _, s := range r.raw.steps() {
		if s == installflow.StepBootstrapEscrow {
			t.Errorf("the escrow stage was entered: %v", r.raw.steps())
		}
	}
}

// 🔴 THE REQUEST AND THE BOOTSTRAP'S OWN OPTIONS ARE TWO STATEMENTS OF --dry-run AND
// --yes: a run where they disagree, either way round, is refused before it starts.
func TestBootstrapEngineRefusesARequestThatContradictsItsOptions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		engine func(*BootstrapEngine)
		req    installflow.Request
	}{
		{"a dry-run request, a real bootstrap", func(*BootstrapEngine) {}, installflow.Request{DryRun: true}},
		{"a real request, a dry-run bootstrap", func(e *BootstrapEngine) { e.DryRun = true }, installflow.Request{}},
		{"a --yes request, a bootstrap that asks", func(*BootstrapEngine) {}, installflow.Request{AssumeYes: true}},
		{"a request that asks, a --yes bootstrap", func(e *BootstrapEngine) { e.AssumeYes = true }, installflow.Request{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := unreachableBootstrap(t)
			e.SkipPreflight, e.Escrow = true, EscrowFlags{NoEscrow: true}
			tc.engine(e)
			r := runEngineRaw(t, e, tc.req, false)
			if r.err == nil || !strings.Contains(r.err.Error(), "disagree") {
				t.Fatalf("err = %v", r.err)
			}
			if steps := r.raw.steps(); len(steps) != 0 {
				t.Errorf("stages ran: %v", steps)
			}
		})
	}
}

// 🔴 AN APPROVAL IS FOR THE PLAN THAT WAS REVIEWED. Options re-resolved after the
// preflight (the terminal UI's replan) that flip --dry-run or --yes from what the run
// was asked for are refused, and no cluster stage runs under them.
func TestInstallEngineRefusesResolvedOptionsThatContradictTheRequest(t *testing.T) {
	for _, tc := range []struct {
		name          string
		req, resolved Options
	}{
		{"a dry run resolved as a real install", Options{DryRun: true}, Options{}},
		{"a real install resolved as a dry run", Options{}, Options{DryRun: true}},
		{"a run that asks resolved as --yes", Options{}, Options{AssumeYes: true}},
		{"a --yes run resolved as one that asks", Options{AssumeYes: true}, Options{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolvedCalls := 0
			r := runInstallEngine(t, t.Context(), &InstallEngine{
				Provider: &fakeProvider{name: "local"}, SkipPreflight: true,
				Options: InstallOptions{Options: tc.req},
				ResolveOptions: func() (InstallOptions, error) {
					resolvedCalls++
					return InstallOptions{Options: tc.resolved}, nil
				},
				Cluster: noCluster(t),
			}, nil)
			if r.err == nil || !strings.Contains(r.err.Error(), "disagree") {
				t.Fatalf("err = %v", r.err)
			}
			if resolvedCalls != 1 {
				t.Errorf("ResolveOptions ran %d times", resolvedCalls)
			}
			if r.sum.Succeeded() {
				t.Errorf("summary = %+v", r.sum)
			}
		})
	}
}

// The control: resolved options that agree with the request run on into the cluster.
func TestInstallEngineRunsResolvedOptionsThatAgreeWithTheRequest(t *testing.T) {
	ran := false
	r := runInstallEngine(t, t.Context(), &InstallEngine{
		Provider: &fakeProvider{name: "local"}, SkipPreflight: true,
		Options:        InstallOptions{Options: Options{AssumeYes: true}},
		ResolveOptions: func() (InstallOptions, error) { return InstallOptions{Options: Options{AssumeYes: true}}, nil },
		Cluster:        func(context.Context, Provider, InstallOptions) error { ran = true; return nil },
	}, nil)
	if r.err != nil || !ran {
		t.Fatalf("err = %v, cluster ran %v", r.err, ran)
	}
}

// The first check, on --yes alone: a request and options that disagree only about --yes
// are refused before the run starts.
func TestInstallEngineRefusesARequestThatContradictsItsOptionsOnYes(t *testing.T) {
	sink := &testkit.CaptureSink{}
	hub, err := installflow.NewHub(installflow.Options{Sink: sink})
	if err != nil {
		t.Fatal(err)
	}
	e := &InstallEngine{Provider: &fakeProvider{name: "local"}, SkipPreflight: true, Cluster: noCluster(t)}
	_, err = hub.Run(t.Context(), e, installflow.Request{AssumeYes: true}, installflow.Runtime{})
	<-hub.Done()
	if err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("err = %v", err)
	}
	if kinds := sink.Kinds(); len(kinds) != 1 || kinds[0] != installflow.KindRunSummary {
		t.Errorf("stream = %v, want only the summary", kinds)
	}
}
