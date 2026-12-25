// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Update-management has no owner transport. Its one route, firmware updates, is read
// and controlled through its GraphQL plane with a token signed for the one pod asked.

package claimreadiness

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// firmwareInstalled reports whether the instance runs update-management at all.
func firmwareInstalled(writers []Writer) bool {
	return slices.ContainsFunc(writers, func(w Writer) bool { return w.ExpectedArea })
}

// addFirmware records update-management's evidence and the issuer floor it carries.
func (c *Census) addFirmware(e *cj.ReadinessEvidence) {
	if e == nil {
		return
	}
	c.Evidence[cj.UpdateManagement] = *e
	if floor, err := strconv.ParseInt(e.Floor, 10, 64); err == nil && floor >= 0 {
		c.IssuerFloor = &floor
	}
}

const firmwareRouteMutation = `mutation($verb: String!, $actor: String!, $reason: String!) {
  controlFirmwareRoute(verb: $verb, actor: $actor, reason: $reason) { state note since }
}`

// WithFirmwareRoute adds update-management's route to the route operation of the other owners.
// peer is any configured area endpoint: only its port is used, which every area shares.
func WithFirmwareRoute(next RouteControls, client querier, issue issueEvidenceToken, peer config.ServiceEndpoint) RouteControls {
	return func(ctx context.Context, census Census, area string, q cj.RouteControl) ([]cj.RouteState, error) {
		if area != cj.UpdateManagement {
			return next(ctx, census, area, q)
		}
		writers := census.Writers[area]
		if !firmwareInstalled(writers) {
			return nil, nil
		}
		w, ok := firstOwner(writers)
		if !ok || client == nil || issue == nil || peer.Port == 0 {
			return nil, fmt.Errorf("no verified %s writer", area)
		}
		token, err := issue(q.Tenant, area, w.UID)
		if err != nil {
			return nil, err
		}
		var answer struct {
			ControlFirmwareRoute *struct{ State, Note, Since string }
		}
		url := "http://" + net.JoinHostPort(w.IP, strconv.FormatUint(uint64(peer.Port), 10)) + "/graphql"
		if err := client.QueryWithServiceToken(ctx, url, q.Tenant, firmwareRouteMutation,
			map[string]any{"verb": q.Verb, "actor": q.Actor, "reason": q.Reason}, &answer, token.Token); err != nil {
			return nil, err
		}
		if answer.ControlFirmwareRoute == nil || answer.ControlFirmwareRoute.State == "" {
			return nil, fmt.Errorf("%s answered without a route state", area)
		}
		a := answer.ControlFirmwareRoute
		out := cj.RouteState{Route: "OTA", State: a.State, Note: a.Note}
		if a.Since != "" {
			if out.Since, err = time.Parse(time.RFC3339Nano, a.Since); err != nil {
				return nil, fmt.Errorf("%s answered an unreadable time: %w", area, err)
			}
		}
		return []cj.RouteState{out}, nil
	}
}
