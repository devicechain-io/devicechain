// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// chaincheck compares the production migration chains on each first-parent landing.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	marker  = "backend/core/rdb/migrationreg/chain.go"
	toolDir = "backend/tools/migrationdiff"
)

type areaIDs struct {
	chain, legacy []string
}

type gitRead func(...string) (string, error)
type listingRead func(commit string, registered bool) (map[string]areaIDs, error)

func main() {
	base := flag.String("base", "", "base commit")
	head := flag.String("head", "", "head commit")
	prHead := flag.String("pr-head", "", "expected second parent for a pull request's test merge")
	flag.Parse()
	code, err := run(*base, *head, *prHead)
	if err != nil {
		fmt.Fprintln(os.Stderr, "UNDECIDED:", err)
	}
	os.Exit(code)
}

func run(base, head, prHead string) (int, error) {
	git := gitAt(".")
	commits, err := landingCommits(git, base, head, prHead)
	if err != nil {
		return 2, err
	}
	problems, final, err := checkLandings(git, readCheckout, commits)
	if err != nil {
		return 2, err
	}
	for _, p := range problems {
		fmt.Println("::error::" + p)
	}
	if len(problems) != 0 {
		return 1, nil
	}
	for _, area := range sortedAreas(final) {
		rows := final[area]
		for _, id := range rows.chain {
			fmt.Printf("chain\t%s\t%s\n", area, id)
		}
		if len(rows.legacy) == 0 {
			fmt.Printf("legacy\t%s\t\n", area)
		}
		for _, id := range rows.legacy {
			fmt.Printf("legacy\t%s\t%s\n", area, id)
		}
	}
	return 0, nil
}

func gitAt(dir string) gitRead {
	return func(args ...string) (string, error) {
		return command(dir, "git", args...)
	}
}

func command(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", err
	}
	return string(out), nil
}

func landingCommits(git gitRead, base, head, prHead string) ([]string, error) {
	if base == "" || head == "" || base == head {
		return nil, errors.New("distinct base and head commits are required")
	}
	shallow, err := git("rev-parse", "--is-shallow-repository")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(shallow) != "false" {
		return nil, errors.New("shallow repository: fetch the complete landing history")
	}
	if prHead != "" {
		parents, err := git("show", "--no-patch", "--format=%P", head)
		if err != nil {
			return nil, err
		}
		fields := strings.Fields(parents)
		if len(fields) != 2 || fields[1] != prHead {
			return nil, errors.New("pull request test merge must have two parents, the second being the event's head")
		}
		// GitHub builds the test merge against the base branch's tip when it computes the
		// merge, but pull_request.base.sha is the base as of the PR's last update. Once the
		// base branch moves they differ, so demanding equality would fail nearly every PR
		// on a busy branch. Judge the merge GitHub actually built: its first parent is the
		// base. The event's base must still be an ancestor of it (a failure to show that is
		// UNDECIDED, never a pass), so the range cannot be pointed at unrelated history.
		if fields[0] != base {
			if _, err := git("merge-base", "--is-ancestor", base, fields[0]); err != nil {
				return nil, fmt.Errorf("pull request test merge's first parent %s does not descend from the event's base %s: %w", fields[0], base, err)
			}
			base = fields[0]
		}
	}
	ancestry, err := git("rev-list", "--first-parent", "--reverse", "--parents", base+".."+head)
	if err != nil {
		return nil, err
	}
	commits := []string{base}
	for _, line := range strings.Split(strings.TrimSpace(ancestry), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != commits[len(commits)-1] {
			return nil, fmt.Errorf("base %s and head %s do not delimit consecutive first-parent landings", base, head)
		}
		commits = append(commits, fields[0])
	}
	if len(commits) < 2 || commits[len(commits)-1] != head {
		return nil, errors.New("first-parent range does not reach head")
	}
	return commits, nil
}

func hasRegistry(git gitRead, commit string) (bool, error) {
	row, err := git("ls-tree", "--full-tree", "-z", commit, "--", marker)
	if err != nil {
		return false, err
	}
	if row == "" {
		return false, nil
	}
	meta, path, _ := strings.Cut(row, "\t")
	if path != marker+"\x00" || !(strings.HasPrefix(meta, "100644 blob ") || strings.HasPrefix(meta, "100755 blob ")) {
		return false, fmt.Errorf("%s: registry marker is not a regular source file", commit)
	}
	return true, nil
}

func checkLandings(git gitRead, read listingRead, commits []string) ([]string, map[string]areaIDs, error) {
	base := commits[0]
	registered, err := hasRegistry(git, base)
	if err != nil {
		return nil, nil, err
	}
	before, err := read(base, registered)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", base, err)
	}
	var problems []string
	for i, commit := range commits[1:] {
		nextRegistered, err := hasRegistry(git, commit)
		if err != nil {
			return nil, nil, err
		}
		if registered && !nextRegistered {
			return nil, nil, fmt.Errorf("%s: registry marker disappeared after registration", commit)
		}
		after, err := read(commit, nextRegistered)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", commit, err)
		}
		step := commits[i][:12] + ".." + commit[:12]
		edgeProblems := compare(before, after, registered, nextRegistered, step)
		if nextRegistered && len(edgeProblems) == 0 {
			edgeProblems, err = checkAllocations(git, before, after, commit, step)
			if err != nil {
				return nil, nil, err
			}
		}
		problems = append(problems, edgeProblems...)
		fmt.Fprintf(os.Stderr, "%s: compared %d predecessor areas and %d successor areas\n", step, len(before), len(after))
		before, registered = after, nextRegistered
	}
	if !registered {
		return nil, nil, errors.New("head has no migration registry or verified registry cutover")
	}
	return problems, before, nil
}

// The introducing commit's UTC committer timestamp fixes the horizon for this
// landing. IDs already in the predecessor have already been allocated.
func checkAllocations(git gitRead, before, after map[string]areaIDs, commit, step string) ([]string, error) {
	var problems []string
	var limit time.Time
	for _, area := range sortedAreas(after) {
		next := after[area]
		start := max(len(next.legacy), len(before[area].chain))
		for _, id := range next.chain[start:] {
			if limit.IsZero() {
				out, err := git("show", "--no-patch", "--format=%ct", commit)
				if err != nil {
					return nil, err
				}
				seconds, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
				if err != nil {
					return nil, fmt.Errorf("%s: invalid landing commit timestamp: %w", commit, err)
				}
				limit = time.Unix(seconds, 0).UTC().AddDate(1, 0, 0)
			}
			date, err := time.Parse(idLayout, id)
			if err != nil {
				return nil, fmt.Errorf("%s: area %s: %w", commit, area, err)
			}
			if date.After(limit) {
				problems = append(problems, fmt.Sprintf("%s: area %s: new tail ID %s exceeds the landing allocation limit %s",
					step, area, id, limit.Format(idLayout)))
			}
		}
	}
	return problems, nil
}

func sortedAreas(areas map[string]areaIDs) []string {
	names := make([]string, 0, len(areas))
	for area := range areas {
		names = append(names, area)
	}
	slices.Sort(names)
	return names
}

func compare(before, after map[string]areaIDs, registered, nextRegistered bool, step string) []string {
	var problems []string
	for _, area := range sortedAreas(before) {
		old := before[area]
		next, ok := after[area]
		prefix := step + ": area " + area + ": "
		if !ok {
			problems = append(problems, prefix+"migration chain disappeared")
			continue
		}
		if nextRegistered {
			legacy := old.chain // At cutover the entire real predecessor chain must become legacy.
			if registered {
				legacy = old.legacy
			}
			if !slices.Equal(legacy, next.legacy) {
				problems = append(problems, fmt.Sprintf("%sfrozen legacy prefix changed: predecessor %v, successor %v", prefix, legacy, next.legacy))
			}
		}
		if len(next.chain) < len(old.chain) {
			problems = append(problems, fmt.Sprintf("%schain lost entries: predecessor %v, successor %v", prefix, old.chain, next.chain))
			continue
		}
		if err := requireAppend(old.chain, next.chain, nextRegistered); err != nil {
			problems = append(problems, prefix+err.Error())
		}
	}
	return problems
}

func requireAppend(old, next []string, registered bool) error {
	if !slices.Equal(old, next[:len(old)]) {
		return fmt.Errorf("chain removed, reordered or inserted IDs: predecessor %v, successor %v", old, next)
	}
	if registered && len(old) != 0 {
		highWater := slices.Max(old)
		for _, id := range next[len(old):] {
			if id <= highWater {
				return fmt.Errorf("new tail ID %s must sort after landed ID %s", id, highWater)
			}
		}
	}
	return nil
}

func readCheckout(commit string, registered bool) (_ map[string]areaIDs, err error) {
	tmp, err := os.MkdirTemp("", "dc-migration-chain-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	tree := filepath.Join(tmp, "tree")
	git := gitAt(".")
	if _, err := git("worktree", "add", "--quiet", "--detach", tree, commit); err != nil {
		return nil, err
	}
	defer func() {
		_, cleanupErr := git("worktree", "remove", "--force", tree)
		err = errors.Join(err, cleanupErr)
	}()
	return readWorkspace(tree, registered)
}
