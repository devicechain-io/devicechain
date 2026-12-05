// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

const configurationCountsQuery = `query IntentConfigurationCounts($token: String!, $profileToken: String) {
  intentConfigurationCounts(token: $token, profileToken: $profileToken) {
    intentToken intentVersion groupToken groupVersion profileToken availability reason
    snapshot { ...ConfigurationCountsSnapshot }
    lastGoodSnapshot { ...ConfigurationCountsSnapshot }
  }
}
fragment ConfigurationCountsSnapshot on IntentConfigurationCountSnapshot {
  observedAt memberCount quiet
  desiredRecord { inSync drifted keyUndeclared declaredTypeMismatch }
  reported { neverReported confirmed rejected pending unverified }
}`

type ConfigurationCounts struct {
	IntentToken      string         `json:"intentToken"`
	IntentVersion    *int           `json:"intentVersion"`
	GroupToken       *string        `json:"groupToken"`
	GroupVersion     *int           `json:"groupVersion"`
	ProfileToken     *string        `json:"profileToken"`
	Availability     string         `json:"availability"`
	Reason           *string        `json:"reason"`
	Snapshot         *CountSnapshot `json:"snapshot"`
	LastGoodSnapshot *CountSnapshot `json:"lastGoodSnapshot"`
}

type CountSnapshot struct {
	ObservedAt    string             `json:"observedAt"`
	MemberCount   int                `json:"memberCount"`
	Quiet         int                `json:"quiet"`
	DesiredRecord CountDesiredRecord `json:"desiredRecord"`
	Reported      CountReported      `json:"reported"`
}

type CountDesiredRecord struct {
	InSync               int `json:"inSync"`
	Drifted              int `json:"drifted"`
	KeyUndeclared        int `json:"keyUndeclared"`
	DeclaredTypeMismatch int `json:"declaredTypeMismatch"`
}

type CountReported struct {
	NeverReported int `json:"neverReported"`
	Confirmed     int `json:"confirmed"`
	Rejected      int `json:"rejected"`
	Pending       int `json:"pending"`
	Unverified    int `json:"unverified"`
}

func (a *API) ConfigurationCounts(ctx context.Context, token string, profile *string) (*ConfigurationCounts, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("intent token is required")
	}
	vars := map[string]any{"token": token}
	if profile != nil {
		vars["profileToken"] = *profile
	}
	var out struct {
		Counts *ConfigurationCounts `json:"intentConfigurationCounts"`
	}
	if err := a.query(ctx, configurationCountsQuery, vars, &out); err != nil {
		return nil, err
	}
	if out.Counts == nil || out.Counts.Availability == "" || (out.Counts.Availability == "AVAILABLE") != (out.Counts.Snapshot != nil) {
		return nil, errors.New("intent configuration counts response is missing or inconsistent")
	}
	return out.Counts, nil
}

func printConfigurationCounts(w io.Writer, counts *ConfigurationCounts) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Intent %s, version %s\nGroup %s, version %s\n",
		counts.IntentToken, optional(counts.IntentVersion), orDash(counts.GroupToken), optional(counts.GroupVersion))
	if counts.ProfileToken != nil {
		fmt.Fprintf(&b, "Profile %s\n", *counts.ProfileToken)
	}
	fmt.Fprintln(&b, counts.Availability)
	if counts.Reason != nil {
		fmt.Fprintln(&b, *counts.Reason)
	}
	if counts.Snapshot != nil {
		writeConfigurationCountSnapshot(&b, "Current snapshot", counts.Snapshot)
	}
	if counts.LastGoodSnapshot != nil {
		writeConfigurationCountSnapshot(&b, "Last-good snapshot", counts.LastGoodSnapshot)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeConfigurationCountSnapshot(b *strings.Builder, label string, shot *CountSnapshot) {
	fmt.Fprintf(b, "\n%s\nObserved at %s\nMembers %d\nQuiet %d\n", label, shot.ObservedAt, shot.MemberCount, shot.Quiet)
	d, r := shot.DesiredRecord, shot.Reported
	fmt.Fprintf(b, "\nDesired record\nIn sync\t%d\nDrifted\t%d\nKey undeclared\t%d\nDeclared type mismatch\t%d\n",
		d.InSync, d.Drifted, d.KeyUndeclared, d.DeclaredTypeMismatch)
	fmt.Fprintf(b, "\nReported configuration\nNever reported\t%d\nConfirmed\t%d\nRejected configuration with intended key state\t%d\nPending\t%d\nUnverified\t%d\n",
		r.NeverReported, r.Confirmed, r.Rejected, r.Pending, r.Unverified)
}
