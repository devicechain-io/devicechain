// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"errors"
	"strings"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
)

// The MQTT 5 listener is an opt-in Preview. An instance that never switched it on has nothing to
// drain, and holds must still be able to qualify there; but "nobody answered" is not that fact, so
// the absence is proven from what is deployed and is lost the moment any of it changes.
//
// Not read here, because user-management cannot: the broker's own login configuration (the census
// Role lists pods and reads nothing else, no Secret and no broker config). The broker is the
// strongest fact, since a listener cannot connect without its application login, so it is what the
// proof should grow into when something readable carries it. The closest fact readable today is
// the policy door. A listener gets no connection grant and no policy answer except from
// device-management's door, which is served only when DC_MQTT5_PREVIEW_ENABLED is set in the
// device-management container. With the door off in every pod, no listener under any name can
// open a session. Uncovered: a hand-provisioned login with the door enabled somewhere this census
// cannot see (a container that sets the variable in its image rather than its pod spec).

const (
	mqtt5DoorEnv    = "DC_MQTT5_PREVIEW_ENABLED"
	mqtt5EnvPrefix  = "DC_MQTT5_"
	mqtt5NameMarker = "mqtt5"
)

var errMQTT5ListenerPossible = errors.New("an MQTT 5 listener may be deployed")

// MQTT5Absence is the positive proof that no listener is deployed, good until ValidUntil.
type MQTT5Absence struct{ ValidUntil time.Time }

// Inventory is the roster a collector reads when the absence is proven: empty, with the proof set.
func (a MQTT5Absence) Inventory(closure cj.MQTT5Closure) MQTT5Inventory {
	return MQTT5Inventory{Closure: closure, NoListener: true, ValidUntil: a.ValidUntil}
}

// InClusterMQTT5Absence proves, on every call and never from a remembered answer, that this
// instance deploys no MQTT 5 listener. Any pod it cannot read, any unnamed source of the door's
// variable, any listener-looking workload or a qualified manifest that ships a listener image is an
// error that leaves the tenant unproven.
func InClusterMQTT5Absence() func(context.Context) (MQTT5Absence, error) {
	return func(ctx context.Context) (MQTT5Absence, error) {
		pods, err := listClusterPods(ctx)
		if err != nil {
			return MQTT5Absence{}, err
		}
		return proveNoMQTT5Listener(pods, loadCatalogue(censusMount), time.Now())
	}
}

func proveNoMQTT5Listener(pods []pod, catalogue *releasecatalogue.Catalogue, now time.Time) (MQTT5Absence, error) {
	if catalogue == nil || len(pods) == 0 {
		return MQTT5Absence{}, errors.New("no qualified manifest or no pods to prove an MQTT 5 listener absent from")
	}
	for _, image := range catalogue.Images {
		if strings.Contains(image.Name, mqtt5NameMarker) || strings.Contains(image.Repository, mqtt5NameMarker) {
			return MQTT5Absence{}, errMQTT5ListenerPossible
		}
	}
	var deviceManagement int
	for _, p := range pods {
		if terminalPod(p) {
			continue
		}
		var door bool
		for _, kind := range containerKinds(p) {
			for _, c := range kind.declared {
				isDM := c.Name == cj.DeviceManagement
				if isDM {
					door = true
				}
				if listenerLooking(c, isDM) {
					return MQTT5Absence{}, errMQTT5ListenerPossible
				}
			}
		}
		if door {
			deviceManagement++
		}
	}
	if deviceManagement == 0 {
		return MQTT5Absence{}, errors.New("no device-management pod to read the policy door from")
	}
	return MQTT5Absence{ValidUntil: now.Add(cj.MQTT5DrainLifetime)}, nil
}

// listenerLooking reports whether one container is, or could switch on, a listener. The
// device-management container is also held to the door's variable: any value but a literal false,
// or a source this census cannot read, counts as on.
func listenerLooking(c container, deviceManagement bool) bool {
	mentions := func(s string) bool { return strings.Contains(strings.ToLower(s), mqtt5NameMarker) }
	if !deviceManagement && (mentions(c.Name) || mentions(c.Image)) {
		return true
	}
	for _, arg := range c.Command {
		if !deviceManagement && mentions(arg) {
			return true
		}
	}
	for _, env := range c.Env {
		if env.Name == mqtt5DoorEnv {
			if deviceManagement && env.Value == "false" && env.ValueFrom.SecretKeyRef.Name == "" {
				continue
			}
			return true
		}
		if strings.HasPrefix(env.Name, mqtt5EnvPrefix) || mentions(env.ValueFrom.SecretKeyRef.Name) {
			return true
		}
	}
	for _, from := range c.EnvFrom {
		// A bulk source can carry the door's variable without naming it.
		if deviceManagement || mentions(from.SecretRef.Name) || mentions(from.ConfigMapRef.Name) {
			return true
		}
	}
	return false
}
