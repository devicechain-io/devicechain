// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

type chartCase struct {
	Name  string   `json:"name"`
	Text  string   `json:"text"`
	Retry bool     `json:"retry"`
	Hosts []string `json:"hosts"`
}

// The same file pins the CI shim (hack/test-ci-downloads.py), so the two rules cannot drift apart.
func loadChartCases(t *testing.T) []chartCase {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "hack", "testdata", "chart-download-errors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []chartCase
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) < 10 {
		t.Fatalf("read %d cases: %v", len(cases), err)
	}
	return cases
}

func TestChartDownloadRuleMatchesTheSharedCases(t *testing.T) {
	retried := 0
	for _, c := range loadChartCases(t) {
		hosts, ok := chartDownloadHosts(c.Text)
		if ok != c.Retry {
			t.Errorf("%s: retry = %v, want %v", c.Name, ok, c.Retry)
		}
		if c.Retry {
			retried++
			if !reflect.DeepEqual(hosts, c.Hosts) {
				t.Errorf("%s: hosts = %v, want %v", c.Name, hosts, c.Hosts)
			}
		}
	}
	if retried == 0 {
		t.Fatal("no shared case is retried, so the rule was never shown to say yes")
	}
}

type chartHarness struct {
	calls  int
	waits  []time.Duration
	said   []string
	clock  time.Time
	step   time.Duration // the time each attempt takes on the fake clock
	errs   []error       // one per attempt; the last repeats
	cancel context.CancelFunc
}

func (h *chartHarness) run(ctx context.Context) error {
	return retryChartDownload(ctx,
		func() error {
			i := h.calls
			if i >= len(h.errs) {
				i = len(h.errs) - 1
			}
			h.calls++
			h.clock = h.clock.Add(h.step)
			return h.errs[i]
		},
		func(s string) { h.said = append(h.said, s) },
		func(ctx context.Context, d time.Duration) error {
			h.waits = append(h.waits, d)
			h.clock = h.clock.Add(d)
			if h.cancel != nil {
				h.cancel()
			}
			return ctx.Err()
		},
		func() time.Time { return h.clock },
		func() string { return "ADVICE" })
}

const natsReset = `exit status 1

Error: Get "https://github.com/nats-io/k8s/releases/download/nats-2.15.1/nats-2.15.1.tgz": read tcp 10.1.0.241:52210->140.82.114.3:443: read: connection reset by peer`

func TestAChartDownloadRecoversOnTheSecondAttempt(t *testing.T) {
	h := &chartHarness{clock: time.Unix(0, 0), errs: []error{errors.New(natsReset), nil}}
	if err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.calls != 2 || !reflect.DeepEqual(h.waits, []time.Duration{5 * time.Second}) {
		t.Fatalf("calls %d waits %v", h.calls, h.waits)
	}
	if len(h.said) != 1 || !strings.Contains(h.said[0], "github.com") || !strings.Contains(h.said[0], "attempt 2 of 3") {
		t.Fatalf("one plain line naming the host expected, got %q", h.said)
	}
}

func TestOtherFailuresAreNeverRepeated(t *testing.T) {
	for name, msg := range map[string]string{
		"mixed errors":      natsReset + "\n\nError: Unsupported argument",
		"a checksum error":  `Error: Get "https://github.com/x/nats-2.15.1.tgz": checksum mismatch after connection reset`,
		"a template error":  "Error: Invalid template",
		"a cluster refusal": `Error: pods is forbidden`,
	} {
		h := &chartHarness{clock: time.Unix(0, 0), errs: []error{errors.New(msg)}}
		err := h.run(context.Background())
		var cd *chartDownloadError
		if err == nil || errors.As(err, &cd) || h.calls != 1 || len(h.waits) != 0 || len(h.said) != 0 {
			t.Errorf("%s: err %v calls %d waits %v said %v", name, err, h.calls, h.waits, h.said)
		}
	}
}

func TestTheRetryLimitsHold(t *testing.T) {
	// Attempts: three, with the two waits between them.
	h := &chartHarness{clock: time.Unix(0, 0), errs: []error{errors.New(natsReset)}}
	err := h.run(context.Background())
	var cd *chartDownloadError
	if !errors.As(err, &cd) || cd.attempts != 3 || h.calls != 3 ||
		!reflect.DeepEqual(h.waits, []time.Duration{5 * time.Second, 15 * time.Second}) {
		t.Fatalf("err %v calls %d waits %v", err, h.calls, h.waits)
	}
	for _, want := range []string{"github.com", "3 attempts", "ADVICE", "connection reset by peer"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("final error lacks %q: %s", want, err)
		}
	}
	// The window: attempts that each take 9 minutes leave room for one repeat, not two.
	h = &chartHarness{clock: time.Unix(0, 0), step: 9 * time.Minute, errs: []error{errors.New(natsReset)}}
	err = h.run(context.Background())
	if !errors.As(err, &cd) || h.calls != 2 || cd.attempts != 2 {
		t.Fatalf("the window did not stop the repeats: err %v calls %d", err, h.calls)
	}
	// An interrupt during the wait ends the sequence at once.
	ctx, cancel := context.WithCancel(context.Background())
	h = &chartHarness{clock: time.Unix(0, 0), errs: []error{errors.New(natsReset)}, cancel: cancel}
	if err := h.run(ctx); !errors.Is(err, context.Canceled) || h.calls != 1 {
		t.Fatalf("err %v calls %d", err, h.calls)
	}
}

func TestChartDownloadAdviceClaimsOnlyWhatIsShown(t *testing.T) {
	install := &installRun{stages: &installStages}
	if got := install.chartDownloadAdvice(); !strings.Contains(got, "dcctl install") || !strings.Contains(got, "again") {
		t.Errorf("install: %q", got)
	}
	boot := &installRun{stages: &bootstrapStages, step: "bootstrap.apply-infra"}
	got := boot.chartDownloadAdvice()
	if !strings.Contains(got, "bootstrap.apply-infra") || strings.Contains(strings.ToLower(got), "again") || strings.Contains(strings.ToLower(got), "safe") {
		t.Errorf("a recovery bootstrap names the step and claims nothing: %q", got)
	}
	if got := (*installRun)(nil).chartDownloadAdvice(); got != "" {
		t.Errorf("upgrade (no engine run) claims nothing: %q", got)
	}
}

// Through the real runner: a fake tofu whose first apply fails on a chart download and whose
// second succeeds, then one whose failure is not a download. POSIX only, like its neighbours.
func TestApplyRepeatsOnlyAFailedChartDownload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX fake tofu")
	}
	testKube(t)
	waited := 0
	old := chartDownloadSleep
	chartDownloadSleep = func(context.Context, time.Duration) error { waited++; return nil }
	t.Cleanup(func() { chartDownloadSleep = old })
	for _, tc := range []struct {
		name, stderr string
		wantErr      bool
		wantApplies  int
	}{
		{"a chart download that resets then works", natsReset, false, 2},
		{"a failure that is not a download", "Error: Unsupported argument", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			waited = 0
			dir := t.TempDir()
			bin := filepath.Join(dir, "tofu")
			script := `#!/bin/sh
case "$1" in
  version) echo '{"terraform_version":"1.8.0","platform":"linux_amd64"}' ;;
  apply)
    n=$(cat "$0.count" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$0.count"
    if [ "$n" -eq 1 ] || [ -n "$ALWAYS_FAIL" ]; then cat "$0.err" >&2; exit 1; fi ;;
  *) exit 1 ;;
esac
`
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(bin+".err", []byte(tc.stderr+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			tf, err := newTofuExec(dir, bin, "")
			if err != nil {
				t.Fatal(err)
			}
			err = tf.Apply(context.Background())
			if (err != nil) != tc.wantErr {
				t.Fatalf("err %v", err)
			}
			raw, _ := os.ReadFile(bin + ".count")
			if got := strings.TrimSpace(string(raw)); got != strconv.Itoa(tc.wantApplies) {
				t.Fatalf("applies = %s, want %d", got, tc.wantApplies)
			}
			if tc.wantErr && waited != 0 {
				t.Fatalf("waited %d times before a final failure", waited)
			}
		})
	}
}
