// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/internal/installflow"
)

type ctxMark struct{}

// Both forms give each command a deadline. Only the screen inherits the caller's context.
func hostSeams(t *testing.T) (plain, bound *int) {
	t.Helper()
	saveRun, saveLook, saveHost := runCmd, lookPath, hostCommand
	t.Cleanup(func() { runCmd, lookPath, hostCommand = saveRun, saveLook, saveHost })
	runCmd = nil
	lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	var mu sync.Mutex
	plain, bound = new(int), new(int)
	hostCommand = func(ctx context.Context, _ string, _ ...string) string {
		mu.Lock()
		defer mu.Unlock()
		if _, ok := ctx.Deadline(); !ok {
			t.Error("host command has no deadline")
		}
		if ctx.Value(ctxMark{}) == nil {
			*plain++
		} else {
			*bound++
		}
		return ""
	}
	return plain, bound
}

func TestPlainPreflightDeadlinesAreIndependentOfInstallCancellation(t *testing.T) {
	plain, bound := hostSeams(t)
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxMark{}, true))
	cancel() // interrupted before the checks begin
	if _, err := doctorRunner("local", doctorOptsFor("", "lab", false)).RunPreflight(ctx,
		func(installflow.PreflightObservation) {}); err != nil {
		t.Fatal(err)
	}
	if *plain == 0 || *bound != 0 {
		t.Fatalf("%d plain commands, %d bound to the run's context", *plain, *bound)
	}
}

// The terminal UI's screen runs the bound form: every command under the context it was
// given, so ending that context ends them.
func TestTheScreensPreflightRunsItsCommandsUnderItsContext(t *testing.T) {
	plain, bound := hostSeams(t)
	r, ok := doctorRunner("local", doctorOptsFor("", "lab", false)).(interface {
		BoundToContext() installflow.PreflightRunner
	})
	if !ok {
		t.Fatal("the install preflight has no bound form for the screen")
	}
	ctx := context.WithValue(context.Background(), ctxMark{}, true)
	if _, err := r.BoundToContext().RunPreflight(ctx, func(installflow.PreflightObservation) {}); err != nil {
		t.Fatal(err)
	}
	if *bound == 0 || *plain != 0 {
		t.Fatalf("%d bound commands, %d plain", *bound, *plain)
	}
}

// A command is killed when its context ends.
func TestAHostCommandEndsWithItsContext(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep on this host")
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	runContext(ctx, "sleep", "10")
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the command outlived its context by %v", d)
	}
}

// A killed command whose descendant still holds its output open (an exec credential
// plugin that kubectl started) is given up on shortly after its context ends, not
// waited on until the descendant exits.
func TestAHostCommandIsNotHeldOpenByADescendant(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh on this host")
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	// The grandchild inherits stdout and stderr and outlives its parent.
	runContext(ctx, "sh", "-c", "(sleep 20) & sleep 20")
	if d := time.Since(start); d > commandWaitDelay+5*time.Second {
		t.Fatalf("a descendant holding the output kept the command for %v", d)
	}
}

// A stalled command must produce just its timeout, then the next check.
func TestPlainPreflightCommandTimeouts(t *testing.T) {
	for _, tc := range []struct {
		command, check string
		verdict        installflow.CheckVerdict
	}{
		{"tofu version", "tofu version", installflow.CheckFail},
		{"docker info --format {{.ServerVersion}}", "docker info", installflow.CheckFail},
		{"docker context show", "docker context", installflow.CheckWarn},
		{"docker info --format {{.NCPU}}", "engine CPUs", installflow.CheckUnknown},
		{"docker info --format {{.MemTotal}}", "engine memory", installflow.CheckWarn},
		{"docker info --format {{.Driver}}", "storage driver", installflow.CheckWarn},
		{"docker info --format {{.DockerRootDir}}", "docker data-root", installflow.CheckWarn},
		{"docker system df", "docker system df", installflow.CheckWarn},
		{"docker ps --format", "docker ps", installflow.CheckWarn},
		{"kind get clusters", "kind get clusters", installflow.CheckWarn},
		{"docker port", "docker port", installflow.CheckWarn},
		{"docker ps --filter", "port 1884", installflow.CheckWarn},
		{"kubectl version", "kubectl version", installflow.CheckWarn},
	} {
		t.Run(tc.command, func(t *testing.T) {
			hostSeams(t)
			writeKubeconfig(t, "kind-lab")
			oldLimit, oldSystem, oldPort := hostCommandTimeout, systemCheck, portInUse
			t.Cleanup(func() { hostCommandTimeout, systemCheck, portInUse = oldLimit, oldSystem, oldPort })
			hostCommandTimeout = 50 * time.Millisecond
			systemCheck = func(d *doctor, _ string, _ bool) { checkDockerDiskUsage(d) }
			portInUse = func(p int) bool { return p == 1884 && tc.command == "docker ps --filter" }
			hostCommand = func(ctx context.Context, name string, args ...string) string {
				cmd := filepath.Base(name) + " " + strings.Join(args, " ")
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > hostCommandTimeout {
					t.Errorf("missing per-command deadline on %s", cmd)
					return ""
				}
				if strings.HasPrefix(cmd, tc.command) {
					<-ctx.Done()
					return "partial"
				}
				switch filepath.Base(name) {
				case "tofu":
					return `{"terraform_version":"1.11.2"}`
				case "kind":
					return "lab"
				case "kubectl":
					return `{"serverVersion":{"major":"1","minor":"31"}}`
				}
				switch args[len(args)-1] {
				case "{{.MemTotal}}":
					return "17179869184"
				case "{{.NCPU}}":
					return "4"
				case "{{.Driver}}":
					return "overlay2"
				case "show":
					return "default"
				}
				return "29"
			}
			var rows []installflow.PreflightObservation
			result, err := doctorRunner("local", doctorOptsFor("", "lab", false)).RunPreflight(t.Context(),
				func(o installflow.PreflightObservation) { rows = append(rows, o) })
			if err != nil || len(rows) == 0 {
				t.Fatalf("no preflight results: %v", err)
			}
			var matched, kube bool
			for _, o := range rows {
				msg := o.Text.String()
				if tc.command == "docker ps --format" && msg == "port 5000 free" ||
					tc.command == "kind get clusters" && msg == "port 80 free" ||
					tc.command == "docker port" && msg == "port 1884 free" {
					t.Errorf("timed out port check reported %q", msg)
				}
				if strings.Contains(msg, "partial") || strings.Contains(msg, "not found") {
					t.Errorf("misleading answer: %s", msg)
				}
				if strings.Contains(msg, "did not answer within 0.05 s") {
					if matched || o.Verdict != tc.verdict || !strings.Contains(msg, tc.check) {
						t.Errorf("wrong timeout row: %+v", o)
					}
					matched = true
				}
				if strings.Contains(msg, "kubernetes server 1.31") {
					kube = true
				}
			}
			last := rows[len(rows)-1]
			if !matched || kube != (tc.command != "kubectl version") || last.Observation != installflow.ObserveSummary ||
				last.Fails != result.Fails || last.Warns != result.Warns || result.Fails+result.Warns != 1 || (result.Fails == 1) != (tc.verdict == installflow.CheckFail) {
				t.Fatalf("timeout, later checks or verdict missing: %+v", rows)
			}
		})
	}
}
