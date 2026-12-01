// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
)

func TestKubeSecretLoadBoundsWaitAndRetainsAdmission(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		name := "timeout"
		if cancelled {
			name = "cancel"
		}
		t.Run(name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			var reads atomic.Int32
			l := kubeSecretLoader{slot: make(chan struct{}, 1), budget: 40 * time.Millisecond,
				read: func(*clientcmd.ClientConfigLoadingRules) ([]credential, error) {
					if reads.Add(1) == 1 {
						close(started)
					}
					<-release
					return []credential{{value: "late-secret"}}, nil
				}}
			if cancelled {
				l.budget = 10 * time.Second
			}
			// Cleanup releases the worker only AFTER the bounded/cancelled verdicts.
			t.Cleanup(func() { close(release) })
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				creds, err := l.load(ctx, nil)
				if len(creds) != 0 {
					err = errors.New("returned credentials from an unresolved load")
				}
				done <- err
			}()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("worker never started")
			}
			want := context.DeadlineExceeded
			if cancelled {
				cancel()
				want = context.Canceled
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatalf("load error = %v, want %v", err, want)
				}
			case <-time.After(time.Second):
				t.Fatal("load did not stop waiting before its worker was released")
			}
			// Neither a timeout nor cancellation releases admission for another read.
			if _, err := l.load(t.Context(), nil); !errors.Is(err, errKubeSecretLoadBusy) {
				t.Fatalf("retry error = %v, want busy while worker is blocked", err)
			}
			if reads.Load() != 1 {
				t.Fatalf("started %d workers, want one", reads.Load())
			}
		})
	}
}

func TestKubeSecretLoadReleasesAdmissionAfterCompletion(t *testing.T) {
	l := kubeSecretLoader{slot: make(chan struct{}, 1), budget: time.Second,
		read: func(*clientcmd.ClientConfigLoadingRules) ([]credential, error) {
			return []credential{{value: "credential"}}, nil
		}}
	for i := 0; i < 2; i++ {
		creds, err := l.load(t.Context(), nil)
		if err != nil || len(creds) != 1 || creds[0].value != "credential" {
			t.Fatalf("load %d = %v, %v", i, creds, err)
		}
	}
}

func TestKubeconfigSecretLoadEmptyAndMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	for _, exists := range []bool{false, true} {
		if exists {
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		creds, err := kubeSecretLoads.load(t.Context(), &clientcmd.ClientConfigLoadingRules{Precedence: []string{"", path}})
		if err != nil || len(creds) != 0 {
			t.Fatalf("exists=%t: credentials=%v, error=%v", exists, creds, err)
		}
	}
}
