// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command upgradeverdict reports the required check from Actions' direct needs.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type job struct {
	Result  string
	Outputs map[string]string
}

func verdict(needs map[string]job, attempt string) error {
	scope := needs["scope"]
	if scope.Result != "success" {
		return fmt.Errorf("scope result %q leaves the drill decision unknown", scope.Result)
	}
	wanted := scope.Outputs["run"]
	switch wanted {
	case "true", "false":
	case "deferred":
		return fmt.Errorf("draft PR: mark ready for review to run the upgrade gate")
	default:
		return fmt.Errorf("unknown scope decision %q", wanted)
	}
	expected := "success"
	if wanted == "false" {
		expected = "skipped"
	}
	for _, name := range []string{"drill", "claims"} {
		j, ok := needs[name]
		if !ok {
			return fmt.Errorf("%s is missing from the required check's dependencies", name)
		}
		if j.Result != expected {
			return fmt.Errorf("%s result %q, expected %q", name, j.Result, expected)
		}
		if wanted == "true" && j.Outputs["passed"] != attempt {
			return fmt.Errorf("%s has no completed verdict for attempt %s", name, attempt)
		}
	}
	if wanted == "false" {
		return nil
	}
	drill, claims := needs["drill"].Outputs, needs["claims"].Outputs
	if drill["baseline"] == "" || drill["baseline"] != claims["baseline"] || drill["mode"] != claims["mode"] {
		return fmt.Errorf("runners disagree on baseline or drill mode")
	}
	switch drill["mode"] {
	case "recreate":
		return nil // The refusal drill did not deploy a target.
	case "data":
		for _, stage := range []string{"before", "after"} {
			if drill[stage] == "" || drill[stage] != claims[stage] {
				return fmt.Errorf("%s upgrade: missing or different running image digests\ndrill: %s\nclaims: %s", stage, drill[stage], claims[stage])
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown drill mode %q", drill["mode"])
	}
}

func main() {
	var needs map[string]job
	err := json.Unmarshal([]byte(os.Getenv("NEEDS")), &needs)
	if err == nil {
		err = verdict(needs, os.Getenv("GITHUB_RUN_ID")+"."+os.Getenv("GITHUB_RUN_ATTEMPT"))
	}
	if err != nil {
		fmt.Printf("::error::%s\n", strings.ReplaceAll(err.Error(), "\n", "%0A"))
		os.Exit(1)
	}
	fmt.Printf("Upgrade gate passed (scope=%s, drill=%s, claims=%s).\n",
		needs["scope"].Outputs["run"], needs["drill"].Result, needs["claims"].Result)
}
