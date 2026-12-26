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
	deprecation-window migrations-pg16 migrations-pg17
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
	if err := rc4.accept(sha); err != nil {
		return fmt.Errorf("no successful v2.0.0 candidate verdict for %s, and the one-time exception does not apply: %w", sha, err)
	}
	return nil
}

// failedCandidate is one candidate run whose failures a final release may carry.
type failedCandidate struct {
	run    int64
	tag    string
	sha    string
	failed []string // every job that neither succeeded nor was skipped, sorted
	paths  []string // every file that may differ between the candidate and the final commit
}

// rc4 is a one-time exception for v2.0.0, approved by the maintainer. The first attempt of the
// v2.0.0-rc.4 run failed in two rigs, and candidate-verdict failed because they did:
//   - dr-automation: a fault in the restore drill's own check, not in the product. The drill
//     expected an hour marker that the backfill moves on once that hour begins, so a run that
//     crossed a full hour failed with everything restored. The fix is in the two drdrill files.
//   - harborpulse: the check expects each command and configuration line sent while a hold is in
//     force to be recorded in SHADOW as one the hold would refuse. On the published rc.4 build a
//     pull within about a second of its command moving to HELD can record another reason, and a
//     line whose hold cannot be read in time is recorded as UNKNOWN. In full days on that build
//     each of the two turned this check red alone, with every other check green. SHADOW stops
//     nothing: the commands were still delivered and the lines still posted. Which of the two
//     failed the candidate cannot be known, because its log did not keep the decision.
//
// Nothing that ships may differ from the tested commit, so the final commit may change only the
// drill tool and this check.
var rc4 = failedCandidate{
	run: 51958123029,
	tag: "v2.0.0-rc.4",
	sha: "188d905e5ac0ce1ecd9cd52c017da8772ddc2280",
	failed: []string{
		"candidate-rigs (dr-automation)",
		"candidate-rigs (harborpulse)",
		"candidate-verdict",
	},
	paths: []string{
		"backend/cli/internal/candidateverdict/main.go",
		"backend/cli/internal/candidateverdict/main_test.go",
		"backend/tools/drdrill/hour_level_test.go",
		"backend/tools/drdrill/verify_events.go",
	},
}

func (c failedCandidate) accept(sha string) error {
	if tag := os.Getenv("GITHUB_REF_NAME"); tag != "v2.0.0" {
		return fmt.Errorf("it is for the tag v2.0.0, not %q", tag)
	}
	// A shallow clone has no candidate commit, so both git commands fail there.
	if _, err := git("merge-base", "--is-ancestor", c.sha, sha); err != nil {
		return fmt.Errorf("%s is not shown to be an ancestor of %s: %w", c.tag, sha, err)
	}
	// --no-renames lists a moved file under its old path as well as its new one.
	changed, err := git("diff-tree", "-r", "-z", "--name-only", "--no-renames", c.sha, sha)
	if err != nil {
		return fmt.Errorf("listing the files changed since %s: %w", c.tag, err)
	}
	for _, path := range strings.Split(strings.TrimSuffix(changed, "\x00"), "\x00") {
		if !slices.Contains(c.paths, path) {
			return fmt.Errorf("%q changed since %s", path, c.tag)
		}
	}

	attempt := fmt.Sprintf("runs/%d/attempts/1", c.run)
	var runs []struct {
		ID         int64
		Attempt    int    `json:"run_attempt"`
		SHA        string `json:"head_sha"`
		Tag        string `json:"head_branch"`
		Path       string
		Event      string
		Status     string
		Conclusion string
	}
	if err := actionPages(attempt, &runs); err != nil {
		return err
	}
	if len(runs) != 1 {
		return fmt.Errorf("%d records of run %d", len(runs), c.run)
	}
	if r := runs[0]; r.ID != c.run || r.Attempt != 1 || r.SHA != c.sha || r.Tag != c.tag ||
		r.Path != ".github/workflows/release.yml" || r.Event != "push" || r.Status != "completed" {
		return fmt.Errorf("run %d is not the completed %s release run: %+v", c.run, c.tag, r)
	}
	var pages []struct {
		Total int `json:"total_count"`
		Jobs  []releaseJob
	}
	if err := actionPages(attempt+"/jobs?per_page=100", &pages); err != nil {
		return err
	}
	var failed []string
	total, listed := 0, 0
	for _, page := range pages {
		total = page.Total
		for _, job := range page.Jobs {
			listed++
			if job.Status != "completed" || job.Conclusion != "success" && job.Conclusion != "skipped" {
				failed = append(failed, job.Name)
			}
		}
	}
	if listed != total {
		return fmt.Errorf("run %d lists %d of its %d jobs", c.run, listed, total)
	}
	slices.Sort(failed)
	if !slices.Equal(failed, c.failed) {
		return fmt.Errorf("the jobs that failed in %s are %q, not %q", c.tag, failed, c.failed)
	}
	fmt.Printf("ONE-TIME EXCEPTION: no candidate passed in full. Accepting %s on %s (run %d, attempt 1), which failed %s.\n",
		sha, c.tag, c.run, strings.Join(c.failed, ", "))
	return nil
}

func git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	return string(out), err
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
