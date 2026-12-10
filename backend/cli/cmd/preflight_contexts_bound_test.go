// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/internal/installplain"
	"github.com/devicechain-io/dcctl/internal/installtui"
	"github.com/devicechain-io/dcctl/internal/installtui/terminal"
	"k8s.io/client-go/rest"
)

// Exercise the same chain the screen joins, with the real doctor and real advisory
// config admission. Only host commands and the blocking filesystem operation are fake.
func TestRequiredContextLoadBoundsTheWholeScreenChain(t *testing.T) {
	testRequiredContextLoad(t, "prod")
}

func TestLocalContextLoadBoundsTheWholeScreenChain(t *testing.T) {
	testRequiredContextLoad(t, "")
}

func testRequiredContextLoad(t *testing.T, selected string) {
	for _, stage := range []string{"load", "stat"} {
		for _, canceled := range []bool{false, true} {
			t.Run(stage+map[bool]string{false: "/deadline", true: "/cancel"}[canceled], func(t *testing.T) {
				hostSeams(t)
				fakeChecks(t)
				hostCommand = func(_ context.Context, name string, args ...string) string {
					if filepath.Base(name) == "docker" && strings.Join(args, " ") == "info --format {{.ServerVersion}}" {
						return "29.0"
					}
					if filepath.Base(name) == "tofu" {
						return `{"terraform_version":"1.11.2"}`
					}
					return ""
				}
				path := filepath.Join(t.TempDir(), "config")
				if err := os.WriteFile(path, []byte("apiVersion: v1\nkind: Config\ncurrent-context: prod\ncontexts:\n- name: prod\n  context: {}\n"), 0600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("KUBECONFIG", path)
				oldLoad, oldStat, oldRest := loadKubeContexts, kubeFileStat, loadRestConfig
				oldAPI, oldJoin := cloudAPITimeout, probeJoinDelay
				t.Cleanup(func() {
					loadKubeContexts, kubeFileStat, loadRestConfig = oldLoad, oldStat, oldRest
					cloudAPITimeout, probeJoinDelay = oldAPI, oldJoin
				})
				cloudAPITimeout, probeJoinDelay = 40*time.Millisecond, 5*time.Millisecond
				if canceled {
					cloudAPITimeout = 2 * time.Second
				}
				var starts, advisoryStarts atomic.Int32
				started, release := make(chan struct{}, 16), make(chan struct{})
				advisoryStarted := make(chan struct{})
				var once sync.Once
				unblock := func() { once.Do(func() { close(release) }) }
				block := func() { starts.Add(1); started <- struct{}{}; <-release }
				if stage == "load" {
					loadKubeContexts = func() (kubeContexts, error) {
						block()
						return kubeContexts{names: []string{"prod"}, current: "prod"}, nil
					}
				} else {
					kubeFileStat = func(p string) (os.FileInfo, error) { block(); return oldStat(p) }
				}
				loadRestConfig = func(string) (*rest.Config, error) {
					if advisoryStarts.Add(1) == 1 {
						close(advisoryStarted)
					}
					return nil, errors.New("deterministic advisory load error")
				}
				required := doctorRunner("local", doctorOptsFor(selected, "lab", false))
				advisory := cloudDiagnosticsRunner(prodTarget, liveCloudProbes)
				type answer struct {
					result installflow.PreflightResult
					rows   []installflow.PreflightObservation
					err    error
				}
				var workers sync.WaitGroup
				// Always release and join before shared hooks are restored, including on a
				// failed bound assertion (and when testing a mutant that waits synchronously).
				defer func() { unblock(); workers.Wait(); waitKubeLoadIdle(t) }()
				launch := func(ctx context.Context) <-chan answer {
					done := make(chan answer, 1)
					workers.Add(1)
					go func() {
						defer workers.Done()
						var a answer
						a.result, a.err = installtui.RunPreflightChecks(ctx, required, advisory, func(o installflow.PreflightObservation) { a.rows = append(a.rows, o) })
						done <- a
					}()
					return done
				}
				receive := func(done <-chan answer, bound time.Duration) answer {
					t.Helper()
					select {
					case a := <-done:
						if a.err != nil {
							t.Fatal(a.err)
						}
						return a
					case <-time.After(bound):
						t.Fatal("required-plus-advisory chain exceeded its bound")
						return answer{}
					}
				}
				unresolved := func(a answer, wantAdvisory bool) {
					t.Helper()
					section := installflow.MessageCode("")
					unknown, cloud := false, false
					for _, o := range a.rows {
						if o.Observation == installflow.ObserveSection {
							section = o.Section
							cloud = cloud || section == installplain.SectionCloud
						}
						if section == installplain.SectionKubeContexts && o.Verdict == installflow.CheckUnknown && strings.Contains(o.Text.String(), "could not be resolved") && o.Fix.String() != "" {
							unknown = true
						}
					}
					if !unknown || a.result.Fails != 1 || a.result.Warns == 0 {
						t.Fatalf("required context was not visibly unresolved and fail closed: %+v", a)
					}
					if cloud != wantAdvisory {
						t.Fatalf("advisory ran = %v, want %v", cloud, wantAdvisory)
					}
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				first := launch(ctx)
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("context operation never started")
				}
				if canceled {
					cancel()
				}
				unresolved(receive(first, 250*time.Millisecond), !canceled)
				// A held required load also refuses advisory loads, across active retries.
				for i := 0; i < 3; i++ {
					unresolved(receive(launch(context.Background()), 250*time.Millisecond), true)
				}
				// The picker must share the retained preflight admission slot.
				pickerDone := make(chan error, 1)
				workers.Add(1)
				go func() {
					defer workers.Done()
					_, err := kubeContextNames(context.Background())
					pickerDone <- err
				}()
				select {
				case err := <-pickerDone:
					if err == nil || !strings.Contains(err.Error(), "could not be resolved") {
						t.Fatalf("picker did not report unresolved: %v", err)
					}
				case <-time.After(250 * time.Millisecond):
					t.Fatal("picker bypassed retained admission")
				}
				if starts.Load() != 1 || advisoryStarts.Load() != 0 {
					t.Fatalf("stuck work accumulated: required=%d advisory=%d", starts.Load(), advisoryStarts.Load())
				}
				unblock()
				workers.Wait()
				waitKubeLoadIdle(t)
				kubeFileStat, cloudAPITimeout, probeJoinDelay = oldStat, oldAPI, oldJoin
				// Return to a real list load; a later Recheck must read again and reach advisory.
				var reloaded atomic.Int32
				loadKubeContexts = func() (kubeContexts, error) { reloaded.Add(1); return oldLoad() }
				// The required and advisory loads each have a deadline and a join budget.
				recheckCtx, cancelRecheck := context.WithTimeout(context.Background(), 2*(oldAPI+oldJoin))
				defer cancelRecheck()
				recheck := launch(recheckCtx)
				var later answer
				select {
				case later = <-recheck:
				case <-recheckCtx.Done():
					t.Fatalf("Recheck exceeded the restored load budgets: %v", recheckCtx.Err())
				}
				// The synchronous chain must signal the advisory load before returning.
				select {
				case <-advisoryStarted:
				default:
					t.Fatalf("Recheck returned before the advisory load started: %+v", later)
				}
				if later.err != nil {
					t.Fatal(later.err)
				}
				passed := false
				for _, o := range later.rows {
					passed = passed || o.Verdict == installflow.CheckPass && o.Text.String() == "--kube-context prod exists"
				}
				if (selected != "" && !passed) || reloaded.Load() != 1 || advisoryStarts.Load() != 1 || later.result.Fails != 0 {
					t.Fatalf("Recheck did not recover: reload=%d advisory=%d result=%+v", reloaded.Load(), advisoryStarts.Load(), later)
				}
			})
		}
	}
}

func TestLocalContextFileMustBeResolvedButMayBeMissing(t *testing.T) {
	old := loadKubeContexts
	t.Cleanup(func() { loadKubeContexts = old })
	for _, tc := range []struct {
		name string
		path string
		fail bool
	}{
		{"missing", filepath.Join(t.TempDir(), "missing"), false},
		{"nonregular", t.TempDir(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KUBECONFIG", tc.path)
			var rows []installflow.PreflightObservation
			d := &doctor{ctx: context.Background(), observe: func(o installflow.PreflightObservation) { rows = append(rows, o) }}
			d.checkKubeContexts("")
			if (d.fails > 0) != tc.fail {
				t.Fatalf("fails=%d rows=%+v", d.fails, rows)
			}
		})
	}
	loadKubeContexts = func() (kubeContexts, error) { return kubeContexts{}, nil }
	d := &doctor{observe: func(installflow.PreflightObservation) {}}
	d.checkKubeContexts("")
	if d.fails != 0 {
		t.Fatal("empty kubeconfig blocked local install")
	}
}

type contextScreenOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *contextScreenOutput) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(b)
}

func (w *contextScreenOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// Exercise real key handling with the production doctor and picker. The timed-out
// filesystem worker remains alive until after Exit has returned.
func TestBlockedLocalPreflightPickerAndExit(t *testing.T) {
	hostSeams(t)
	fakeChecks(t)
	hostCommand = func(_ context.Context, name string, args ...string) string {
		if filepath.Base(name) == "tofu" {
			return `{"terraform_version":"1.11.2"}`
		}
		if filepath.Base(name) == "docker" && strings.Join(args, " ") == "info --format {{.ServerVersion}}" {
			return "29.0"
		}
		return ""
	}
	oldLoad := loadKubeContexts
	oldAPI, oldJoin := cloudAPITimeout, probeJoinDelay
	cloudAPITimeout, probeJoinDelay = 40*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { loadKubeContexts = oldLoad; cloudAPITimeout, probeJoinDelay = oldAPI, oldJoin })
	var starts atomic.Int32
	release := make(chan struct{})
	loadKubeContexts = func() (kubeContexts, error) { starts.Add(1); <-release; return kubeContexts{}, nil }
	defer func() { close(release); waitKubeLoadIdle(t) }()
	in, keys := io.Pipe()
	out := &contextScreenOutput{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer keys.Close()
	defer in.Close()
	w := &installtui.Wizard{Facts: installtui.Facts{Provider: "local", Cluster: "lab"}, Contexts: kubeContextNames,
		Replan: func(installtui.Edits) (installtui.Replanned, error) {
			return installtui.Replanned{}, errors.New("unexpected replan")
		}}
	presenter := installtui.Presenter{Stdin: in, Stdout: out, Stderr: out, Wizard: w,
		Caps: terminal.Capabilities{Eligible: true, TUI: true, Level: terminal.L1, Width: 200, Height: 40, SizeKnown: true}}
	done := make(chan error, 1)
	go func() {
		done <- presenter.Run(ctx, nil, installflow.Request{Operation: installflow.OperationInstall}, doctorRunner("local", doctorOptsFor("", "lab", false)))
		close(done)
	}()
	defer func() {
		cancel()
		keys.Close()
		in.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("presenter did not stop")
		}
	}()
	waitText := func(text string, bound time.Duration) {
		t.Helper()
		deadline := time.Now().Add(bound)
		for !strings.Contains(out.String(), text) {
			if time.Now().After(deadline) {
				t.Fatalf("screen did not show %q: %q", text, out.String())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	send := func(text string) {
		t.Helper()
		if _, err := io.WriteString(keys, text); err != nil {
			t.Fatal(err)
		}
	}
	waitText("Welcome", 3*time.Second)
	send("\r")
	waitText("Continue (unavailable)", 3*time.Second)
	waitText("kubeconfig could not be checked", time.Second)
	// That row shows while the remaining checks still run, and keys typed then do not
	// carry over: the finished run puts the action focus back on Recheck, by design, so
	// that a key typed mid-run never acts on the result. Type once the summary is up.
	waitText("Continue is unavailable while any check fails", time.Second)
	send("\t\t\r") // Recheck -> footprint -> context picker.
	// The held load returns only when this test releases it, after Exit. A picker or an
	// Exit that waited on it would never get past these waits at any bound, so the
	// bounds only have to outlast a slow race runner drawing a few frames.
	waitText("Choose a context", 3*time.Second)
	waitText("The kubeconfig could not be read: Kubernetes contexts could not be resolved", 3*time.Second)
	if starts.Load() != 1 {
		t.Fatalf("picker started a second filesystem load: %d", starts.Load())
	}
	// Escape in its CSI u form, which the decoder reads as Escape whatever follows. A bare
	// "\x1b" is ambiguous: the decoder waits 50ms, from when its event loop handles the
	// byte, for the rest of a sequence, so a "q" that lands inside that window is read
	// as Alt+q, the picker stays open, and Exit is never reached. No fixed sleep bounds
	// that window on a loaded runner; this encoding has no window at all.
	send("\x1b[27u")
	send("q\r")
	select {
	case err := <-done:
		if !errors.Is(err, installtui.ErrNotConfirmed) {
			t.Fatalf("Exit result: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Exit stalled behind the retained kubeconfig load")
	}
}
