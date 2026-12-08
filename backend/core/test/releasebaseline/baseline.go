// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package releasebaseline selects the release used by repository compatibility checks.
package releasebaseline

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$`)

// Tag selects the release that HEAD upgrades from in the Git worktree at root.
// An explicit DC_BASELINE_TAG bypasses selection and is validated by the caller.
func Tag(root string) (string, error) {
	if override := strings.TrimSpace(os.Getenv("DC_BASELINE_TAG")); override != "" {
		return override, nil
	}
	shallow, err := gitFields(root, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return "", err
	}
	if slices.Contains(shallow, "true") {
		return "", fmt.Errorf("baseline selection requires full release history or an explicit DC_BASELINE_TAG")
	}
	tags, err := gitFields(root, "tag", "--list")
	if err != nil {
		return "", err
	}
	headTags, err := gitFields(root, "tag", "--points-at", "HEAD")
	if err != nil {
		return "", err
	}
	ahead, err := gitFields(root, "tag", "--list", "--contains", "HEAD")
	if err != nil {
		return "", err
	}
	return selectTag(tags, headTags, ahead, func(candidate string) ([]string, error) {
		return gitFields(root, "tag", "--list", "--merged", "HEAD", "--no-merged", "refs/tags/"+candidate)
	})
}

func gitFields(root string, args ...string) ([]string, error) {
	// Trust the selected worktree when the offline gate runs as a different user.
	cmd := exec.Command("git", append([]string{"-c", "safe.directory=" + filepath.ToSlash(root)}, args...)...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.Fields(string(out)), nil
}

// version is the numeric part of a release tag.
type version [3]int

func parseTag(tag string) (v version, stable, ok bool) {
	m := releaseTag.FindStringSubmatch(tag)
	if m == nil {
		return v, false, false
	}
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return v, false, false
		}
		v[i] = n
	}
	return v, m[4] == "", true
}

// A release tag at HEAD identifies its version. Pick the highest stable tag
// with a strictly lower version, including tags on divergent release branches.
//
// For untagged HEAD, exclude releases whose commits contain HEAD. Those releases
// are still ahead of this build. Also exclude a candidate when HEAD contains a
// release tag on an older major/minor line that the candidate does not contain.
// A maintenance branch has tags unique to its line, while main shares its freeze
// commits with later release branches.
func selectTag(tags, headTags, ahead []string, headOnly func(tag string) ([]string, error)) (string, error) {
	var own *version
	for _, tag := range headTags {
		if v, _, ok := parseTag(tag); ok && (own == nil || slices.Compare(v[:], own[:]) > 0) {
			own = &v
		}
	}
	type candidate struct {
		tag string
		v   version
	}
	var candidates []candidate
	for _, tag := range tags {
		v, stable, ok := parseTag(tag)
		if !ok || !stable || slices.Contains(headTags, tag) {
			continue
		}
		if own != nil && slices.Compare(v[:], own[:]) >= 0 {
			continue
		}
		candidates = append(candidates, candidate{tag, v})
	}
	slices.SortFunc(candidates, func(a, b candidate) int { return slices.Compare(b.v[:], a.v[:]) })
	for _, c := range candidates {
		if own != nil {
			return c.tag, nil
		}
		if slices.Contains(ahead, c.tag) {
			continue
		}
		held, err := headOnly(c.tag)
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(held, func(tag string) bool {
			v, _, ok := parseTag(tag)
			return ok && slices.Compare(v[:2], c.v[:2]) < 0
		}) {
			return c.tag, nil
		}
	}
	if own != nil {
		return "", fmt.Errorf("no stable release tag is lower than HEAD's own v%d.%d.%d. Fetch release history or set DC_BASELINE_TAG", own[0], own[1], own[2])
	}
	return "", fmt.Errorf("no stable release tag on HEAD's release line or an older one. Fetch release history or set DC_BASELINE_TAG")
}
