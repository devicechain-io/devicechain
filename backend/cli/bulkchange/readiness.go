// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package bulkchange implements the Preview device bulk change client.
package bulkchange

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

type Client interface {
	Query(context.Context, string, string, map[string]any, any) error
}

const writerReadinessQuery = `query { fleetOperationReadiness: bulkChangeReadiness { protocolVersion enforcement executableKinds orphanedAttributeRows } }`
const readinessQuery = `query { fleetOperationReadiness: bulkChangeReadiness { protocolVersion enforcement executableKinds orphanedAttributeRows driverProtocol kindAvailability { kind requiredDriverProtocol available } } }`
const legacyReadinessQuery = `query { fleetOperationReadiness { protocolVersion enforcement executableKinds orphanedAttributeRows } }`

type KindAvailability struct {
	Kind                   string `json:"kind"`
	RequiredDriverProtocol int    `json:"requiredDriverProtocol"`
	Available              bool   `json:"available"`
}

type Readiness struct {
	ProtocolVersion  int                `json:"protocolVersion"`
	Enforcement      string             `json:"enforcement"`
	ExecutableKinds  []string           `json:"executableKinds"`
	DriverProtocol   *int               `json:"driverProtocol,omitempty"`
	KindAvailability []KindAvailability `json:"kindAvailability,omitempty"`
	// OrphanedAttributeRows is nil when the server could not count them.
	OrphanedAttributeRows *int `json:"orphanedAttributeRows"`
}

// RunReadiness prints the answering build and tenant facts before returning a non-ready refusal. The
// ordinary command error path exits non-zero, including for unknown future states.
func RunReadiness(ctx context.Context, client Client, endpoint string, w io.Writer, asJSON bool) error {
	return runReadiness(ctx, client, endpoint, w, asJSON, readinessQuery)
}

// RunLegacyReadiness preserves the v1.9 query for the deprecated command spelling.
func RunLegacyReadiness(ctx context.Context, client Client, endpoint string, w io.Writer, asJSON bool) error {
	return runReadiness(ctx, client, endpoint, w, asJSON, legacyReadinessQuery)
}

func runReadiness(ctx context.Context, client Client, endpoint string, w io.Writer, asJSON bool, query string) error {
	var out struct {
		Readiness *Readiness `json:"fleetOperationReadiness"`
	}
	err := client.Query(ctx, endpoint, query, nil, &out)
	if query == readinessQuery && schemaMismatch(err) {
		// Discovery and this POST can reach different pods. Read the legacy writer
		// facts, clearing any partial capability from the failed request.
		out.Readiness = nil
		err = client.Query(ctx, endpoint, writerReadinessQuery, nil, &out)
	}
	if err != nil {
		return err
	}
	if out.Readiness == nil {
		return errors.New("bulk change readiness response is missing")
	}
	ready := out.Readiness
	if ready.DriverProtocol == nil || *ready.DriverProtocol <= 0 {
		ready.DriverProtocol, ready.KindAvailability = nil, nil
	} else {
		// A kind is reported available only when every fact the server answered agrees: the
		// served contract derives it from the same capability as executableKinds, enforcement
		// and the orphan count, so a contradictory answer is read as unavailable.
		tenantReady := ready.Enforcement == "ENFORCED" && ready.OrphanedAttributeRows != nil && *ready.OrphanedAttributeRows == 0
		for i, kind := range ready.KindAvailability {
			ready.KindAvailability[i].Available = kind.Available && tenantReady && slices.Contains(ready.ExecutableKinds, kind.Kind) &&
				kind.RequiredDriverProtocol > 0 && kind.RequiredDriverProtocol <= *ready.DriverProtocol
		}
	}
	if asJSON {
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(ready); err != nil {
			return err
		}
	} else {
		orphans := "unknown (could not be counted)"
		if ready.OrphanedAttributeRows != nil {
			orphans = fmt.Sprint(*ready.OrphanedAttributeRows)
		}
		if _, err := fmt.Fprintf(w, "protocolVersion: %d\nenforcement: %s\nexecutableKinds: %v\norphanedAttributeRows: %s\n",
			ready.ProtocolVersion, ready.Enforcement, ready.ExecutableKinds, orphans); err != nil {
			return err
		}
		if query == readinessQuery {
			protocol := "unavailable"
			if ready.DriverProtocol != nil {
				protocol = fmt.Sprint(*ready.DriverProtocol)
			}
			kinds := "unavailable"
			if len(ready.KindAvailability) > 0 {
				kinds = fmt.Sprint(ready.KindAvailability)
			}
			if _, err := fmt.Fprintf(w, "driverProtocol: %s\nkindAvailability: %s\n", protocol, kinds); err != nil {
				return err
			}
		}
	}
	if ready.Enforcement != "ENFORCED" || ready.OrphanedAttributeRows == nil || *ready.OrphanedAttributeRows != 0 {
		if ready.Enforcement == "NOT_INSTALLED" {
			return errors.New("bulk changes are not ready: enforcement is not installed; this is expected until the release that installs enforcement")
		}
		return errors.New("bulk changes are not ready: enforcement must be ENFORCED and orphanedAttributeRows must be zero")
	}
	return nil
}
