// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"time"
)

const f6lWindowSeconds = 420

var (
	f6lSHA           = regexp.MustCompile(`^[0-9a-f]{40}$`)
	f6lImageDigest   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	f6lPreviousImage = regexp.MustCompile(`:v?1\.18\.(0|[1-9][0-9]*)$`)
)

type f6lRequest struct {
	Commit, RunID, Platform, Namespace, Context, Key string
	Image, ImageDigest, Previous, PreviousDigest     string
	MQTT, HTTP, DurationSeconds                      int
	IssuedUnix                                       int64
}

// Read the revision stamped by go build, including its dirty-tree marker.
// A supplied revision or a tag on a binary cannot establish its provenance.
func f6lRevision() (string, error) {
	if info, ok := debug.ReadBuildInfo(); ok {
		settings := make(map[string]string, len(info.Settings))
		for _, s := range info.Settings {
			settings[s.Key] = s.Value
		}
		if settings["vcs"] == "git" && settings["vcs.modified"] == "false" && f6lSHA.MatchString(settings["vcs.revision"]) {
			return settings["vcs.revision"], nil
		}
	}
	return "", fmt.Errorf("wrong build: apiprobe needs a clean git revision stamped by go build -buildvcs=true")
}

type f6lPod struct {
	UID, Image, ImageID        string
	Ready, Previous, Forwarded bool
	Restarts                   *int
}

type f6lSummary struct {
	Meta struct {
		Arm, Namespace, Context             string
		OfferedMQTT, OfferedHTTP, DurationS int
		WindowStartUnix                     int64
	}
	Verdict  struct{ Passed bool }
	Excluded json.RawMessage
	Metrics  map[string]float64
}

type f6lHarnessReport struct {
	StartedAt, FinishedAt time.Time
	Invariants            []struct {
		Name   string
		Passed bool
	}
}

func (h f6lHarnessReport) covers(issued, start, end time.Time, invariant string) bool {
	if h.StartedAt.Before(issued) || h.StartedAt.After(start) || h.FinishedAt.Before(end) {
		return false
	}
	found := false
	for _, check := range h.Invariants {
		if !check.Passed {
			return false
		}
		found = found || check.Name == invariant
	}
	return found
}

func f6lJudge(dir, expected, revision string, stdout io.Writer) error {
	var req f6lRequest
	requestBytes, err := os.ReadFile(expected)
	if err != nil {
		return failWith(exitMismatch, "missing run request: %w", err)
	}
	if err := json.Unmarshal(requestBytes, &req); err != nil {
		return failWith(exitMismatch, "invalid run request: %w", err)
	}
	if !f6lSHA.MatchString(req.Commit) || req.Commit != revision {
		return failWith(exitMismatch, "wrong build: judge revision %s, requested %s", revision, req.Commit)
	}
	if !validToken(req.RunID) || req.IssuedUnix <= 0 || req.Namespace == "" || req.Context == "" || req.Key == "" ||
		(req.Platform != "kind" && req.Platform != "gke") || req.MQTT <= 0 || req.HTTP < 0 || req.HTTP%5 != 0 || req.DurationSeconds != f6lWindowSeconds ||
		(req.Platform == "kind" && (req.MQTT != 1000 || req.HTTP != 500)) {
		return failWith(exitMismatch, "invalid run request: missing identity or invalid workload flags")
	}
	if req.Image == "" || req.Image == req.Previous || !f6lPreviousImage.MatchString(req.Previous) ||
		!f6lImageDigest.MatchString(req.ImageDigest) || !f6lImageDigest.MatchString(req.PreviousDigest) || req.ImageDigest == req.PreviousDigest {
		return failWith(exitMismatch, "invalid run request: need distinct candidate and v1.18 image digests")
	}
	var manifest map[string]string
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return failWith(exitMismatch, "incomplete evidence: %w", err)
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return failWith(exitMismatch, "invalid evidence manifest: %w", err)
	}
	if manifest["request"] != fmt.Sprintf("%x", sha256.Sum256(requestBytes)) {
		return failWith(exitMismatch, "stale or mismatched run request")
	}
	read := func(file string, dst any) error {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			return failWith(exitMismatch, "incomplete evidence: %w", err)
		}
		if manifest[file] != fmt.Sprintf("%x", sha256.Sum256(data)) {
			return failWith(exitMismatch, "evidence checksum mismatch: %s", file)
		}
		if err := json.Unmarshal(data, dst); err != nil {
			return failWith(exitMismatch, "invalid evidence %s: %w", file, err)
		}
		return nil
	}

	var overlap f6lCaps
	var snapshot struct {
		Token       string
		Complete    bool
		DeviceCount int
	}
	var run f6lRun
	for _, f := range []struct {
		file string
		dst  any
	}{
		{"overlap.json", &overlap}, {"snapshot.json", &snapshot}, {"change.json", &run},
	} {
		if err := read(f.file, f.dst); err != nil {
			return err
		}
	}
	if err := overlap.check(true); err != nil {
		return failWith(exitMismatch, "overlap: %w", err)
	}
	if snapshot.Token != req.RunID+"-snap" || !snapshot.Complete || snapshot.DeviceCount != f6lTargets {
		return failWith(exitMismatch, "stale or incomplete snapshot")
	}
	if run.Token != req.RunID || run.Key != req.Key || run.ContractDigest == "" ||
		run.MaxPostsPerSecond != f6lPostLimit || run.SettleDeadlineSeconds != f6lSettleSeconds {
		return failWith(exitMismatch, "stale change or mismatched posting flags")
	}
	var writers map[string]f6lPod
	for _, stage := range []string{"pods-overlap", "converged", "finished"} {
		var pods []f6lPod
		if err := read(stage+".json", &pods); err != nil {
			return err
		}
		current, err := req.checkPods(pods, stage == "pods-overlap")
		if err != nil {
			return failWith(exitMismatch, "%s: %w", stage, err)
		}
		if writers != nil && !maps.EqualFunc(writers, current, func(a, b f6lPod) bool {
			return a.Forwarded == b.Forwarded && *a.Restarts == *b.Restarts
		}) {
			return failWith(exitMismatch, "%s: writer pods changed or restarted", stage)
		}
		writers = current
	}

	issued := time.Unix(req.IssuedUnix, 0)
	var base, load f6lReport
	for i, side := range []string{"baseline", "treatment"} {
		var sum f6lSummary
		if err := read(side+"/summary.json", &sum); err != nil {
			return err
		}
		m := sum.Meta
		if !sum.Verdict.Passed || string(sum.Excluded) != "null" || m.Arm != side ||
			m.Namespace != req.Namespace || m.Context != req.Context || m.OfferedMQTT != req.MQTT || m.OfferedHTTP != req.HTTP ||
			m.DurationS != req.DurationSeconds || sum.Metrics["rate.achieved_eps"] < 0.97*(float64(req.MQTT)+float64(req.HTTP)) {
			return failWith(exitMismatch, "%s: invalid ingest summary or mismatched workload flags", side)
		}
		start := time.Unix(m.WindowStartUnix, 0)
		// m.DurationS was checked equal to req.DurationSeconds, which must be f6lWindowSeconds.
		end := start.Add(f6lWindowSeconds * time.Second)
		if start.Before(issued) || (i == 1 && (run.StartedAt.Before(start) || run.PostedAt.After(end) || !run.PostedAt.After(run.StartedAt))) {
			return failWith(exitMismatch, "%s: stale window or dispatch outside treatment", side)
		}
		report := []*f6lReport{&base, &load}[i]
		if err := read(side+"/raw/report-mqtt.json", report); err != nil {
			return err
		}
		if !report.covers(issued, start, end, "puback-durability") || (i == 1 && load.StartedAt.Before(base.FinishedAt)) {
			return failWith(exitMismatch, "%s: stale, partial or mismatched MQTT report", side)
		}
		if req.HTTP > 0 {
			var http f6lHarnessReport
			if err := read(side+"/raw/report-http.json", &http); err != nil {
				return err
			}
			if !http.covers(issued, start, end, "ingest-identity") {
				return failWith(exitMismatch, "%s: stale, partial or mismatched HTTP report", side)
			}
		}
	}
	if err := run.judge(base, load, req.MQTT); err != nil {
		return failWith(exitMismatch, "%w", err)
	}
	return json.NewEncoder(stdout).Encode(map[string]any{
		"verdict": "PASS", "request": req, "change": run, "committedPerSecond": float64(run.Committed) / run.PostNS.Seconds(),
		"baseline": base, "treatment": load,
	})
}

func (req f6lRequest) checkPods(pods []f6lPod, overlap bool) (map[string]f6lPod, error) {
	writers := make(map[string]f6lPod)
	seen := make(map[string]bool)
	var previous, forwarded int
	for _, p := range pods {
		if p.UID == "" || seen[p.UID] || !p.Ready || p.Restarts == nil || *p.Restarts < 0 {
			return nil, fmt.Errorf("incomplete or unready writer pod evidence")
		}
		seen[p.UID] = true
		image, digest := req.Image, req.ImageDigest
		if p.Previous {
			image, digest = req.Previous, req.PreviousDigest
			previous++
			if p.Forwarded {
				return nil, fmt.Errorf("wrong build: port-forward targeted previous writer")
			}
		} else {
			writers[p.UID] = p
			if p.Forwarded {
				forwarded++
			}
		}
		// CRI may report a bare digest, repository@digest, or scheme://digest.
		got := p.ImageID[strings.LastIndexAny(p.ImageID, "@/")+1:]
		if p.Image != image || got != digest {
			return nil, fmt.Errorf("wrong build: pod %s ran %s (%s), expected %s (%s)", p.UID, p.Image, p.ImageID, image, digest)
		}
	}
	if forwarded != 1 || (overlap && previous != 1) || (!overlap && previous != 0) {
		return nil, fmt.Errorf("incomplete writer overlap or convergence evidence")
	}
	return writers, nil
}
