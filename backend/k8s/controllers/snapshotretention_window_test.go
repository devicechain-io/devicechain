// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"sort"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestParseRetentionWindow(t *testing.T) {
	day := 24 * time.Hour
	for in, want := range map[string]time.Duration{
		"":    0,
		"7d":  7 * day,
		"30d": 30 * day,
		"2w":  14 * day,
		// MONTHS, as in the ObjectStore, at 31 days: never shorter than barman's
		// reading of the same string.
		"1m": 31 * day,
		"3m": 93 * day,
		"1h": time.Hour,
	} {
		got, err := ParseRetentionWindow(in)
		if err != nil || got != want {
			t.Errorf("ParseRetentionWindow(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	// Each of these is refused, never read as some default: a guessed window
	// deletes what someone meant to keep.
	for _, in := range []string{"0d", "7", "7x", "-1d", "d", "7 d", "07d", "1y", "30min", "seven", "7D"} {
		if got, err := ParseRetentionWindow(in); err == nil {
			t.Errorf("ParseRetentionWindow(%q) = %v, want an error", in, got)
		}
	}
}

func TestParseRetentionWindowRejectsDurationOverflow(t *testing.T) {
	for _, tc := range []struct {
		last, overflow string
		want           time.Duration
	}{
		{"2562047h", "2562048h", 2562047 * time.Hour},
		{"106751d", "106752d", 106751 * 24 * time.Hour},
		{"15250w", "15251w", 15250 * 7 * 24 * time.Hour},
		{"3443m", "3444m", 3443 * 31 * 24 * time.Hour},
	} {
		if got, err := ParseRetentionWindow(tc.last); err != nil || got != tc.want {
			t.Errorf("ParseRetentionWindow(%q) = %v, %v, want %v", tc.last, got, err, tc.want)
		}
		if got, err := ParseRetentionWindow(tc.overflow); err == nil {
			t.Errorf("ParseRetentionWindow(%q) = %v, want an error", tc.overflow, got)
		}
	}
	// A sign check alone misses a window that wraps back to a positive duration.
	if got, err := ParseRetentionWindow("213504d"); err == nil {
		t.Errorf("ParseRetentionWindow(213504d) = %v, want an error", got)
	}
}

func TestPruningSkipsTerminatingRecoveryBase(t *testing.T) {
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	const day = 24 * time.Hour
	backup := func(name string, age time.Duration) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{
			"status": map[string]any{"phase": "completed", "stoppedAt": now.Add(-age).Format(time.RFC3339)},
		}}
		u.SetName(name)
		return u
	}
	d8, d9, d10 := backup("d8", 8*day), backup("d9", 9*day), backup("d10", 10*day)
	d8.SetDeletionTimestamp(&metav1.Time{Time: now})
	got := selectForPruning([]backupView{viewOf(d8), viewOf(d9), viewOf(d10)}, 7*day, now)
	if len(got) != 1 || got[0].Name != "d10" {
		t.Errorf("with d8 terminating, want to prune only d10 and keep d9 as the base, got %v", got)
	}
}

func TestSelectForPruning(t *testing.T) {
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	week := 7 * day
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	done := func(name string, stopped time.Time) backupView {
		return backupView{Name: name, Phase: backupPhaseCompleted, Created: stopped.Add(-time.Minute), StoppedAt: stopped}
	}
	in := func(name, phase string, created time.Time) backupView {
		return backupView{Name: name, Phase: phase, Created: created}
	}

	for _, tc := range []struct {
		name    string
		window  time.Duration
		backups []backupView
		deleted []string
	}{{
		name:   "keeps the window and the newest base before it",
		window: week,
		backups: []backupView{
			done("d1", ago(day)), done("d6", ago(6*day)), done("d8", ago(8*day)),
			done("d9", ago(9*day)), done("d30", ago(30*day)),
		},
		// d8 is the base the window's first moment replays from.
		deleted: []string{"d30", "d9"},
	}, {
		name:   "one finished exactly at the start of the window is inside it",
		window: week,
		backups: []backupView{
			done("edge", ago(week)), done("d8", ago(8*day)), done("d9", ago(9*day)),
		},
		deleted: []string{"d9"},
	}, {
		name:    "nothing inside the window: the newest before it stays, alone",
		window:  week,
		backups: []backupView{done("d20", ago(20*day)), done("d10", ago(10*day))},
		deleted: []string{"d20"},
	}, {
		name:   "failed and invalid ones go once created before the window",
		window: week,
		backups: []backupView{
			in("failed-old", backupPhaseFailed, ago(8*day)),
			in("failed-new", backupPhaseFailed, ago(2*day)),
			in("invalid-old", backupPhaseInvalid, ago(8*day)),
		},
		deleted: []string{"failed-old", "invalid-old"},
	}, {
		name:   "a backup still in flight is never touched, however old",
		window: week,
		backups: []backupView{
			in("running", "running", ago(30*day)),
			in("pending", "pending", ago(30*day)),
			in("finalizing", "finalizing", ago(30*day)),
			in("started", "started", ago(30*day)),
			in("archiving", "walArchivingFailing", ago(30*day)),
		},
	}, {
		name:    "a completed one with no stop time is not treated as old",
		window:  week,
		backups: []backupView{{Name: "no-stop", Phase: backupPhaseCompleted, Created: ago(30 * day)}},
	}, {
		name:    "no window keeps everything",
		window:  0,
		backups: []backupView{done("d30", ago(30*day)), done("d60", ago(60*day)), in("f", backupPhaseFailed, ago(60*day))},
	}, {
		name:   "a month window keeps 30.5 days",
		window: 31 * day,
		backups: []backupView{
			done("d30.5", ago(30*day+12*time.Hour)), done("d32", ago(32*day)), done("d33", ago(33*day)),
		},
		deleted: []string{"d33"},
	}, {
		name: "empty",
	}} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, b := range selectForPruning(tc.backups, tc.window, now) {
				got = append(got, b.Name)
			}
			sort.Strings(got)
			want := append([]string(nil), tc.deleted...)
			sort.Strings(want)
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("deleted %v, want %v", got, want)
			}
		})
	}
}
