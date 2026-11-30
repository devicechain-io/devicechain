// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
)

// Two device-management processes, each with its own seam, at the semaphore's maximum: 2 digests
// and 2 walks hold every slot of each, 8 statements in flight across the two. A ninth statement
// sent to either process is refused SEAM_BUSY there, and is not admitted because the other
// process has room it does not (each limiter is its process's own, so neither has room). Once the
// held statements are released both processes answer again.
//
// The slots are held by the seam's held hook, so the saturation is certain rather than timed.
func TestTwoProcessesEachRefuseAStatementPastTheirLimit(t *testing.T) {
	api := newSeamApi(t)
	f := standardFleet(t, api, "seam-two-pods")
	v := f.group("quay", `attr["zone"] == "quay"`)
	target := model.IntentSeamTarget{GroupToken: "quay", Version: v}

	hold := make(chan struct{})
	released := false
	release := func() {
		if !released {
			released = true
			close(hold)
		}
	}
	t.Cleanup(release)
	entered := make(chan struct{}, 2*intentseam.MaxConcurrentStatements)
	var pods []*model.Api
	for range 2 {
		s := intentseam.NewWithBudgets(50*time.Millisecond, nil, 0)
		intentseam.SetHeldHook(s, func(string) { entered <- struct{}{}; <-hold })
		pod := model.NewApi(seamManager(t))
		pod.IntentSeam = s
		pods = append(pods, pod)
	}
	held := make(chan error, 2*intentseam.MaxConcurrentStatements)
	for _, pod := range pods {
		for range intentseam.MaxDigestStatements {
			go func() { _, err := pod.ConfigurationKeyStateDigest(f.ctx, target, "dim"); held <- err }()
		}
		for range intentseam.MaxConcurrentStatements - intentseam.MaxDigestStatements {
			go func() { _, err := pod.ConfigurationKeyState(f.ctx, target, "dim", 0, 10); held <- err }()
		}
	}
	for i := range 2 * intentseam.MaxConcurrentStatements {
		select {
		case <-entered:
		case <-time.After(30 * time.Second):
			t.Fatalf("only %d of %d statements came to hold a slot", i, 2*intentseam.MaxConcurrentStatements)
		}
	}

	isBusy := func(err error) bool {
		var se *intentseam.Error
		return errors.As(err, &se) && se.Code == intentseam.CodeSeamBusy
	}
	// A statement admitted past the limit would come to hold a slot and wait on the hook, so each
	// probe runs on its own and is judged within a bound: admitted is a failure, not a hang.
	probe := func(what string, call func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- call() }()
		select {
		case err := <-done:
			if !isBusy(err) {
				t.Errorf("%s with both processes full = %v; want SEAM_BUSY", what, err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s with both processes full was admitted: it holds a slot past the limit", what)
			go func() { <-done }() // it returns once the held statements are released
		}
	}
	for i, pod := range pods {
		probe(fmt.Sprintf("a further page on process %d", i+1), func() error {
			_, err := pod.ConfigurationKeyState(f.ctx, target, "dim", 0, 10)
			return err
		})
		probe(fmt.Sprintf("a readiness question on process %d", i+1), func() error {
			got, err := pod.IntentBulkChangeReadiness(f.ctx)
			if err == nil && got != nil {
				return fmt.Errorf("answered %v", *got)
			}
			return err
		})
	}

	release()
	for range 2 * intentseam.MaxConcurrentStatements {
		if err := <-held; err != nil {
			t.Errorf("a held statement failed: %v", err)
		}
	}
	// The control: with the slots free, the same statements are admitted on each process (the
	// hook now passes straight through, since hold is closed).
	for i, pod := range pods {
		if _, err := pod.ConfigurationKeyState(f.ctx, target, "dim", 0, 10); err != nil {
			t.Errorf("a page on process %d after release = %v; want an answer", i+1, err)
		}
	}
}
