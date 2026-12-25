// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"errors"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

type absenceRig struct {
	census       Census
	pods         func(read int) []pod
	ids          func(look int) (uint, error)
	valid        time.Duration
	reads, looks int
}

func (r *absenceRig) scan(t *testing.T) Census {
	c := testCatalogue("v2.0.0")
	if r.pods == nil {
		r.pods = func(int) []pod { return release(c) }
	}
	return WithMQTT5Absence(func(context.Context, string, string) Census { return r.census }, "i",
		func(context.Context, string) (uint, error) {
			r.looks++
			if r.ids == nil {
				return 4, nil
			}
			return r.ids(r.looks)
		},
		func(context.Context) (MQTT5Absence, error) {
			r.reads++
			a, err := proveNoMQTT5Listener(r.pods(r.reads), c, time.Now())
			a.ValidUntil = a.ValidUntil.Add(r.valid)
			return a, err
		})(t.Context(), "acme", "1")
}

func mqtt5Subjects(c Census) (out []string) {
	_, missing := c.routeComponents("acme")
	for _, b := range missing {
		if b.Code == "MQTT5_EXCLUSION_UNPROVEN" {
			out = append(out, b.Subject)
		}
	}
	return out
}

func TestAnInstanceWithoutAListenerSuppliesTheMQTT5Parts(t *testing.T) {
	r := &absenceRig{census: dmExcludesMQTT5()}
	c := r.scan(t)
	require.Equal(t, 2, r.reads, "the absence is proven on both reads")
	require.False(t, mqtt5Blocked(c, "acme"))
	require.False(t, mqtt5Blocked(c.ForIncarnation(4), "acme"))
	require.True(t, mqtt5Blocked(c.ForIncarnation(5), "acme"))
	require.True(t, mqtt5Blocked(c, "peer"))
	for _, part := range []string{"LISTENERS_CLEAR", "POLICY_PROBED"} {
		got, ok := c.routeComponent("acme", cj.RouteRequirement{Route: "MQTT5", Part: part, Owner: mqtt5Owner})
		require.True(t, ok, part)
		require.Equal(t, int64(1), got.AdmissionGeneration, part)
	}
	again := (&absenceRig{census: dmExcludesMQTT5()}).scan(t)
	require.Equal(t, c.mqtt5.roster, again.mqtt5.roster, "a later pass rebuilds the same manifest")
}

func TestTheMQTT5PartsStayMissingWithTheReason(t *testing.T) {
	plain := func() []pod { return release(testCatalogue("v2.0.0")) }
	withDoor := func() []pod {
		pods := plain()
		pods[1].Spec.Containers[0].Env = envOf(t, `[{"env":[{"name":"DC_MQTT5_PREVIEW_ENABLED","value":"true"}]}]`)[0].Env
		return pods
	}
	const changed = "the MQTT 5 evidence changed or expired while it was read"
	for name, tc := range map[string]struct {
		plant  func(*absenceRig)
		reason string
	}{
		"the instance runs the listener": {func(r *absenceRig) { r.pods = func(int) []pod { return withDoor() } }, errMQTT5ListenerPossible.Error()},
		"the listener appears between the reads": {func(r *absenceRig) {
			r.pods = func(read int) []pod {
				if read > 1 {
					return withDoor()
				}
				return plain()
			}
		}, errMQTT5ListenerPossible.Error()},
		"the pods cannot be read": {func(r *absenceRig) { r.pods = func(int) []pod { return nil } }, "no qualified manifest or no pods"},
		"the tenant is recreated between the reads": {func(r *absenceRig) {
			r.ids = func(look int) (uint, error) { return uint(min(look, 2)), nil }
		}, changed},
		"the tenant has no row":  {func(r *absenceRig) { r.ids = func(int) (uint, error) { return 0, nil } }, "the tenant has no row"},
		"the row cannot be read": {func(r *absenceRig) { r.ids = func(int) (uint, error) { return 0, errors.New("no database") } }, "no database"},
		"the proof has expired":  {func(r *absenceRig) { r.valid = -time.Hour }, changed},
	} {
		t.Run(name, func(t *testing.T) {
			r := &absenceRig{census: dmExcludesMQTT5()}
			tc.plant(r)
			c := r.scan(t)
			require.True(t, mqtt5Blocked(c, "acme"))
			subjects := mqtt5Subjects(c)
			require.Len(t, subjects, 2)
			for _, s := range subjects {
				require.Contains(t, s, tc.reason)
			}
		})
	}

	// Nothing kept other listeners out, so the closure alone does not prove the parts.
	r := &absenceRig{census: dmExcludesMQTT5()}
	r.census.Evidence[cj.DeviceManagement].RouteComponents[0].AdmissionGeneration = 0
	require.True(t, mqtt5Blocked(r.scan(t), "acme"))
}

func TestAnOpenMQTT5RouteAsksTheClusterNothing(t *testing.T) {
	for name, edit := range map[string]func(*cj.ReadinessEvidence){
		"no closure":       func(e *cj.ReadinessEvidence) { e.RouteComponents = nil },
		"two closures":     func(e *cj.ReadinessEvidence) { e.RouteComponents = append(e.RouteComponents, e.RouteComponents[0]) },
		"a short digest":   func(e *cj.ReadinessEvidence) { e.RouteComponents[0].Digest = []byte{1} },
		"another tenant's": func(e *cj.ReadinessEvidence) { e.Tenant = "peer" },
	} {
		r := &absenceRig{census: dmExcludesMQTT5()}
		e := r.census.Evidence[cj.DeviceManagement]
		edit(&e)
		r.census.Evidence[cj.DeviceManagement] = e
		require.True(t, mqtt5Blocked(r.scan(t), "acme"), name)
		require.Zero(t, r.reads+r.looks, name)
	}
}
