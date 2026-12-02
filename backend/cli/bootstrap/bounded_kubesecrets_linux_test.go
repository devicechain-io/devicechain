// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package bootstrap

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/internal/installplain"
	"k8s.io/client-go/tools/clientcmd"
)

func TestInstallEnginePlainRejectsUnwrittenKubeconfigFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.fifo")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", path)
	t.Cleanup(func() {
		// Unblock only AFTER the verdict. A broken regular-file check must not
		// strand the process-wide loader and interfere with later engine tests.
		fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK, 0600)
		if err != nil {
			t.Error(err)
			return
		}
		_ = syscall.Close(fd)
		deadline := time.After(time.Second)
		for len(kubeSecretLoads.slot) != 0 {
			select {
			case <-deadline:
				t.Error("credential worker did not release admission after FIFO cleanup")
				return
			case <-time.After(time.Millisecond):
			}
		}
	})
	for _, progressOnly := range []bool{false, true} {
		for _, cancelled := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			if cancelled {
				cancel()
			}
			done := make(chan error, 1)
			go func() {
				done <- (installplain.Presenter{Stdout: io.Discard, Stderr: io.Discard}).Run(ctx,
					&InstallEngine{Provider: &fakeProvider{name: "local"}, Cluster: noCluster(t)},
					installflow.Request{Operation: installflow.OperationInstall, ProgressOnly: progressOnly},
					installflow.PreflightFunc(func(context.Context, func(installflow.PreflightObservation)) (installflow.PreflightResult, error) {
						t.Error("preflight ran with unresolved credential discovery")
						return installflow.PreflightResult{}, nil
					}))
			}()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "KUBECONFIG") {
					t.Errorf("progressOnly=%t cancelled=%t: error = %v, want actionable failure", progressOnly, cancelled, err)
				}
				if !cancelled && !strings.Contains(err.Error(), "not a regular file") {
					t.Errorf("FIFO was not rejected as non-regular: %v", err)
				}
			case <-time.After(time.Second):
				cancel()
				t.Fatal("install blocked on an unwritten FIFO; no writer was opened")
			}
			cancel()
		}
	}
}

// An uncancellable open models a regular file replaced by a FIFO after stat, or a
// stalled mount. Exercise the real engine/presenter, with no writer until cleanup.
func TestInstallEnginePlainBoundsAndCancelsStalledCredentialRead(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "timeout", true: "cancel"}[cancelled], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.fifo")
			if err := syscall.Mkfifo(path, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("KUBECONFIG", path)
			original := kubeSecretLoads
			started, opened := make(chan struct{}), make(chan struct{})
			kubeSecretLoads = kubeSecretLoader{slot: make(chan struct{}, 1), budget: 40 * time.Millisecond,
				read: func(rules *clientcmd.ClientConfigLoadingRules) ([]credential, error) {
					close(started)
					f, err := os.Open(rules.GetLoadingPrecedence()[0])
					close(opened)
					if err != nil {
						return nil, err
					}
					defer f.Close()
					_, err = io.ReadAll(f)
					return nil, err
				}}
			if cancelled {
				kubeSecretLoads.budget = 10 * time.Second
			}
			t.Cleanup(func() {
				// Only unblock AFTER the install has returned or failed its assertion.
				fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK, 0600)
				if err != nil {
					t.Fatal(err)
				}
				<-opened
				_ = syscall.Close(fd)
				deadline := time.After(time.Second)
				for len(kubeSecretLoads.slot) != 0 {
					select {
					case <-deadline:
						t.Fatal("credential worker did not release admission after FIFO was unblocked")
					case <-time.After(time.Millisecond):
					}
				}
				kubeSecretLoads = original
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- (installplain.Presenter{Stdout: io.Discard, Stderr: io.Discard}).Run(ctx,
					&InstallEngine{Provider: &fakeProvider{name: "local"}, Cluster: noCluster(t)},
					installflow.Request{Operation: installflow.OperationInstall, ProgressOnly: cancelled}, nil)
			}()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("credential worker never started")
			}
			want := "context deadline exceeded"
			if cancelled {
				cancel()
				want = "context canceled"
			}
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "KUBECONFIG") {
					t.Fatalf("error = %v, want %s and actionable guidance", err, want)
				}
			case <-time.After(time.Second):
				t.Fatal("install waited for the unwritten FIFO despite its bound/cancellation")
			}
		})
	}
}
