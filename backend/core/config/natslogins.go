// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-microservice/streams"
)

// Environment variables the chart projects an area's own broker login into, from a Secret that
// only that area's Deployment mounts (deploy/helm/devicechain/templates/deployment.yaml).
const (
	EnvNatsUser            = "DC_NATS_USER"
	EnvNatsPassword        = "DC_NATS_PASSWORD"
	EnvNatsReplayUser      = "DC_NATS_REPLAY_USER"
	EnvNatsReplayPassword  = "DC_NATS_REPLAY_PASSWORD"
	EnvReplayCapabilityKey = "DC_REPLAY_CAPABILITY_KEY"

	NatsReplayRequester = "event-replay"
	NatsReplayResolver  = "event-replay-resolver"
)

// NatsAdminPrincipal names the broker-administration login. It belongs to no area: no Deployment
// mounts it. Its Secret is mounted only by the broker administrator's hook Job (the chart's
// pre-install/pre-upgrade dc-broker-admin), and it alone may create, update and delete streams and
// buckets.
const NatsAdminPrincipal = streams.BrokerAdmin

// natsLoginExemptAreas are the platform areas that never open a broker connection, so they have
// no login and mount no Secret. mcp fronts GraphQL over HTTP under the caller's own token;
// ai-inference calls model providers over HTTP; automation reads its peers over HTTP with an
// area-bound service token. None creates a NatsManager.
//
// 🔴 THE LIST IS OF EXEMPTIONS, NOT OF GRANTS. A new platform area (streams.PlatformAreas) gets a
// login, a Secret and a start-time requirement by default, and has to be named here to be let off.
// The failure that matters is an area that DOES use the broker and was forgotten, and this
// direction cannot produce one.
var natsLoginExemptAreas = []string{"mcp", "ai-inference", "automation"}

// NatsLoginAreas are the areas that hold a broker login of their own, sorted.
func NatsLoginAreas() []string {
	var out []string
	for _, a := range streams.PlatformAreas {
		if !slices.Contains(natsLoginExemptAreas, a) {
			out = append(out, a)
		}
	}
	slices.Sort(out)
	return out
}

// NeedsNatsLogin reports whether area is one that holds a broker login.
func NeedsNatsLogin(area string) bool {
	return streams.IsPlatformArea(area) && !slices.Contains(natsLoginExemptAreas, area)
}

// NatsLoginPrincipals are the area logins and the dedicated administration and replay logins.
func NatsLoginPrincipals() []string {
	return append(NatsLoginAreas(), NatsAdminPrincipal, NatsReplayRequester, NatsReplayResolver)
}

// NatsLoginGeneration is the generation the logins minted today carry. A rotation adds the next
// generation beside it and retires this one, so the username names which it is.
const NatsLoginGeneration = 1

// NatsLoginUser is the broker username of a principal's login: dc-<principal>-g<generation>.
func NatsLoginUser(principal string, generation int) string {
	return fmt.Sprintf("dc-%s-g%d", principal, generation)
}

// IsNatsLoginOf reports whether user is principal's login at some generation: exactly
// dc-<principal>-g<n>, n a positive decimal with no sign or leading zero.
//
// 🔴 NOT A PREFIX MATCH. "dc-<principal>-g" alone would let one principal's name pass as another's
// whenever a second principal is named the first plus "-g…": an area "event" beside an area
// "event-gateway" would accept dc-event-gateway-g1 as its own. No two principals are named that way
// today; this keeps that from being what the check rests on.
func IsNatsLoginOf(user, principal string) bool {
	gen, ok := strings.CutPrefix(user, "dc-"+principal+"-g")
	if !ok {
		return false
	}
	n, err := strconv.Atoi(gen)
	return err == nil && n >= 1 && strconv.Itoa(n) == gen
}

// ApplyAreaLogin makes this area connect as itself. It is called once, as the instance document is
// loaded, so every broker connection the process opens (the manager's, the affinity leader's, the
// presence canary's) presents the same login without each having to know about the change.
//
// A no-op when the document does not say the broker has per-area logins, and for an area that
// never connects (NeedsNatsLogin). Otherwise the login MUST be there, both halves: an area that
// started without one would fall back to the shared login, which is exactly what the split exists
// to end, and would do it silently.
func (a *NatsAuthConfiguration) ApplyAreaLogin(area string, getenv func(string) string) error {
	if !a.AreaLogins || !NeedsNatsLogin(area) {
		return nil
	}
	user, password := getenv(EnvNatsUser), getenv(EnvNatsPassword)
	if user == "" || password == "" {
		return fmt.Errorf("the instance configuration says the broker has a login for every area, and this "+
			"area (%s) has none: %s or %s is empty. They are projected from this area's own Secret "+
			"(dci-<instance>-nats-%s). Refusing to start rather than connect as the shared login",
			area, EnvNatsUser, EnvNatsPassword, area)
	}
	if !IsNatsLoginOf(user, area) {
		// Any generation of THIS area's login is legitimate (a rotation adds the next beside it); a
		// different name is a Secret that belongs to another principal, and connecting with it
		// would be exactly the cross-area credential this design removes.
		return fmt.Errorf("area %s was given the broker login %q, which is not one of its own "+
			"(dc-%s-g<generation>): the Secret mounted here belongs to another principal", area, user, area)
	}
	a.User, a.Password = user, password
	return nil
}

// ApplyAdminLogin makes the broker administrator connect as itself. It is the administrator's
// counterpart to ApplyAreaLogin, called by the administrator's own command after it loads the
// instance document (the administrator is not a functional area, so the load does not apply a
// login to it).
//
// A no-op when the document does not say the broker has per-area logins: the administrator then
// connects as the shared login the document carries, as every area does on such a broker.
// Otherwise the login MUST be there, both halves, and must be the administrator's own.
func (a *NatsAuthConfiguration) ApplyAdminLogin(getenv func(string) string) error {
	if !a.AreaLogins {
		return nil
	}
	user, password := getenv(EnvNatsUser), getenv(EnvNatsPassword)
	if user == "" || password == "" {
		return fmt.Errorf("the instance configuration says the broker has a login for every principal, and the "+
			"broker administrator has none: %s or %s is empty. They are projected from its own Secret "+
			"(dci-<instance>-nats-%s), which only the broker administrator's Job mounts. Refusing to connect "+
			"as the shared login", EnvNatsUser, EnvNatsPassword, NatsAdminPrincipal)
	}
	if !IsNatsLoginOf(user, NatsAdminPrincipal) {
		return fmt.Errorf("the broker administrator was given the broker login %q, which is not its own "+
			"(dc-%s-g<generation>): the Secret mounted here belongs to another principal", user, NatsAdminPrincipal)
	}
	a.User, a.Password = user, password
	return nil
}
