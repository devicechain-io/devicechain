// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"encoding/json"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
	"github.com/stretchr/testify/require"
)

func envOf(t *testing.T, raw string) []container {
	t.Helper()
	var c []container
	require.NoError(t, json.Unmarshal([]byte(raw), &c))
	return c
}

func TestAbsenceIsProvenFromTheDeploymentNotFromSilence(t *testing.T) {
	c := testCatalogue("v2.0.0")
	now := time.Now()
	a, err := proveNoMQTT5Listener(release(c), c, now)
	require.NoError(t, err)
	require.Equal(t, now.Add(cj.MQTT5DrainLifetime), a.ValidUntil, "the proof expires with the drain lifetime")

	withDM := func(plant func(dm *container)) []pod {
		pods := release(c)
		plant(&pods[1].Spec.Containers[0])
		return pods
	}
	for name, run := range map[string]func() error{
		"no catalogue": func() error { _, err := proveNoMQTT5Listener(release(c), nil, now); return err },
		"no pods":      func() error { _, err := proveNoMQTT5Listener(nil, c, now); return err },
		"no device-management pod": func() error {
			_, err := proveNoMQTT5Listener([]pod{releasePod(c, "um", "user-management")}, c, now)
			return err
		},
		"only a finished device-management pod": func() error {
			pods := release(c)
			pods[1].Status.Phase = "Succeeded"
			pods[1].Status.ContainerStatuses = []containerState{{Name: "device-management",
				State: struct {
					Running    *runningState
					Terminated *terminatedState
					Waiting    *struct{}
				}{Terminated: &terminatedState{}}}}
			_, err := proveNoMQTT5Listener(pods, c, now)
			return err
		},
		"a catalogue that ships a listener": func() error {
			l := *c
			l.Images = append(append([]releasecatalogue.Image{}, c.Images...), releasecatalogue.Image{Name: "mqtt5-frontend", Repository: "mqtt5-frontend"})
			_, err := proveNoMQTT5Listener(release(c), &l, now)
			return err
		},
		"the door switched on": func() error {
			_, err := proveNoMQTT5Listener(withDM(func(dm *container) {
				dm.Env = envOf(t, `[{"env":[{"name":"DC_MQTT5_PREVIEW_ENABLED","value":"true"}]}]`)[0].Env
			}), c, now)
			return err
		},
		"the door from a Secret": func() error {
			_, err := proveNoMQTT5Listener(withDM(func(dm *container) {
				dm.Env = envOf(t, `[{"env":[{"name":"DC_MQTT5_PREVIEW_ENABLED","valueFrom":{"secretKeyRef":{"name":"x"}}}]}]`)[0].Env
			}), c, now)
			return err
		},
		"a bulk source on device-management": func() error {
			_, err := proveNoMQTT5Listener(withDM(func(dm *container) {
				dm.EnvFrom = envOf(t, `[{"envFrom":[{"configMapRef":{"name":"anything"}}]}]`)[0].EnvFrom
			}), c, now)
			return err
		},
		"any other listener variable": func() error {
			_, err := proveNoMQTT5Listener(withDM(func(dm *container) {
				dm.Env = envOf(t, `[{"env":[{"name":"DC_MQTT5_PREVIEW_GENERATION","value":"1"}]}]`)[0].Env
			}), c, now)
			return err
		},
		"a listener under any pod name": func() error {
			p := releasePod(c, "edge", "event-management")
			p.Spec.Containers = []container{{Name: "edge", Image: "registry.example/other/dc-mqtt5-frontend:1"}}
			_, err := proveNoMQTT5Listener(release(c, p), c, now)
			return err
		},
		"a listener hidden behind a neutral image": func() error {
			p := releasePod(c, "edge", "event-management")
			p.Spec.Containers = []container{{Name: "edge", Image: "registry.example/x:1", Command: []string{"/dc-mqtt5-frontend"}}}
			_, err := proveNoMQTT5Listener(release(c, p), c, now)
			return err
		},
		"a pod reading the listener's login": func() error {
			p := releasePod(c, "edge", "event-management")
			p.Spec.Containers = []container{{Name: "edge", Image: "registry.example/x:1",
				Env: envOf(t, `[{"env":[{"name":"U","valueFrom":{"secretKeyRef":{"name":"dci-acme-nats-mqtt5-listener"}}}]}]`)[0].Env}}
			_, err := proveNoMQTT5Listener(release(c, p), c, now)
			return err
		},
		"the Preview's activation running": func() error {
			p := releasePod(c, "admin", "event-management")
			p.Spec.Containers = []container{{Name: "broker-admin", Image: "registry.example/x:1",
				Env: envOf(t, `[{"env":[{"name":"DC_MQTT5_PREVIEW","value":"enabled"}]}]`)[0].Env}}
			_, err := proveNoMQTT5Listener(release(c, p), c, now)
			return err
		},
	} {
		require.Error(t, run(), name)
	}

	// The counterweights: a literal false door and an unrelated finished pod do not block.
	_, err = proveNoMQTT5Listener(withDM(func(dm *container) {
		dm.Env = envOf(t, `[{"env":[{"name":"DC_MQTT5_PREVIEW_ENABLED","value":"false"}]}]`)[0].Env
	}), c, now)
	require.NoError(t, err)
}

func TestAnEmptyRosterClearsOnlyWithTheProofOnBothReads(t *testing.T) {
	always := func(int) bool { return true }
	c, ok := newDrainRig(t).collect(t, func(r *drainRig) { r.none = always })
	require.True(t, ok)
	require.False(t, mqtt5Blocked(c, "acme"))
	require.True(t, mqtt5Blocked(c, "peer"))
	require.True(t, mqtt5Blocked(c.ForIncarnation(5), "acme"))

	for name, edit := range map[string]func(*drainRig){
		"an empty roster without the proof":            func(r *drainRig) {},
		"the proof lost on the second read":            func(r *drainRig) { r.none = func(read int) bool { return read == 1 } },
		"the proof first appearing on the second read": func(r *drainRig) { r.none = func(read int) bool { return read > 1 } },
		"the proof beside a listener": func(r *drainRig) {
			*r = *newDrainRig(t, "a")
			r.none = always
		},
		"the proof expired": func(r *drainRig) { r.none = always; r.valid = time.Now().Add(-time.Second) },
		"another closure": func(r *drainRig) {
			r.none = always
			other := r.closure
			other.Generation++
			r.served = &other
		},
	} {
		c, ok := newDrainRig(t).collect(t, edit)
		require.False(t, ok, name)
		require.True(t, mqtt5Blocked(c, "acme"), name)
	}
}
