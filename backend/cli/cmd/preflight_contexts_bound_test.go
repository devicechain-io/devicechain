// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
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
	"k8s.io/client-go/rest"
)

// Exercise the same chain the screen joins, with the real doctor and real advisory
// config admission. Only host commands and the blocking filesystem operation are fake.
func TestRequiredContextLoadBoundsTheWholeScreenChain(t *testing.T) {
	for _, stage := range []string{"load", "stat"} {
		for _, canceled := range []bool{false, true} {
			t.Run(stage+map[bool]string{false: "/deadline", true: "/cancel"}[canceled], func(t *testing.T) {
				hostSeams(t)
				hostCommand = func(_ context.Context, name string, _ ...string) string {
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
					advisoryStarts.Add(1)
					return nil, errors.New("deterministic advisory load error")
				}
				required := doctorRunner("local", doctorOptsFor("prod", "lab", false))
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
				if starts.Load() != 1 || advisoryStarts.Load() != 0 {
					t.Fatalf("stuck work accumulated: required=%d advisory=%d", starts.Load(), advisoryStarts.Load())
				}
				unblock()
				waitKubeLoadIdle(t)
				// Return to a real list load; a later Recheck must read again and reach advisory.
				var reloaded atomic.Int32
				loadKubeContexts = func() (kubeContexts, error) { reloaded.Add(1); return oldLoad() }
				later := receive(launch(context.Background()), 500*time.Millisecond)
				passed := false
				for _, o := range later.rows {
					passed = passed || o.Verdict == installflow.CheckPass && o.Text.String() == "--kube-context prod exists"
				}
				if !passed || reloaded.Load() != 1 || advisoryStarts.Load() != 1 || later.result.Fails != 0 {
					t.Fatalf("Recheck did not recover: reload=%d advisory=%d result=%+v", reloaded.Load(), advisoryStarts.Load(), later)
				}
			})
		}
	}
}
