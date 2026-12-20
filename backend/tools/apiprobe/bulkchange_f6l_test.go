// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
)

func TestF6LGate(t *testing.T) {
	// One nanosecond below the strict seal limit and the last passing
	// nanosecond at 300/s. The latency limit is inclusive.
	good := f6lRun{Token: "one", Targets: f6lTargets, Committed: f6lTargets, SealNS: time.Minute - 1, PostNS: time.Second * f6lTargets / 300}
	var base f6lReport
	if err := json.Unmarshal([]byte(`{"tenant":"mqtt","transport":{"qos":1},"drive":{"targetRatePerSec":1000,"holdSeconds":600,"pubacked":600000,"ackLatency":{"count":600000,"p99Ms":100}}}`), &base); err != nil {
		t.Fatal(err)
	}
	load := base
	load.Drive.AckLatency.P99Ms = 110
	if err := good.judge(base, load, 1000); err != nil {
		t.Fatal(err)
	}
	// Start each plant from the same passing pair. Require its own judge
	// to turn red, so an unrelated failure never counts as a kill.
	for _, tc := range []struct {
		name, reason string
		plant        func(*f6lRun, *f6lReport)
	}{
		{"slow-planning", "seal time", func(r *f6lRun, _ *f6lReport) { r.SealNS++ }},
		{"inflated-attempts", "committed posts", func(r *f6lRun, _ *f6lReport) { r.PostNS++ }},
		{"uncommitted", "committed posts", func(r *f6lRun, _ *f6lReport) { r.Committed-- }},
		{"missing-targets", "missing targets", func(r *f6lRun, _ *f6lReport) { r.Targets-- }},
		{"latency-regression", "PUBACK regression", func(_ *f6lRun, p *f6lReport) { p.Drive.AckLatency.P99Ms = 110.01 }},
		{"missing-samples", "missing PUBACK", func(_ *f6lRun, p *f6lReport) { p.Drive.AckLatency.Count = 0 }},
		{"partial-samples", "missing PUBACK", func(_ *f6lRun, p *f6lReport) { p.Drive.AckLatency.Count-- }},
		{"wrong-profile", "unmatched", func(_ *f6lRun, p *f6lReport) { p.Drive.TargetRatePerSec-- }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := good, load
			tc.plant(&r, &p)
			if err := r.judge(base, p, 1000); err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("want %s, got %v", tc.reason, err)
			}
		})
	}
}

func TestF6LEvidence(t *testing.T) {
	commit := strings.Repeat("a", 40)
	candidate, previous := "sha256:"+strings.Repeat("b", 64), "sha256:"+strings.Repeat("c", 64)
	request := fmt.Sprintf(`{"commit":%q,"runID":"fresh","platform":"kind","context":"kind-f6l","namespace":"dci-perf","key":"mode",
		"image":"dm:new","imageDigest":%q,"previous":"dm:v1.18.3","previousDigest":%q,
		"mqtt":1000,"http":500,"durationSeconds":420,"issuedUnix":1}`, commit, candidate, previous)
	change := `{"Token":"fresh","Targets":100000,"Committed":100000,"SealNS":59999999999,"PostNS":333333333333,
		"Key":"mode","ContractDigest":"sealed","MaxPostsPerSecond":400,"SettleDeadlineSeconds":3600,
		"StartedAt":"1970-01-01T00:13:21Z","PostedAt":"1970-01-01T00:20:00Z"}`
	writers := fmt.Sprintf(`{"uid":"new","image":"dm:new","imageID":"ghcr.io/dc/dm@%s","ready":true,"restarts":0,"forwarded":true}`, candidate)
	old := fmt.Sprintf(`{"uid":"old","image":"dm:v1.18.3","imageID":"containerd://%s","ready":true,"restarts":0,"previous":true}`, previous)
	files := map[string]string{
		"overlap.json":      `{"startActivated":false}`,
		"snapshot.json":     `{"token":"fresh-snap","complete":true,"deviceCount":100000}`,
		"change.json":       change,
		"pods-overlap.json": "[" + writers + "," + old + "]",
		"converged.json":    "[" + writers + "]",
		"finished.json":     "[" + writers + "]",
	}
	for _, arm := range []struct {
		name                    string
		window, start, end, p99 int
	}{{"baseline", 100, 10, 660, 100}, {"treatment", 800, 700, 1350, 110}} {
		files[arm.name+"/summary.json"] = fmt.Sprintf(`{"meta":{"arm":%q,"namespace":"dci-perf","context":"kind-f6l",
			"offeredMqtt":1000,"offeredHttp":500,"durationS":420,"windowStartUnix":%d},
			"verdict":{"passed":true},"excluded":null,"metrics":{"rate.achieved_eps":1455}}`, arm.name, arm.window)
		times := fmt.Sprintf(`"startedAt":%q,"finishedAt":%q`, time.Unix(int64(arm.start), 0).UTC().Format(time.RFC3339), time.Unix(int64(arm.end), 0).UTC().Format(time.RFC3339))
		files[arm.name+"/raw/report-mqtt.json"] = fmt.Sprintf(`{%s,"invariants":[{"name":"puback-durability","passed":true}],
			"tenant":"mqtt","transport":{"qos":1},"drive":{"targetRatePerSec":1000,"holdSeconds":600,
			"pubacked":600000,"ackLatency":{"count":600000,"p99Ms":%d}}}`, times, arm.p99)
		files[arm.name+"/raw/report-http.json"] = fmt.Sprintf(`{%s,"invariants":[{"name":"ingest-identity","passed":true}]}`, times)
	}
	for _, tc := range []struct {
		name, reason, file, old, new string
		alterAfterSeal               bool
	}{
		{name: "clean"},
		{name: "old baseline", reason: "invalid run request", file: "request", old: "v1.18.3", new: "v1.16.0"},
		{name: "slow", reason: "committed posts", file: "change.json", old: "333333333333", new: "334000000000"},
		{name: "wrong candidate", reason: "wrong build", file: "converged.json", old: candidate, new: previous},
		{name: "wrong previous", reason: "wrong build", file: "pods-overlap.json", old: previous, new: candidate},
		{name: "wrong revision", reason: "wrong build", file: "revision", old: commit, new: strings.Repeat("d", 40)},
		{name: "replayed bundle", reason: "stale or mismatched run request", file: "request", old: "fresh", new: "another", alterAfterSeal: true},
		{name: "stale snapshot", reason: "stale or incomplete snapshot", file: "snapshot.json", old: "fresh-snap", new: "stale-snap"},
		{name: "stale dispatch", reason: "stale change", file: "change.json", old: "fresh", new: "stale"},
		{name: "posting flags", reason: "mismatched posting flags", file: "change.json", old: "\"MaxPostsPerSecond\":400", new: "\"MaxPostsPerSecond\":500"},
		{name: "missing overlap", reason: "overlap:", file: "overlap.json", old: "false", new: "null"},
		{name: "restart", reason: "writer pods changed or restarted", file: "finished.json", old: "\"restarts\":0", new: "\"restarts\":1"},
		{name: "outside window", reason: "dispatch outside treatment", file: "change.json", old: "00:20:00Z", new: "00:21:00Z"},
		{name: "HTTP flags", reason: "mismatched workload flags", file: "baseline/summary.json", old: "\"offeredHttp\":500", new: "\"offeredHttp\":505"},
		{name: "low ingest", reason: "invalid ingest summary", file: "baseline/summary.json", old: "1455", new: "1454.9"},
		{name: "missing raw HTTP", reason: "incomplete evidence", file: "baseline/raw/report-http.json"},
		{name: "missing durability", reason: "partial or mismatched MQTT", file: "baseline/raw/report-mqtt.json", old: "puback-durability", new: "load-offered"},
		{name: "crossed arms", reason: "stale, partial or mismatched MQTT", file: "treatment/raw/report-mqtt.json", old: files["treatment/raw/report-mqtt.json"], new: files["baseline/raw/report-mqtt.json"]},
		{name: "stale but matching MQTT window", reason: "stale, partial or mismatched MQTT", file: "baseline/raw/report-mqtt.json", old: "00:00:10Z", new: "00:00:00Z"},
		{name: "spliced raw result", reason: "evidence checksum mismatch", file: "treatment/raw/report-mqtt.json", old: "110", new: "109", alterAfterSeal: true},
		{name: "partial manifest", reason: "evidence checksum mismatch", file: "manifest.json", old: "overlap.json", new: "old-overlap.json", alterAfterSeal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir, expected := filepath.Join(root, "evidence"), filepath.Join(root, "request.json")
			bundle, req, rev := maps.Clone(files), request, commit
			plant := func() {
				switch tc.file {
				case "":
				case "request":
					req = strings.ReplaceAll(req, tc.old, tc.new)
				case "revision":
					rev = tc.new
				default:
					if tc.old == "" {
						delete(bundle, tc.file)
					} else if !strings.Contains(bundle[tc.file], tc.old) {
						t.Fatalf("plant did not match %s", tc.file)
					} else {
						bundle[tc.file] = strings.Replace(bundle[tc.file], tc.old, tc.new, 1)
					}
				}
			}
			if !tc.alterAfterSeal {
				plant()
			}
			manifest := map[string]string{"request": fmt.Sprintf("%x", sha256.Sum256([]byte(req)))}
			for file, body := range bundle {
				manifest[file] = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
			}
			body, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			bundle["manifest.json"] = string(body)
			if tc.alterAfterSeal {
				plant()
			}
			for file, body := range bundle {
				path := filepath.Join(dir, file)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(expected, []byte(req), 0o600); err != nil {
				t.Fatal(err)
			}
			var verdict bytes.Buffer
			err = f6lJudge(dir, expected, rev, &verdict)
			if tc.reason == "" {
				if err != nil || !strings.Contains(verdict.String(), `"verdict":"PASS"`) {
					t.Fatalf("expected a green verdict, got %v, %s", err, &verdict)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.reason) || verdict.Len() != 0 {
				t.Fatalf("want rejection %q, got %v, %s", tc.reason, err, &verdict)
			}
		})
	}
	t.Run("missing request flags fail before opening session", func(t *testing.T) {
		if err := bcF6L(t.Context(), []string{"--phase", "judge", "--dir", t.TempDir()}, io.Discard); err == nil || !strings.Contains(err.Error(), "requires --dir and --expect") {
			t.Fatalf("want missing request, got %v", err)
		}
	})
}

func TestF6LCommitted(t *testing.T) {
	targets := make([]string, f6lTargets)
	lines := make([]bcLine, len(targets))
	revision := int64(2)
	for i := range lines {
		targets[i] = fmt.Sprint(i)
		lines[i] = bcLine{Ordinal: i + 1, TargetToken: &targets[i], Posting: "POSTED", PostedRevision: &revision}
	}
	if n, err := f6lCommitted(targets, lines); err != nil || n != f6lTargets {
		t.Fatalf("clean: %d, %v", n, err)
	}
	for _, plant := range []func(*bcLine){
		func(l *bcLine) { l.Posting = "DISPATCHING" },
		func(l *bcLine) { l.PostedRevision = nil },
		func(l *bcLine) { l.TargetToken = sp("replacement") },
		func(l *bcLine) { *l = lines[1] },
	} {
		original := lines[0]
		plant(&lines[0])
		if _, err := f6lCommitted(targets, lines); err == nil {
			t.Fatalf("counted %+v as a successful commit", lines[0])
		}
		lines[0] = original
	}
}

func TestF6LActivation(t *testing.T) {
	var c f6lCaps
	if c.check(true) == nil || c.check(false) == nil {
		t.Fatal("missing evidence accepted")
	}
	c.SnapshotPlanCapabilities = ledger.SnapshotPlanCapabilities{
		ContractVersion: 2, DriverProtocol: 2, MaxTargets: f6lTargets,
		SupportedKinds: []string{"config.set"}, MaxKeys: ledger.MaxSnapshotKeys, MaxIntentBytes: ledger.MaxIntentBytes,
	}
	for _, active := range []bool{false, true} {
		if err := json.Unmarshal(fmt.Appendf(nil, `{"startActivated":%t}`, active), &c); err != nil {
			t.Fatal(err)
		}
		if c.check(active) == nil || c.check(!active) != nil {
			t.Fatalf("wrong verdict with activation %t", active)
		}
	}
	c.MaxTargets = 256
	if c.check(false) == nil {
		t.Fatal("accepted dormant cap")
	}
}
