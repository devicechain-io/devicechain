// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/devicechain-io/dcctl/internal/installflow"
)

type Report struct {
	Read, Moved       int
	Blocked           bool
	Approval          string `json:",omitempty"`
	OwnershipApproval string `json:",omitempty"`
	Totals            map[string]int
	Findings          []Finding
}

type Finding struct {
	Status, Kind, ID, Reason, Action string
	SourceID                         string   `json:",omitempty"`
	TargetKind                       string   `json:",omitempty"`
	TargetID                         string   `json:",omitempty"`
	Name                             string   `json:",omitzero"`
	Fields                           []string `json:",omitempty"`
	Count                            int      `json:",omitzero"`
	Expected                         *int     `json:",omitempty"`
}

func (r *Report) hideDetails() {
	for i := range r.Findings {
		r.Findings[i].Name = ""
		r.Findings[i].Fields = nil
	}
}

func displayName(entity object) string {
	name, _ := entity["name"].(string)
	if name == "" {
		name, _ = entity["title"].(string)
	}
	runes := []rune(installflow.Text(name).String())
	const limit = 96
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return string(runes)
}

type decision struct{ status, action string }

var decisions = map[string]decision{
	"unique relation":            {"review", "Review the directed link once"},
	"invalid relation":           {"blocked", "Check the typed endpoints and relation type"},
	"relation disagreement":      {"blocked", "Export both copies from the same snapshot"},
	"missing endpoint":           {"loss", "Export both endpoints before restoring the link"},
	"invalid asset tree":         {"blocked", "Check for cycles, multiple parents or more than 64 levels"},
	"unsupported relation":       {"loss", "Review unsupported links and gateway behavior separately"},
	"stale gateway":              {"loss", "Resolve the stale gateway ID privately"},
	"ownership grant":            {"review", "Review access before approving ownership separately"},
	"verified relation":          {"verified", "Verified both endpoints and the relationship"},
	"plain edge":                 {"review", "Verify the approved untracked type"},
	"asset parent":               {"review", "Verify the asset hierarchy"},
	"customer access":            {"loss", "Review users, memberships and grants separately"},
	"pending ownership":          {"review", "Verify the customer reference before assigning ownership"},
	"asset fields":               {"loss", "Review the source label and type separately"},
	"invalid entity":             {"blocked", "Review names and map customer and asset profile IDs to types"},
	"missing asset profile":      {"blocked", "Export the referenced asset profile"},
	"entity conflict":            {"blocked", "Inspect the recorded identity and approved fields privately"},
	"verified entity":            {"verified", "Verified the created record and reviewed fields"},
	"missing profile or mapping": {"blocked", "Export the profile and map its ID to a device type"},
	"invalid section":            {"blocked", "Check the export format"},
	"undeclared section":         {"blocked", "Verify export options"},
	"missing section":            {"blocked", "Check the declared device export options"},
	"unknown field":              {"loss", "Inspect unsupported fields privately"},
	"contact details":            {"loss", "Review customer contact fields privately"},
	"access token":               {"loss", "Reissue device credentials"},
	"basic credentials":          {"loss", "Reprovision devices"},
	"other credentials":          {"loss", "Review authentication and reissue credentials"},
	"calculated alarm":           {"loss", "Review trigger and clear conditions"},
	"legacy alarm":               {"loss", "Verify activation on the source platform"},
	"calculation":                {"loss", "Rebuild unsupported calculations"},
	"unknown calculation":        {"loss", "Review unsupported calculations"},
	"rule chain":                 {"loss", "Rebuild the chain manually"},
	"chain node":                 {"loss", "Review node behavior"},
	"connection":                 {"loss", "Review routing"},
	"script":                     {"loss", "Rewrite logic manually"},
	"notification":               {"loss", "Recreate and verify recipients before enabling"},
	"dashboard sharing":          {"loss", "Review customer access before sharing again"},
	"dashboard":                  {"loss", "Rebuild the board privately"},
	"widget":                     {"loss", "Review data bindings"},
	"alias":                      {"loss", "Resolve targets"},
	"transport":                  {"loss", "Configure the transport separately"},
	"provisioning":               {"loss", "Review provisioning separately"},
	"decoder":                    {"loss", "Rebuild the decoder separately"},
	"unmapped keys":              {"loss", "Declare reviewed metric keys, types and units"},
	"model verified":             {"review", "Verified the published model and adopting type"},
	"pending type":               {"pending", "Review the missing device type"},
	"pending row":                {"pending", "Check again after type creation"},
	"verified device":            {"verified", "Device identity and fields verified"},
	"unverified device":          {"blocked", "Inspect the journal and device before continuing"},
	"new credentials":            {"loss", "Issue new credentials for this device"},
	"device label":               {"loss", "Restore the label separately"},
	"external ID":                {"loss", "Retain the source identifier separately"},
	"source type":                {"loss", "Review the device type selected by the profile mapping"},
	"gateway link":               {"loss", "Review gateway behavior and restore links separately"},
	"dry run":                    {"review", "Would create this device"},
	"collision":                  {"blocked", "Resolve the destination conflict"},
	"invalid row":                {"blocked", "Correct the device data"},
	"refused row":                {"blocked", "Check destination limits and permissions"},
	"registry":                   {"review", "Verify types and ownership"},
	"tenant ID only":             {"blocked", "Approval requires the destination tenant creation time because a tenant ID can be reused"},
	"system attribute":           {"loss", "Retain activity and connection state at source"},
	"private attribute":          {"loss", "Review sensitive attributes privately"},
	"invalid attribute":          {"loss", "Review ambiguous keys and malformed values"},
	"attribute timestamp":        {"loss", "Retain source timestamps separately"},
	"verified attribute":         {"verified", "Verified the scope, key, type and value"},
	"SERVER_SCOPE":               {"review", "Allowlist safe server attributes"},
	"SHARED_SCOPE":               {"review", "Allowlist safe shared attributes"},
	"relation copy":              {"review", "Deduplicate endpoint copies and check ownership"},
}

func (r *Report) add(row Finding, reason string, count int) {
	row.Count = count
	r.classify(&row, reason)
	r.Findings = append(r.Findings, row)
}

func (r *Report) classify(row *Finding, reason string) {
	d := decisions[reason]
	r.Blocked = r.Blocked || d.status == "blocked"
	r.Totals[reason] += row.Count
	row.Status, row.Reason, row.Action = d.status, reason, d.action
}

func (r *Report) reconcile(m manifest, actual map[string]int) {
	for _, kind := range kinds {
		n, want := actual[kind], m.Expected[kind]
		row := Finding{Kind: kind, Expected: want, Count: n, Action: "Verify the manifest and export again"}
		switch {
		case n == 0:
			row.Status, row.Reason = "missing", "missing kind"
			if want != nil && *want > 0 {
				row.Status = "blocked"
			}
		case want == nil || n != *want:
			row.Status, row.Reason = "blocked", "count mismatch"
		default:
			row.Status, row.Reason, row.Action = "review", "count matched", "Review item findings"
		}
		r.Blocked = r.Blocked || row.Status == "blocked"
		r.Findings = append(r.Findings, row)
	}
	for _, kind := range []string{"CLIENT_SCOPE", "telemetry", "users", "alarm history"} {
		r.Findings = append(r.Findings, Finding{Status: "missing", Kind: kind, Reason: "not exported", Action: "Retain separately at source"})
	}
	for _, option := range options {
		if !slices.Contains(m.Options, option) {
			r.Findings = append(r.Findings, Finding{Status: "missing", Kind: option, Reason: "export disabled", Action: "Review export options"})
		}
	}
	r.sortFindings()
}

func (r *Report) sortFindings() {
	slices.SortFunc(r.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Status, b.Status), cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.ID, b.ID), cmp.Compare(a.Reason, b.Reason))
	})
}

func (r Report) Write(out io.Writer, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(r)
	}
	counts := map[string]int{}
	for _, f := range r.Findings {
		counts[f.Status]++
	}
	for i, f := range r.Findings {
		if i == 0 || f.Status != r.Findings[i-1].Status {
			if _, err := fmt.Fprintf(out, "%s (%d)\n", f.Status, counts[f.Status]); err != nil {
				return err
			}
		}
		line := "  " + f.Kind
		if f.SourceID != "" {
			line += " " + f.SourceID
			if f.Name != "" {
				line += fmt.Sprintf(" %q", f.Name)
			}
		}
		if f.TargetID != "" {
			line += " -> " + f.TargetKind + " " + f.TargetID
		}
		if f.Count > 0 {
			line += fmt.Sprintf(" read=%d", f.Count)
		}
		if f.Expected != nil {
			line += fmt.Sprintf(" expected=%d", *f.Expected)
		}
		reason := f.Reason
		if len(f.Fields) > 0 {
			reason += " [" + strings.Join(f.Fields, ", ") + "]"
		}
		if _, err := fmt.Fprintln(out, line, reason, "-", f.Action); err != nil {
			return err
		}
	}
	if r.Approval != "" {
		if _, err := fmt.Fprintln(out, "Approval digest", r.Approval); err != nil {
			return err
		}
		if r.OwnershipApproval != "" {
			if _, err := fmt.Fprintln(out, "Ownership digest", r.OwnershipApproval); err != nil {
				return err
			}
		}
	}
	_, err := fmt.Fprintf(out, "Entities read=%d moved=%d. Totals %v\n", r.Read, r.Moved, r.Totals)
	return err
}
