// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestCheckHostDisk(t *testing.T) {
	gi := uint64(1 << 30)
	cases := []struct {
		free         uint64
		err          error
		fails, warns int
	}{
		{100 * gi, nil, 0, 0},
		{30 * gi, nil, 0, 1},
		{5 * gi, nil, 1, 0},
		{0, errors.New("boom"), 0, 1},
	}
	for _, c := range cases {
		d := &doctor{}
		checkHostDisk(d, t.TempDir(), func(string) (uint64, error) { return c.free, c.err })
		if d.fails != c.fails || d.warns != c.warns {
			t.Errorf("free=%d err=%v: fails=%d warns=%d, want %d/%d", c.free/gi, c.err, d.fails, d.warns, c.fails, c.warns)
		}
	}
}

// Hold the OS call past the whole process watchdog. Preflight must return an
// unknown-disk warning and continue even while the underlying call is blocked.
func TestHostDiskProbeCannotHoldDryRunOpen(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		done := make(chan struct{})
		d := &doctor{}
		go func() {
			checkHostDisk(d, dir, func(string) (uint64, error) {
				close(started)
				<-release
				return 100 << 30, nil
			})
			close(done)
		}()
		<-started
		select {
		case <-done:
			if d.warns != 1 || d.fails != 0 {
				t.Fatalf("stalled volume: warns=%d fails=%d, want one warning", d.warns, d.fails)
			}

			next := &doctor{}
			checkHostDisk(next, dir, func(string) (uint64, error) { return 100 << 30, nil })
			if next.warns != 1 {
				t.Fatal("a recheck ran a second volume query while the first was still blocked")
			}
		case <-time.After(time.Minute):
			t.Fatal("preflight is still waiting for the host volume")
		}
	})
}
