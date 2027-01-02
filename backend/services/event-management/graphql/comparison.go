// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/grouphistory"
	"github.com/devicechain-io/dc-event-management/internal/trial"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/comparison"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

const (
	maxWindowRequest = 128 << 10
	// Reserve room for the GraphQL envelope, including the response key.
	maxWindowAnswer = svcclient.MaxResponseBytes - gqlcore.DefaultGraphQLMaxQueryLength
)

var (
	errWindow = errors.New("comparison evidence unavailable")
	errBusy   = windowRetry{trial.ErrBusy, "COMPARISON_BUSY", grouphistory.ReadBudget}
)

// svcclient exposes these extensions to the owner even on a refused query.
type windowRetry struct {
	error
	code  string
	after time.Duration
}

func (e windowRetry) Extensions() map[string]any {
	return map[string]any{"code": e.code, "retryAfterSeconds": max(1, int(e.after/time.Second)+1)}
}

func (s *SchemaResolver) ComparisonWindows(ctx context.Context, args struct{ Request string }) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, grouphistory.ReadBudget)
	defer cancel()
	tenant, err := grouphistory.ComparisonTenant(ctx)
	if err != nil {
		return "", err
	}
	if s.ComparisonDays == nil {
		return "", auth.ErrForbidden
	}
	if !gqlcore.TakeRequestBudget(ctx, "comparisonWindows", 1, 1) {
		return "", limit.Exceeded("comparison windows per operation", 2, 1)
	}
	if len(args.Request) > maxWindowRequest {
		return "", limit.Exceeded("comparison request bytes", len(args.Request), maxWindowRequest)
	}
	// Shed local contention before checking out a connection. The snapshot's
	// transaction lock also arbitrates between replicas.
	if _, busy := s.comparisonReads.LoadOrStore(tenant, true); busy {
		return "", errBusy
	}
	defer s.comparisonReads.Delete(tenant)

	var req comparison.WindowsRequest
	decoder := json.NewDecoder(strings.NewReader(args.Request))
	decoder.DisallowUnknownFields()
	if !json.Valid([]byte(args.Request)) || decoder.Decode(&req) != nil || !req.Window.Valid() {
		return "", errWindow
	}
	if len(req.Devices) > comparison.MaxDevices {
		return "", limit.Exceeded("comparison devices", len(req.Devices), comparison.MaxDevices)
	}
	pins := make([]comparison.Pin, len(req.Devices))
	for i, device := range req.Devices {
		if device.Tenant.ID != tenant || strings.TrimSpace(device.Product) == "" || strings.TrimSpace(device.Shift) == "" {
			return "", errWindow
		}
		pins[i] = device.Pin
	}

	// The lifecycle owner applies the same raw measurement policy to every
	// tenant. Only location and diagnostic tables have separate overrides.
	days := *s.ComparisonDays
	retention := trial.Retention{TenantDays: days, InstanceDays: days}
	evidence, err := trial.Read(ctx, s.GetRdbManager(ctx), pins, req.Window, req.Metric, retention)
	if err != nil || !evidence.Verified {
		if refusal, ok := limit.As(err); ok {
			return "", refusal
		}
		switch {
		case errors.Is(err, trial.ErrOpen):
			at := req.Window.SealAfter()
			return "", windowRetry{errors.New("comparison window not sealed, try after " + at.Format(time.RFC3339)),
				"COMPARISON_NOT_SEALED", time.Until(at)}
		case errors.Is(err, trial.ErrBusy), ctx.Err() != nil:
			return "", errBusy
		}
		return "", errWindow
	}

	out := make([]comparison.Observation, len(pins))
	for i, device := range req.Devices {
		if ctx.Err() != nil {
			return "", errBusy
		}
		samples, found := evidence.Samples[device.DeviceID]
		if !found {
			return "", errWindow
		}
		reading := comparison.Reading{
			Pin: device.Pin, Window: req.Window, SealedAt: evidence.SealedAt,
			Product: device.Product, Shift: device.Shift, Verified: true,
		}
		out[i] = reading.Reduce(req.Metric, samples)
		if !out[i].Verified && !out[i].Silent && !out[i].Incomplete {
			return "", errWindow
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", errWindow
	}
	answer := string(raw)
	wire, err := json.Marshal(answer)
	if err != nil || len(wire) > maxWindowAnswer {
		return "", limit.Exceeded("comparison answer bytes", len(wire), maxWindowAnswer)
	}
	if ctx.Err() != nil {
		return "", errBusy
	}
	return answer, nil
}
