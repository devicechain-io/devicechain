// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package packageclient

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	w "github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

type decodingPeer struct{}

func (decodingPeer) Query(_ context.Context, _, _, _ string, vars map[string]any, out any) error {
	in, refusal := w.DecodePackage[w.PlanRequest](vars["request"].(string))
	raw, err := json.Marshal(w.PlanAnswer{Refusal: refusal, Revision: len(in.Target.Rules)})
	*out.(*map[string]string) = map[string]string{"answer": string(raw)}
	return err
}

// A profile holds up to 1,000 rules, and a plan sends them all.
func TestPackageFullProfile(t *testing.T) {
	in := w.PlanRequest{Target: &w.PackageTarget{}}
	for range 1000 {
		in.Target.Rules = append(in.Target.Rules, &w.TargetRule{Tenant: "acme", Token: "cold-room-too-warm", Definition: make([]byte, 600)})
	}
	client := &Client{Peer: decodingPeer{}}
	got := client.Plan(core.WithTenant(context.Background(), "acme"), in)
	require.Equal(t, w.PlanAnswer{Revision: 1000}, got)
}

type oldPeer struct{}

func (oldPeer) Query(context.Context, string, string, string, map[string]any, any) error {
	return &svcclient.GraphQLError{Messages: []string{`Cannot query field "planPackageSnapshot" on type "Query".`}}
}

func TestPackageUpgrade(t *testing.T) {
	client := &Client{Peer: oldPeer{}}
	got := client.Plan(core.WithTenant(context.Background(), "acme"), w.PlanRequest{})
	require.EqualValues(t, "UPGRADE_IN_PROGRESS", got.Refusal)
}
