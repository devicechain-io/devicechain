// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/devicechain-io/dcctl/releasemanifest"
)

func TestDescribeCommit(t *testing.T) {
	tests := []struct {
		name      string
		commit    string
		treeState string
		want      string
	}{
		{
			name:      "clean tree abbreviates the hash",
			commit:    "611647ce3c1e849129a435f02d8acae92e9c9c71",
			treeState: "clean",
			want:      "611647ce3c1e",
		},
		{
			name:      "dirty tree is called out",
			commit:    "611647ce3c1e849129a435f02d8acae92e9c9c71",
			treeState: "dirty",
			want:      "611647ce3c1e (dirty: built with uncommitted changes)",
		},
		{
			// A `go build` that bypasses the makefile leaves the stamps empty.
			// Saying so is the honest answer; inventing one is not.
			name:      "no stamp says so rather than guessing",
			commit:    "",
			treeState: "",
			want:      "unknown (not built via the makefile)",
		},
		{
			name:      "unknown tree state does not annotate",
			commit:    "abc123",
			treeState: "",
			want:      "abc123",
		},
		{
			name:      "short hash is not truncated",
			commit:    "abc123",
			treeState: "clean",
			want:      "abc123",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := describeCommit(tc.commit, tc.treeState); got != tc.want {
				t.Errorf("describeCommit(%q, %q) = %q, want %q",
					tc.commit, tc.treeState, got, tc.want)
			}
		})
	}
}

func TestDescribeBuildDate(t *testing.T) {
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name  string
		stamp string
		want  string
	}{
		{
			name:  "fresh build reports minutes",
			stamp: now.Add(-5 * time.Minute).Format(time.RFC3339),
			want:  "2026-07-16T11:55:00Z (5 minutes ago)",
		},
		{
			name:  "hours",
			stamp: now.Add(-3 * time.Hour).Format(time.RFC3339),
			want:  "2026-07-16T09:00:00Z (3 hours ago)",
		},
		{
			// The regression this command exists for: the dcctl found on PATH was
			// a 19-day-old build reporting a version identical to a fresh one.
			name:  "a weeks-old build is flagged stale",
			stamp: now.Add(-19 * 24 * time.Hour).Format(time.RFC3339),
			want:  "2026-06-27T12:00:00Z (19 days ago) — stale; consider rebuilding",
		},
		{
			name:  "just under the stale threshold is not flagged",
			stamp: now.Add(-6 * 24 * time.Hour).Format(time.RFC3339),
			want:  "2026-07-10T12:00:00Z (6 days ago)",
		},
		{
			name:  "exactly at the threshold is flagged",
			stamp: now.Add(-staleAfter).Format(time.RFC3339),
			want:  "2026-07-09T12:00:00Z (7 days ago) — stale; consider rebuilding",
		},
		{
			name:  "no stamp says so rather than guessing",
			stamp: "",
			want:  "unknown (not built via the makefile)",
		},
		{
			// A malformed stamp is a build-tooling bug; surface it.
			name:  "unparsable stamp is surfaced, not swallowed",
			stamp: "last tuesday",
			want:  "last tuesday (unparsable timestamp)",
		},
		{
			// Clock skew must not produce "-3 hours ago" or a huge bogus age.
			name:  "future build date omits a meaningless age",
			stamp: now.Add(1 * time.Hour).Format(time.RFC3339),
			want:  "2026-07-16T13:00:00Z",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := describeBuildDate(tc.stamp, now); got != tc.want {
				t.Errorf("describeBuildDate(%q) = %q, want %q", tc.stamp, got, tc.want)
			}
		})
	}
}

func TestHumanizeAge(t *testing.T) {
	tests := []struct {
		age  time.Duration
		want string
	}{
		{30 * time.Second, "just now"},
		{1 * time.Minute, "1 minute ago"},
		{2 * time.Minute, "2 minutes ago"},
		{59 * time.Minute, "59 minutes ago"},
		{1 * time.Hour, "1 hour ago"},
		{23 * time.Hour, "23 hours ago"},
		{24 * time.Hour, "1 day ago"},
		{19 * 24 * time.Hour, "19 days ago"},
	}

	for _, tc := range tests {
		t.Run(tc.want, func(t *testing.T) {
			if got := humanizeAge(tc.age); got != tc.want {
				t.Errorf("humanizeAge(%v) = %q, want %q", tc.age, got, tc.want)
			}
		})
	}
}

// The version command's whole purpose is that two builds of the same VERSION are
// distinguishable, which requires the commit/built fields to be rendered at all.
func TestVersionFieldsRendersEveryStamp(t *testing.T) {
	fields := versionFields(time.Now())

	var labels []string
	for _, f := range fields {
		labels = append(labels, f.label)
		if strings.TrimSpace(f.value) == "" {
			t.Errorf("field %q rendered empty; it must say what it does not know "+
				"rather than print a blank", f.label)
		}
	}

	got := strings.Join(labels, ",")
	const want = "commit,built,images,broker,automation,manifest,go,platform"
	if got != want {
		t.Errorf("version fields = %q, want %q", got, want)
	}
}

// TestVersionReportsTheBrokerDigest: the release reads this line ("broker: <digest>") to check the
// binary pins the broker image it pushed.
func TestVersionReportsTheBrokerDigest(t *testing.T) {
	const d = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if got := describeBrokerDigest(d); got != d {
		t.Fatalf("describeBrokerDigest(%q) = %q, want the digest unadorned", d, got)
	}
	if got := describeBrokerDigest(""); !strings.HasPrefix(got, "by tag") {
		t.Fatalf("an unstamped binary reports %q", got)
	}
	found := false
	for _, f := range versionFields(time.Now()) {
		found = found || f.label == "broker"
	}
	if !found {
		t.Fatal("dcctl version has no broker line")
	}
}

// TestVersionReportsTheAutomationDigest: the release reads this line ("automation: <digest>") to
// check the binary recognises the automation image it pushed, which is what lets `dcctl doctor`
// tell that image on a pod from any other.
func TestVersionReportsTheAutomationDigest(t *testing.T) {
	const d = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if got := describeAutomationDigest(d); got != d {
		t.Fatalf("describeAutomationDigest(%q) = %q, want the digest unadorned", d, got)
	}
	if got := describeAutomationDigest(""); !strings.HasPrefix(got, "not recognised") {
		t.Fatalf("an unstamped binary reports %q", got)
	}
	found := false
	for _, f := range versionFields(time.Now()) {
		found = found || f.label == "automation"
	}
	if !found {
		t.Fatal("dcctl version has no automation line")
	}
}

// TestVersionReportsTheReleaseManifest: the release reads this line's first field ("manifest:
// <digest> ...") to check the binary carries the manifest it generated. An unstamped build says
// so; a stamp that does not decode says INVALID rather than passing as "none".
func TestVersionReportsTheReleaseManifest(t *testing.T) {
	if got := describeReleaseManifest(bootstrap.StampedReleaseManifest()); !strings.HasPrefix(got, "none") {
		t.Fatalf("an unstamped binary reports %q", got)
	}
	m := releasemanifest.Manifest{Schema: releasemanifest.Schema, Release: "v1.16.0", Registry: "ghcr.io/devicechain-io",
		Artifacts: []releasemanifest.Artifact{
			{Name: "chart", Kind: releasemanifest.KindChart, Repository: "charts/devicechain", Digest: "sha256:" + strings.Repeat("d", 64)},
			{Name: "operator", Kind: releasemanifest.KindImage, Repository: "operator", Digest: "sha256:" + strings.Repeat("b", 64)},
		}}
	want, err := releasemanifest.Digest(m)
	if err != nil {
		t.Fatal(err)
	}
	got := describeReleaseManifest(m, nil)
	if f := strings.Fields(got); len(f) == 0 || f[0] != want {
		t.Fatalf("describeReleaseManifest = %q, want its first field %s", got, want)
	}
	if got := describeReleaseManifest(releasemanifest.Manifest{}, errors.New("boom")); !strings.HasPrefix(got, "INVALID") {
		t.Fatalf("a bad stamp reports %q", got)
	}

	savedM, savedV := bootstrap.DefaultReleaseManifest, bootstrap.DefaultImageVersion
	t.Cleanup(func() { bootstrap.DefaultReleaseManifest, bootstrap.DefaultImageVersion = savedM, savedV })
	stamp, err := releasemanifest.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap.DefaultReleaseManifest, bootstrap.DefaultImageVersion = stamp, "v1.16.0"
	if got := describeReleaseManifest(bootstrap.StampedReleaseManifest()); strings.Fields(got)[0] != want {
		t.Fatalf("a stamped binary reports %q", got)
	}
	// Negative control: the same stamp in a dcctl of another release is refused.
	bootstrap.DefaultImageVersion = "v1.15.0"
	if got := describeReleaseManifest(bootstrap.StampedReleaseManifest()); !strings.HasPrefix(got, "INVALID") {
		t.Fatalf("another release's manifest reports %q", got)
	}
}
