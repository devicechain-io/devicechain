// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command candidateverdict checks the release workflow's phase receipts.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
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
	provider-console
`)

var sessionPattern = regexp.MustCompile(`^[1-9][0-9]*\.[1-9][0-9]* v2\.0\.0-rc\.(0|[1-9][0-9]*) [a-f0-9]{40}$`)

func verify(dir, session string) error {
	if !sessionPattern.MatchString(session) {
		return errors.New("invalid candidate session")
	}
	receipts := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".receipt" {
			return err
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
		case data != session+" "+phase+" passed\n":
			failures = append(failures, fmt.Errorf("stale or unsuccessful receipt for %s", phase))
		}
	}
	return errors.Join(failures...)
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

func run(args []string) error {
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
		return errors.New("usage: candidateverdict <receipt directory> <session> or bridge-refusal <instance> <exit status> <log>")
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
