// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-microservice/userclient"
)

// StatusResult keeps the epoch on the enclosing intent, including when status is absent.
type StatusResult struct {
	Epoch  int           `json:"epoch"`
	Status *IntentStatus `json:"status"`
}

type IntentStatus struct {
	State       string  `json:"state"`
	Code        *string `json:"code"`
	EvaluatedAt string  `json:"evaluatedAt"`
}

type Plan struct {
	Version                   int     `json:"version"`
	Epoch                     int     `json:"epoch"`
	Shadow                    bool    `json:"shadow"`
	EvaluatedAt               string  `json:"evaluatedAt"`
	TargetRejectedCode        *string `json:"targetRejectedCode"`
	CeilingExceeded           bool    `json:"ceilingExceeded"`
	MemberCount               *int    `json:"memberCount"`
	InSyncCount               *int    `json:"inSyncCount"`
	DriftedCount              *int    `json:"driftedCount"`
	KeyUndeclaredCount        *int    `json:"keyUndeclaredCount"`
	DeclaredTypeMismatchCount *int    `json:"declaredTypeMismatchCount"`
	PlannedLines              *int    `json:"plannedLines"`
	JoinedCount               *int    `json:"joinedCount"`
	LeftCount                 *int    `json:"leftCount"`
	BacklogReconciles         *int    `json:"backlogReconciles"`
	BulkChangeReady           *bool   `json:"bulkChangeReady"`
}

type PlansPage page[Plan]

type ShadowReport struct {
	From                 string             `json:"from"`
	To                   string             `json:"to"`
	JournalRetainedFrom  string             `json:"journalRetainedFrom,omitempty"`
	PlansRecorded        int                `json:"plansRecorded"`
	WouldBeBulkChanges   int                `json:"wouldBeBulkChanges"`
	WouldBeLines         int                `json:"wouldBeLines"`
	Refusals             []ShadowCodeCount  `json:"refusals"`
	StatusTimes          []ShadowStatusTime `json:"statusTimes"`
	OwnerStandingChanges []ShadowCodeCount  `json:"ownerStandingChanges"`
	ShadowDwellSeconds   *float64           `json:"shadowDwellSeconds"`
}

type ShadowCodeCount struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

type ShadowStatusTime struct {
	State   *string `json:"state"`
	Code    *string `json:"code"`
	Seconds float64 `json:"seconds"`
}

func (a *API) Status(ctx context.Context, token string) (*StatusResult, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("intent token is required")
	}
	var out struct {
		Intent *StatusResult `json:"intent"`
	}
	if err := a.query(ctx, statusQuery, map[string]any{"token": token}, &out); err != nil {
		return nil, err
	}
	if out.Intent == nil {
		return nil, errors.New("intent response is missing")
	}
	return out.Intent, nil
}

func (a *API) Plans(ctx context.Context, token string, number, size int) (*PlansPage, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("intent token is required")
	}
	if number < 1 || number > math.MaxInt32 || size < 1 || size > math.MaxInt32 {
		return nil, errors.New("--page-number and --page-size must be between 1 and 2147483647")
	}
	var out struct {
		Plans *PlansPage `json:"intentPlans"`
	}
	vars := map[string]any{"token": token, "criteria": map[string]any{"pageNumber": number, "pageSize": size}}
	if err := a.query(ctx, plansQuery, vars, &out); err != nil {
		return nil, err
	}
	p := out.Plans
	if p == nil || p.Results == nil || p.Pagination.PageStart == nil || p.Pagination.PageEnd == nil || p.Pagination.TotalRecords == nil {
		return nil, errors.New("intent plans response is missing results or pagination")
	}
	return p, nil
}

func (a *API) ShadowReport(ctx context.Context, token, from string, to *string) (*ShadowReport, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("intent token is required")
	}
	vars := map[string]any{"token": token, "from": from}
	if to != nil {
		vars["to"] = *to
	}
	var out struct {
		Report *ShadowReport `json:"intentShadowReport"`
	}
	if err := a.query(ctx, shadowReportQuery, vars, &out); err != nil {
		var gql *userclient.GraphQLError
		if errors.As(err, &gql) {
			for _, code := range gql.Codes {
				switch code {
				case "INVALID_WINDOW":
					return nil, fmt.Errorf("%w\nUse RFC 3339 timestamps and set --from before now and --to after --from", err)
				case "WINDOW_TOO_LARGE":
					return nil, fmt.Errorf("%w\nChoose a shorter window with --from and --to", err)
				}
			}
		}
		return nil, err
	}
	if out.Report == nil {
		return nil, errors.New("intent shadow report response is missing")
	}
	return out.Report, nil
}

func printStatus(w io.Writer, s *StatusResult) error {
	if s.Status == nil {
		_, err := io.WriteString(w, "no status\n")
		return err
	}
	_, err := fmt.Fprintf(w, "state: %s\ncode: %s\nevaluatedAt: %s\nepoch: %d\n",
		s.Status.State, orDash(s.Status.Code), s.Status.EvaluatedAt, s.Epoch)
	return err
}

func printPlans(w io.Writer, p *PlansPage) error {
	var b strings.Builder
	b.WriteString("version\tepoch\tshadow\tevaluatedAt\ttargetRejectedCode\tceilingExceeded\tmemberCount\tinSyncCount\tdriftedCount\t" +
		"keyUndeclaredCount\tdeclaredTypeMismatchCount\tplannedLines\tjoinedCount\tleftCount\tbacklogReconciles\tbulkChangeReady\n")
	for _, plan := range p.Results {
		fmt.Fprintf(&b, "%d\t%d\t%t\t%s\t%s\t%t\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			plan.Version, plan.Epoch, plan.Shadow, plan.EvaluatedAt, orDash(plan.TargetRejectedCode), plan.CeilingExceeded,
			optional(plan.MemberCount), optional(plan.InSyncCount), optional(plan.DriftedCount), optional(plan.KeyUndeclaredCount),
			optional(plan.DeclaredTypeMismatchCount), optional(plan.PlannedLines), optional(plan.JoinedCount), optional(plan.LeftCount),
			optional(plan.BacklogReconciles), optional(plan.BulkChangeReady))
	}
	fmt.Fprintf(&b, "pageStart: %s\npageEnd: %s\ntotalRecords: %s\nCounts are from the desired record, not from device reports.\n",
		optional(p.Pagination.PageStart), optional(p.Pagination.PageEnd), optional(p.Pagination.TotalRecords))
	_, err := io.WriteString(w, b.String())
	return err
}

// The service sets this description on the report's count fields in its SDL.
const desiredRecordPhrase = "Counted from the desired record: the configuration DeviceChain holds for each device, not what the device has reported."

func printShadowReport(w io.Writer, r *ShadowReport) error {
	var b strings.Builder
	fmt.Fprintf(&b, "from: %s\nto: %s\n", r.From, r.To)
	if r.JournalRetainedFrom != "" {
		fmt.Fprintf(&b, "journalRetainedFrom: %s\n", r.JournalRetainedFrom)
	}
	fmt.Fprintf(&b, "plansRecorded: %d\nwouldBeBulkChanges: %d\nwouldBeLines: %d (devices summed across would-be bulk changes)\n",
		r.PlansRecorded, r.WouldBeBulkChanges, r.WouldBeLines)
	b.WriteString("\nEntries into BLOCKED by code\ncode\tcount\n")
	for _, refusal := range r.Refusals {
		fmt.Fprintf(&b, "%s\t%d\n", refusal.Code, refusal.Count)
	}
	b.WriteString("\nTime in each status\nstate\tcode\tseconds\n")
	for _, status := range r.StatusTimes {
		state := "no status"
		if status.State != nil {
			state = *status.State
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\n", state, orDash(status.Code), strconv.FormatFloat(status.Seconds, 'f', -1, 64))
	}
	b.WriteString("\nOwner-standing changes\ncode\tcount\n")
	for _, change := range r.OwnerStandingChanges {
		fmt.Fprintf(&b, "%s\t%d\n", change.Code, change.Count)
	}
	dwell := "-"
	if r.ShadowDwellSeconds != nil {
		dwell = strconv.FormatFloat(*r.ShadowDwellSeconds, 'f', -1, 64)
	}
	fmt.Fprintf(&b, "\nshadowDwellSeconds: %s\n%s\n", dwell, desiredRecordPhrase)
	_, err := io.WriteString(w, b.String())
	return err
}
