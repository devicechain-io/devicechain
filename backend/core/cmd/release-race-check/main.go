// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command release-race-check finds a full-race CI verdict for a tagged commit.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
)

type run struct {
	ID         int64
	RunAttempt int    `json:"run_attempt"`
	HeadSHA    string `json:"head_sha"`
	Event      string
	Status     string
	Conclusion string
}

func (r run) eligible(sha string) bool {
	return (r.Event == "schedule" || r.Event == "workflow_dispatch") &&
		r.HeadSHA == sha && r.Status == "completed" && r.Conclusion == "success"
}

type step struct {
	Name       string
	Conclusion string
}

type job struct {
	Name       string
	Conclusion string
	Steps      []step
}

func (j job) verified() bool {
	if j.Name == "ci-complete" && j.Conclusion == "success" {
		for _, s := range j.Steps {
			if s.Name == "Verify full race coverage" && s.Conclusion == "success" {
				return true
			}
		}
	}
	return false
}

func pages(endpoint string, dst any) error {
	cmd := exec.Command("gh", "api", "--paginate", "--slurp", "repos/{owner}/{repo}/actions/"+endpoint)
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func verify(sha string) error {
	var results []struct {
		Runs []run `json:"workflow_runs"`
	}
	if err := pages("workflows/ci.yml/runs?per_page=100&head_sha="+sha, &results); err != nil {
		return err
	}
	for _, page := range results {
		for _, r := range page.Runs {
			if !r.eligible(sha) {
				continue
			}
			var attempts []struct{ Jobs []job }
			endpoint := fmt.Sprintf("runs/%d/attempts/%d/jobs?per_page=100", r.ID, r.RunAttempt)
			if err := pages(endpoint, &attempts); err != nil {
				return err
			}
			for _, p := range attempts {
				for _, j := range p.Jobs {
					if j.verified() {
						fmt.Printf("Full race verified for %s by ci.yml run %d, attempt %d\n", sha, r.ID, r.RunAttempt)
						return nil
					}
				}
			}
		}
	}
	return fmt.Errorf("no successful full-race CI verdict for %s", sha)
}

func main() {
	if len(os.Args) != 2 || len(os.Args[1]) != 40 {
		fmt.Fprintln(os.Stderr, "usage: release-race-check <commit sha>")
		os.Exit(2)
	}
	if err := verify(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
