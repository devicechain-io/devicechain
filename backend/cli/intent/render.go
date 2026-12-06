// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"encoding/json"
	"fmt"
	"io"
)

func Print(w io.Writer, value any, format string) error {
	count := -1
	switch v := value.(type) {
	case []Intent:
		count = len(v)
	case []Version:
		count = len(v)
	}
	if format == "json" {
		if count >= 0 {
			return json.NewEncoder(w).Encode(struct {
				Results      any    `json:"results"`
				TotalRecords int    `json:"totalRecords"`
				CountBasis   string `json:"countBasis"`
			}{value, count, "desired-record"})
		}
		switch v := value.(type) {
		case *PlansPage:
			return json.NewEncoder(w).Encode(struct {
				*PlansPage
				CountBasis string `json:"countBasis"`
			}{v, "desired-record"})
		case *ShadowReport:
			return json.NewEncoder(w).Encode(struct {
				*ShadowReport
				CountBasis string `json:"countBasis"`
			}{v, "desired-record"})
		}
		return json.NewEncoder(w).Encode(value)
	}
	if format != "table" {
		return fmt.Errorf("unknown output format %q: expected table or json", format)
	}
	switch v := value.(type) {
	case *Preview:
		return printPreview(w, v)
	case *StatusResult:
		return printStatus(w, v)
	case *PlansPage:
		return printPlans(w, v)
	case *ShadowReport:
		return printShadowReport(w, v)
	case *ConfigurationCounts:
		return printConfigurationCounts(w, v)
	case []Intent:
		if _, err := fmt.Fprintln(w, "token\tname\tlifecycle\towner\tpublishedVersion"); err != nil {
			return err
		}
		for _, item := range v {
			if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", item.Token, item.Name, item.Lifecycle, item.Owner, optional(item.PublishedVersion)); err != nil {
				return err
			}
		}
	case *Intent:
		// Include every returned field, especially the server's draft digest and spec.
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		var fields map[string]any
		if err := json.Unmarshal(raw, &fields); err != nil {
			return err
		}
		for _, key := range []string{"token", "name", "description", "owner", "lifecycle", "epoch", "draftSpec", "draftDigest", "publishedVersion", "shadowSince", "suspendCode", "createdAt", "updatedAt", "stateChangedBy", "stateChangedAt"} {
			text := "-"
			if fields[key] != nil {
				text = fmt.Sprint(fields[key])
			}
			if _, err := fmt.Fprintf(w, "%s:\t%s\n", key, text); err != nil {
				return err
			}
		}
	case []Version:
		if _, err := fmt.Fprintln(w, "version\tspecDigest\tcompilerBuild\tpublishedBy\tcreatedAt\tspec"); err != nil {
			return err
		}
		for _, item := range v {
			if _, err := fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", item.Version, item.SpecDigest, item.CompilerBuild, item.PublishedBy, item.CreatedAt, item.Spec); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported intent output %T", value)
	}
	if count >= 0 {
		_, err := fmt.Fprintf(w, "totalRecords: %d\nCounts are from the desired record, not from device reports.\n", count)
		return err
	}
	return nil
}

func optional[T any](v *T) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprint(*v)
}
