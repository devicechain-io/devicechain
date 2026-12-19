// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// A Helm chart that cannot be downloaded because the network between this machine and the
// chart host failed is the one OpenTofu failure dcctl repeats by itself. The helm provider
// reads every chart (and its repository index) on each plan and apply and caches nothing,
// so a short outage at a chart host stops an install, an upgrade or a recovery however
// healthy the cluster is. Waiting a few seconds and asking again is what the operator
// would do.
//
// 🔴 IT MUST NOT MATCH ANYTHING ELSE, and the rule is deliberately narrow. A retry that
// swallows a genuine failure is worse than the outage it was written for, so a failed
// apply is repeated only when EVERY error in its output is a chart download failing on
// the network: one other error beside it (a template, a checksum, a cluster or a
// permission error) leaves the failure final, and so does any cause that is not plainly
// a network one. An unrecognised wording is never retried.
//
// The same rule is applied to the CI shim (hack/ci-tofu.sh); both are pinned by
// hack/testdata/chart-download-errors.json.

const (
	// chartDownloadAttempts counts the first try.
	chartDownloadAttempts = 3
	// chartDownloadWindow bounds the whole sequence, measured from the first attempt's
	// start: past it a failure is final however many attempts are left.
	chartDownloadWindow = 10 * time.Minute
)

// chartDownloadWaits is the wait after the first and the second failed attempt.
var chartDownloadWaits = [chartDownloadAttempts - 1]time.Duration{5 * time.Second, 15 * time.Second}

var (
	// An error headline, as OpenTofu prints it plainly and as the -json observer appends it.
	errorHeadline = regexp.MustCompile(`(?m)^Error: (.*?)\r?$`)
	// `Get "<url>": <cause>` is the Go HTTP client's wording; the provider adds nothing to it.
	chartGetFailure = regexp.MustCompile(`^(?:could not download chart: )?(?:looks like "[^"]*" is not a valid chart repository or cannot be reached: )?Get "(https?://[^"\s]+)": (.+)$`)
	// A causes list that is plainly the network, and none of the causes that are a verdict.
	networkCause = regexp.MustCompile(`(?i)connection (reset|refused|timed out)|i/o timeout|timeout|deadline exceeded|unexpected eof|: eof$|^eof$|no such host|server misbehaving|temporary failure|network is unreachable|broken pipe|tls handshake|http2: .*(goaway|stream error)`)
	finalCause   = regexp.MustCompile(`(?i)x509|certificate|tls: (failed|bad)|unauthorized|forbidden|not found|checksum|digest|signature|\b40[0-9]\b`)
)

// chartDownloadHosts returns the chart hosts msg names and true when every error in msg is
// a chart download failing on the network.
func chartDownloadHosts(msg string) ([]string, bool) {
	if strings.Contains(msg, "more diagnostics omitted") {
		return nil, false
	}
	heads := errorHeadline.FindAllStringSubmatch(msg, -1)
	if len(heads) == 0 {
		return nil, false
	}
	var hosts []string
	seen := map[string]bool{}
	for _, h := range heads {
		m := chartGetFailure.FindStringSubmatch(strings.TrimSpace(h[1]))
		if m == nil {
			return nil, false
		}
		u, err := url.Parse(m[1])
		if err != nil || u.Hostname() == "" {
			return nil, false
		}
		if !strings.HasSuffix(u.Path, ".tgz") && !strings.HasSuffix(u.Path, "/index.yaml") {
			return nil, false
		}
		if finalCause.MatchString(m[2]) || !networkCause.MatchString(m[2]) {
			return nil, false
		}
		if !seen[u.Hostname()] {
			seen[u.Hostname()] = true
			hosts = append(hosts, u.Hostname())
		}
	}
	return hosts, true
}

// chartDownloadError is what the retry returns when it gave up: the last attempt's error,
// kept for errors.Is/As and for the operator, with the host named.
type chartDownloadError struct {
	err      error
	hosts    []string
	attempts int
	advice   string
}

func (e *chartDownloadError) Unwrap() error { return e.err }

func (e *chartDownloadError) Error() string {
	text := fmt.Sprintf("%v\n\ndcctl could not download a Helm chart from %s after %d attempts: the network between "+
		"this machine and that host failed each time, which is not a problem with the instance or the cluster.",
		e.err, strings.Join(e.hosts, ", "), e.attempts)
	if e.advice != "" {
		text += " " + e.advice
	}
	return text
}

// retryChartDownload runs attempt, repeating it only for a chart download that failed on the
// network. say prints one plain line per retry; wait sleeps (and returns early with the
// context's error); now is the clock; advice is the sentence the final error closes with.
func retryChartDownload(ctx context.Context, attempt func() error, say func(string), wait func(context.Context, time.Duration) error,
	now func() time.Time, advice func() string) error {
	started := now()
	for n := 1; ; n++ {
		err := attempt()
		if err == nil {
			return nil
		}
		hosts, ok := chartDownloadHosts(err.Error())
		if !ok || ctx.Err() != nil {
			return err
		}
		if n >= chartDownloadAttempts || now().Sub(started)+chartDownloadWaits[n-1] > chartDownloadWindow {
			return &chartDownloadError{err: err, hosts: hosts, attempts: n, advice: advice()}
		}
		say(fmt.Sprintf("could not download a chart from %s (%s); trying again in %s (attempt %d of %d)",
			strings.Join(hosts, ", "), chartDownloadCause(err.Error()), chartDownloadWaits[n-1], n+1, chartDownloadAttempts))
		if werr := wait(ctx, chartDownloadWaits[n-1]); werr != nil {
			return errors.Join(err, werr)
		}
	}
}

// chartDownloadCause is the network cause of the first failure, short enough for one line.
func chartDownloadCause(msg string) string {
	m := errorHeadline.FindStringSubmatch(msg)
	if m == nil {
		return "network error"
	}
	g := chartGetFailure.FindStringSubmatch(strings.TrimSpace(m[1]))
	if g == nil {
		return "network error"
	}
	cause := g[2]
	if i := strings.LastIndex(cause, ": "); i >= 0 {
		cause = cause[i+2:]
	}
	if len(cause) > 80 {
		cause = cause[:80]
	}
	return cause
}

// chartDownloadSleep is how the retry waits; a test swaps it for one that does not.
var chartDownloadSleep = sleepContext

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// chartDownloadAdvice is the closing sentence of a chart-download failure, and it says only what a
// test or a rig has shown.
//
//   - install: the re-run rig (hack/tofu-rerun-rig.sh) shows a `dcctl install` that failed partway
//     recovers when run again, so the sentence says to run it again.
//   - recovery bootstrap: it names the step that failed and claims NOTHING about repeating it. No test
//     or rig yet interrupts a recovery and repeats it; when one does, the claim can be made here.
//   - upgrade, and anything that runs no engine: nothing. No test or rig interrupts an upgrade and
//     repeats it, so there is no claim to make.
func (r *installRun) chartDownloadAdvice() string {
	if r == nil || r.stages == nil {
		return ""
	}
	switch r.stages.name {
	case "install":
		return "Run the same `dcctl install` command again once that host is reachable; an install that stopped partway picks up from there."
	case "bootstrap":
		r.mu.Lock()
		step := r.step
		r.mu.Unlock()
		if step == "" {
			return ""
		}
		return fmt.Sprintf("The bootstrap step that failed was %s.", step)
	}
	return ""
}
