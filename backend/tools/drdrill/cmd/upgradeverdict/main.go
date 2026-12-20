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
	layout := scope.Outputs["layout"]
	if layout != "queue" && layout != "standard" {
		return fmt.Errorf("unknown upgrade layout %q", layout)
	}
	clusterJobs := []string{"drill", "claims", "claims_cd", "claims_store", "attributes", "bulkchange"}
	for _, name := range append(clusterJobs, "target") {
		j, ok := needs[name]
		if !ok {
			return fmt.Errorf("%s is missing from the required check's dependencies", name)
		}
		expected := "skipped"
		if wanted == "true" && (layout == "queue" || name == "drill" || name == "claims") {
			expected = "success"
		}
		if j.Result != expected {
			return fmt.Errorf("%s result %q, expected %q", name, j.Result, expected)
		}
		if expected == "success" && j.Outputs["passed"] != attempt {
			return fmt.Errorf("%s has no completed verdict for attempt %s", name, attempt)
		}
	}
	if wanted == "false" {
		return nil
	}
	drill := needs["drill"].Outputs
	mode := drill["mode"]
	if mode != "data" && mode != "recreate" {
		return fmt.Errorf("unknown drill mode %q", mode)
	}
	if layout == "queue" && mode == "data" {
		for _, leg := range []struct{ job, part string }{
			{"claims", "device-management"},
			{"claims_cd", "command-delivery"},
			{"claims_store", "store"},
		} {
			if part := needs[leg.job].Outputs["claims_part"]; part != leg.part {
				return fmt.Errorf("%s claims part %q, expected %q", leg.job, part, leg.part)
			}
		}
	}
	if layout == "standard" {
		clusterJobs = clusterJobs[:2]
	}
	for _, name := range clusterJobs[1:] {
		result := needs[name].Outputs
		if drill["baseline"] == "" || drill["baseline"] != result["baseline"] || mode != result["mode"] {
			return fmt.Errorf("drill and %s disagree on baseline or drill mode", name)
		}
		if mode == "data" {
			for _, stage := range []string{"before", "after"} {
				if drill[stage] == "" || drill[stage] != result[stage] {
					return fmt.Errorf("%s upgrade: missing or different running image digests\ndrill: %s\n%s: %s", stage, drill[stage], name, result[stage])
				}
			}
		}
	}
	return nil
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
	fmt.Printf("Upgrade gate passed (scope=%s, layout=%s).\n",
		needs["scope"].Outputs["run"], needs["scope"].Outputs["layout"])
}
