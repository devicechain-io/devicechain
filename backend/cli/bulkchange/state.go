// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkchange

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/devicechain-io/dc-microservice/userclient"
)

const stateQuery = `query($target: FleetStateTargetInput!, $groupBy: FleetStateDimension!, $first: Int) { summary: fleetStateSummary(target: $target, groupBy: $groupBy, first: $first) { groupBy asOf groupVersion deviceCount buckets { value count } otherCount truncatedBuckets } }`

// stateSummaryType is the served type whose presence says the instance serves fleet state
// summaries.
const stateSummaryType = "FleetStateSummary"

// stateDimensions maps --by to the served dimension.
var stateDimensions = map[string]string{
	"config-sync": "CONFIG_SYNC",
	"device-type": "DEVICE_TYPE",
}

// StateDimensions lists the values --by accepts, sorted.
func StateDimensions() []string {
	out := make([]string, 0, len(stateDimensions))
	for name := range stateDimensions {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// StateRequest is what `bulk-change state` asks for: the devices of one snapshot or one group,
// counted by one dimension.
type StateRequest struct {
	Snapshot string
	Group    string
	// GroupVersion pins a dynamic group's published version; zero is the active one.
	GroupVersion int
	// By is the --by spelling of the dimension.
	By string
	// First is the bucket limit.
	First int
}

// Variables validates the request and returns the GraphQL variables it sends.
func (r StateRequest) Variables() (map[string]any, error) {
	snapshot, group := strings.TrimSpace(r.Snapshot), strings.TrimSpace(r.Group)
	if (snapshot == "") == (group == "") {
		return nil, errors.New("use exactly one of --snapshot or --group")
	}
	target := map[string]any{}
	if snapshot != "" {
		if r.GroupVersion != 0 {
			return nil, errors.New("--group-version applies to --group; a snapshot's version was fixed when it was made")
		}
		target["snapshotToken"] = snapshot
	} else {
		target["groupToken"] = group
		if r.GroupVersion < 0 {
			return nil, errors.New("--group-version must be at least 1")
		}
		if r.GroupVersion > 0 {
			target["groupVersion"] = r.GroupVersion
		}
	}
	dimension, ok := stateDimensions[r.By]
	if !ok {
		return nil, fmt.Errorf("--by must be one of: %s", strings.Join(StateDimensions(), ", "))
	}
	if r.First < 1 || r.First > 200 {
		return nil, errors.New("--first must be from 1 to 200")
	}
	return map[string]any{"target": target, "groupBy": dimension, "first": r.First}, nil
}

// StateBucket is one value of the dimension and the number of devices that have it.
type StateBucket struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// StateSummary is a fleet state summary as served.
type StateSummary struct {
	GroupBy          string        `json:"groupBy"`
	AsOf             string        `json:"asOf"`
	GroupVersion     *int          `json:"groupVersion"`
	DeviceCount      int           `json:"deviceCount"`
	Buckets          []StateBucket `json:"buckets"`
	OtherCount       int           `json:"otherCount"`
	TruncatedBuckets bool          `json:"truncatedBuckets"`
}

// State reads a fleet state summary. A server refusal keeps its codes: the error starts with
// them, in the order served, deduplicated and comma-joined, so a script can match on it. Only
// codes a DeviceChain server emits are printed; userclient withholds any other.
func (a API) State(ctx context.Context, request StateRequest) (*StateSummary, error) {
	vars, err := request.Variables()
	if err != nil {
		return nil, err
	}
	var out struct {
		Summary *StateSummary `json:"summary"`
	}
	if err := a.queryServed(ctx, stateSummaryType, "fleet state summaries", stateQuery, vars, &out); err != nil {
		return nil, withRefusalCodes(err)
	}
	if out.Summary == nil {
		return nil, errors.New("fleet state summary response is missing")
	}
	if out.Summary.Buckets == nil {
		out.Summary.Buckets = []StateBucket{}
	}
	return out.Summary, nil
}

// withRefusalCodes puts the printable codes a GraphQL refusal carried in front of its text, in
// the order served, deduplicated. An error that already starts that way is returned unchanged.
func withRefusalCodes(err error) error {
	codes := []string{}
	for _, code := range userclient.ShownCodes(err) {
		if !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	if len(codes) == 0 {
		return err
	}
	prefix := strings.Join(codes, ",") + ": "
	if strings.HasPrefix(err.Error(), prefix) {
		return err
	}
	return fmt.Errorf("%s%w", prefix, err)
}

// PrintState writes a summary as JSON (the served object) or as a table. The table always
// accounts for every counted device: values beyond the bucket limit are one "(other values)" row.
func PrintState(w io.Writer, summary *StateSummary, asJSON bool) error {
	if asJSON {
		return PrintJSON(w, summary)
	}
	if _, err := fmt.Fprintf(w, "groupBy: %s\nasOf: %s\n", summary.GroupBy, summary.AsOf); err != nil {
		return err
	}
	if summary.GroupVersion != nil {
		if _, err := fmt.Fprintf(w, "groupVersion: %d\n", *summary.GroupVersion); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "devices: %d\n", summary.DeviceCount); err != nil {
		return err
	}
	if len(summary.Buckets) == 0 && !summary.TruncatedBuckets {
		return nil
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "VALUE\tDEVICES")
	for _, bucket := range summary.Buckets {
		fmt.Fprintf(table, "%s\t%d\n", bucket.Value, bucket.Count)
	}
	if summary.TruncatedBuckets {
		fmt.Fprintf(table, "(other values)\t%d\n", summary.OtherCount)
	}
	return table.Flush()
}
