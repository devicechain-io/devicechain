// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
)

type Report struct {
	Read, Moved int
	Blocked     bool
	Totals      map[string]int
	Findings    []Finding
}

type Finding struct {
	Status, Kind, ID, Reason, Action string
	Count                            int  `json:",omitzero"`
	Expected                         *int `json:",omitempty"`
}

type decision struct{ status, action string }

var decisions = map[string]decision{
	"missing profile or mapping": {"blocked", "Export the profile and map its ID to a device type"},
	"invalid section":            {"blocked", "Check the export format"},
	"undeclared section":         {"blocked", "Verify export options"},
	"missing section":            {"blocked", "Check the declared device export options"},
	"unknown field":              {"loss", "Inspect unsupported fields privately"},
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
	"dashboard":                  {"loss", "Rebuild the board privately"},
	"widget":                     {"loss", "Review data bindings"},
	"alias":                      {"loss", "Resolve targets"},
	"registry":                   {"review", "Verify types and ownership"},
	"SERVER_SCOPE":               {"review", "Allowlist safe server attributes"},
	"SHARED_SCOPE":               {"review", "Allowlist safe shared attributes"},
	"relation copy":              {"review", "Deduplicate endpoint copies and check ownership"},
}

func (r *Report) add(item Item, reason string, count int) {
	d := decisions[reason]
	r.Blocked = r.Blocked || d.status == "blocked"
	r.Totals[reason] += count
	r.Findings = append(r.Findings, Finding{d.status, item.Kind, item.ID, reason, d.action, count, nil})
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
	slices.SortFunc(r.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Status, b.Status), cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.ID, b.ID), cmp.Compare(a.Reason, b.Reason))
	})
}

func (r Report) Write(out io.Writer, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(r)
	}
	for _, f := range r.Findings {
		line := f.Status + " " + f.Kind
		if f.ID != "" {
			line += " " + f.ID
		}
		if f.Count > 0 {
			line += fmt.Sprintf(" read=%d", f.Count)
		}
		if f.Expected != nil {
			line += fmt.Sprintf(" expected=%d", *f.Expected)
		}
		if _, err := fmt.Fprintln(out, line, f.Reason, "-", f.Action); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(out, "Entities read=%d moved=%d. Totals %v\n", r.Read, r.Moved, r.Totals)
	return err
}
