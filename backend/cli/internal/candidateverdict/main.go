// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command candidateverdict checks the release workflow's phase receipts.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var requiredPhases = strings.Fields(`
	oci cli loadtest
	upgrade-up upgrade-baseline-images upgrade-egress upgrade-reviewroll-seed upgrade-roll upgrade-bulkroll
	upgrade-shadow-seed upgrade-shadow-verify upgrade-logins upgrade-target-images
	upgrade-verify upgrade-readsweep upgrade-tablesweep upgrade-controls upgrade-operator
	upgrade-infra upgrade-oldpods upgrade-executor upgrade-attrlock upgrade-attrguard
	upgrade-stringmetric upgrade-bulkchange upgrade-reviewroll upgrade-claims upgrade-claims-complete upgrade-complete
	v117-refusal intent dr dr-automation harborpulse ota x509 decoder ha sharelink tokceil
	bulk-nightly-kind bulk-nightly-gke deprecation-window migrations-pg16 migrations-pg17
	interrupted-upgrade held-replay signed-carry automation-carry instance-storage-rewrite
	provider-console claims-qualification harborpulse-2
`)

// oldWriterPhases run a baseline device-management pod beside the upgraded ones. The crossing from v1.18
// stops that area and moves its schema to its own login, so the rig skips them by name and records the
// baseline it installed. Beside a v2 baseline they must run.
var oldWriterPhases = []string{"upgrade-attrlock", "upgrade-attrguard", "upgrade-bulkchange"}

var skippedOnV1 = regexp.MustCompile(`^ skipped v1\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\n$`)

var sessionPattern = regexp.MustCompile(`^[1-9][0-9]*\.[1-9][0-9]* v2\.0\.0-rc\.(0|[1-9][0-9]*) [a-f0-9]{40}$`)

func verify(dir, session string) error {
	if !sessionPattern.MatchString(session) {
		return errors.New("invalid candidate session")
	}
	receipts := make(map[string]string)
	companions := make(map[string][][]byte)
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if entry.Name() == "provider-console.json" || entry.Name() == "claims-qualification.json" {
			phase := strings.TrimSuffix(entry.Name(), ".json")
			if !entry.Type().IsRegular() {
				return fmt.Errorf("the %s companion is not a regular file", phase)
			}
			data, err := os.ReadFile(path)
			companions[phase] = append(companions[phase], data)
			return err
		}
		if filepath.Ext(path) != ".receipt" {
			return nil
		}
		phase := strings.TrimSuffix(entry.Name(), ".receipt")
		if _, exists := receipts[phase]; exists {
			return fmt.Errorf("duplicate receipt for %s", phase)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("receipt for %s is not a regular file", phase)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		receipts[phase] = string(data)
		return nil
	})
	if err != nil {
		return err
	}
	var failures []error
	for _, phase := range requiredPhases {
		data, exists := receipts[phase]
		switch {
		case !exists:
			failures = append(failures, fmt.Errorf("missing receipt for %s", phase))
		case phase == "provider-console" || phase == "claims-qualification":
			if err := verifyCompanion(phase, data, session, companions[phase]); err != nil {
				failures = append(failures, err)
			}
		case slices.Contains(oldWriterPhases, phase) && strings.HasPrefix(data, session+" "+phase) &&
			skippedOnV1.MatchString(strings.TrimPrefix(data, session+" "+phase)):
		case data != session+" "+phase+" passed\n":
			failures = append(failures, fmt.Errorf("stale or unsuccessful receipt for %s", phase))
		}
	}
	return errors.Join(failures...)
}

var companionDigest = regexp.MustCompile(`^sha256:([0-9a-f]{64})$`)

// verifyCompanion accepts a digest-bearing receipt only with its companion: the
// receipt names the companion's digest, the companion is present exactly once and unchanged,
// and it is the record of this session. (The rig already judged its content in full.)
func verifyCompanion(phase, receipt, session string, companions [][]byte) error {
	stale := fmt.Errorf("stale or unsuccessful receipt for %s", phase)
	prefix := session + " " + phase + " passed "
	if !strings.HasPrefix(receipt, prefix) || !strings.HasSuffix(receipt, "\n") {
		return stale
	}
	match := companionDigest.FindStringSubmatch(strings.TrimSuffix(strings.TrimPrefix(receipt, prefix), "\n"))
	if match == nil {
		return stale
	}
	if len(companions) != 1 {
		return fmt.Errorf("%s companion is missing or duplicated (%d found)", phase, len(companions))
	}
	sum := sha256.Sum256(companions[0])
	if hex.EncodeToString(sum[:]) != match[1] {
		return fmt.Errorf("%s companion does not match its receipt", phase)
	}
	var doc struct{ Session string }
	if json.Unmarshal(companions[0], &doc) != nil || doc.Session != session {
		return fmt.Errorf("%s companion is not the record of this session", phase)
	}
	return nil
}

func verifyBridgeRefusal(instance string, status int, output string) error {
	if status == 0 {
		return errors.New("the candidate installer admitted the v1.17 fixture")
	}
	refusal := fmt.Sprintf("Instance %q has not completed v1.18. Finish that rollout before v2.0:", instance)
	if !strings.Contains(output, refusal) || !strings.Contains(output, "must pin an approved multi-platform index digest") {
		return errors.New("v1.17 fixture did not reach the live bridge image check")
	}
	return nil
}

// As in release-race-check, query the workflow and the specific attempt.
// A green ordinary release has a skipped candidate job on the same SHA.
func actionPages(endpoint string, dst any) error {
	cmd := exec.Command("gh", "api", "--paginate", "--slurp", "repos/{owner}/{repo}/actions/"+endpoint)
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

type releaseJob struct {
	SHA        string `json:"head_sha"`
	Name       string
	Status     string
	Conclusion string
	Steps      []struct{ Name, Conclusion string }
}

func (j releaseJob) accepted(sha string) bool {
	if j.Name != "candidate-verdict" || j.SHA != sha || j.Status != "completed" || j.Conclusion != "success" {
		return false
	}
	for _, step := range j.Steps {
		if step.Name == "Require every stamped candidate phase" && step.Conclusion == "success" {
			return true
		}
	}
	return false
}

func verifyFinal(sha string) error {
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha) {
		return errors.New("invalid final commit")
	}
	var pages []struct {
		Runs []struct {
			ID         int64
			Attempt    int    `json:"run_attempt"`
			SHA        string `json:"head_sha"`
			Tag        string `json:"head_branch"`
			Event      string
			Status     string
			Conclusion string
		} `json:"workflow_runs"`
	}
	if err := actionPages("workflows/release.yml/runs?per_page=100&head_sha="+sha, &pages); err != nil {
		return err
	}
	for _, page := range pages {
		for _, r := range page.Runs {
			session := fmt.Sprintf("%d.%d %s %s", r.ID, r.Attempt, r.Tag, r.SHA)
			if !sessionPattern.MatchString(session) || r.SHA != sha || r.Event != "push" || r.Status != "completed" || r.Conclusion != "success" {
				continue
			}
			var attempts []struct{ Jobs []releaseJob }
			if err := actionPages(fmt.Sprintf("runs/%d/attempts/%d/jobs?per_page=100", r.ID, r.Attempt), &attempts); err != nil {
				return err
			}
			for _, attempt := range attempts {
				for _, job := range attempt.Jobs {
					if job.accepted(sha) {
						fmt.Println("Accepted candidate", session)
						return nil
					}
				}
			}
		}
	}
	return fmt.Errorf("no successful v2.0.0 candidate verdict for %s", sha)
}

func run(args []string) error {
	if len(args) == 2 && args[0] == "final" {
		return verifyFinal(args[1])
	}
	if len(args) == 4 && args[0] == "bridge-refusal" {
		status, err := strconv.Atoi(args[2])
		if err != nil {
			return err
		}
		output, err := os.ReadFile(args[3])
		if err != nil {
			return err
		}
		return verifyBridgeRefusal(args[1], status, string(output))
	}
	if len(args) != 2 {
		return errors.New("usage: candidateverdict <receipt directory> <session>, final <commit> or bridge-refusal <instance> <exit status> <log>")
	}
	if err := verify(args[0], args[1]); err != nil {
		return err
	}
	fmt.Println("All stamped candidate receipts passed")
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
