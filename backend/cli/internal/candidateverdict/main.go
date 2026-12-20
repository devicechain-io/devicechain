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
	snapshot-roll interrupted-upgrade held-replay signed-carry automation-carry instance-storage-rewrite
	provider-console
`)

var sessionPattern = regexp.MustCompile(`^[1-9][0-9]*\.[1-9][0-9]* v2\.0\.0-rc\.(0|[1-9][0-9]*) [a-f0-9]{40}$`)

func verify(dir, session string) error {
	if !sessionPattern.MatchString(session) {
		return errors.New("invalid candidate session")
	}
	receipts := make(map[string]string)
	var companions [][]byte
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if entry.Name() == providerCompanion {
			// The companion is the evidence the provider-console receipt names by digest.
			if !entry.Type().IsRegular() {
				return errors.New("the provider-console companion is not a regular file")
			}
			data, err := os.ReadFile(path)
			companions = append(companions, data)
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
		case phase == "provider-console":
			if err := verifyProviderConsole(data, session, companions); err != nil {
				failures = append(failures, err)
			}
		case data != session+" "+phase+" passed\n":
			failures = append(failures, fmt.Errorf("stale or unsuccessful receipt for %s", phase))
		}
	}
	return errors.Join(failures...)
}

// providerCompanion is the file the provider-console rig writes beside its receipt.
const providerCompanion = "provider-console.json"

var companionDigest = regexp.MustCompile(`^sha256:([0-9a-f]{64})$`)

// verifyProviderConsole accepts the provider-console receipt only with its companion: the
// receipt names the companion's digest, the companion is present exactly once and unchanged,
// and it is the record of this session. (The rig already judged its content in full.)
func verifyProviderConsole(receipt, session string, companions [][]byte) error {
	stale := errors.New("stale or unsuccessful receipt for provider-console")
	prefix := session + " provider-console passed "
	if !strings.HasPrefix(receipt, prefix) || !strings.HasSuffix(receipt, "\n") {
		return stale
	}
	match := companionDigest.FindStringSubmatch(strings.TrimSuffix(strings.TrimPrefix(receipt, prefix), "\n"))
	if match == nil {
		return stale
	}
	if len(companions) != 1 {
		return fmt.Errorf("provider-console companion is missing or duplicated (%d found)", len(companions))
	}
	sum := sha256.Sum256(companions[0])
	if hex.EncodeToString(sum[:]) != match[1] {
		return errors.New("provider-console companion does not match its receipt")
	}
	var doc struct{ Session string }
	if json.Unmarshal(companions[0], &doc) != nil || doc.Session != session {
		return errors.New("provider-console companion is not the record of this session")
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
