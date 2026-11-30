// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/eventtime"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An area-bound area (auth.IsAreaBoundCaller) is given its own reduced document, never the
// instance document, and the load a service runs at startup must choose that loader. These go
// through LoadInstanceConfigurationFrom for the reason the other load tests do: what has to be
// gated is the WIRING. config's own tests of AreaBoundInstanceConfiguration stay green if this
// function never calls it.

const areaBoundArea = "automation"

// reducedAutomationDoc is what the reducer writes for automation: endpoints, the database HOST,
// operational settings, no credential. It sets a non-default level and an audience base so the
// shared post-decode setup has something to show.
const reducedAutomationDoc = `{
  "infrastructure": {
    "nats": {"hostname": "dc-nats.dc-system", "port": 4222},
    "userManagement": {"hostname": "user-management", "port": 8080, "internalPort": 8081},
    "logging": {"level": "warn"},
    "tokenAudience": {"areaBaseUrl": "https://iot.example.com/api", "mcpResources": ["https://iot.example.com/api/mcp"]}
  },
  "persistence": {"rdb": {"type": "postgres", "configuration": {"hostname": "dc-postgres", "port": 5432}}}
}`

// The secret values planted in the rich documents below. No error may contain them.
const (
	plantedDBPassword   = "s3cr3t-db-password-planted"
	plantedNatsPassword = "s3cr3t-nats-password-planted"
	plantedAreaPassword = "the-areas-own-login-password"
)

// richDocs are otherwise-valid instance documents, each carrying one KNOWN credential key: the
// ordinary strict loader accepts every one of them (proved below), so a refusal for automation
// can only come from the area-bound loader. An unknown key would not prove that: today's loader
// already refuses it.
var richDocs = map[string]string{
	"database password": `{
  "infrastructure": {"nats": {"hostname": "dc-nats.dc-system", "port": 4222},
                     "userManagement": {"hostname": "user-management", "port": 8080}},
  "persistence": {"rdb": {"type": "postgres", "configuration":
                  {"hostname": "dc-postgres", "port": 5432, "username": "dc", "password": "` + plantedDBPassword + `"}}}
}`,
	"shared broker login": `{
  "infrastructure": {"nats": {"hostname": "dc-nats.dc-system", "port": 4222,
                              "auth": {"user": "dc_service", "password": "` + plantedNatsPassword + `"}},
                     "userManagement": {"hostname": "user-management", "port": 8080}}
}`,
}

// keepProcessState restores what a load changes process-wide: the log level and the event
// wire format. Each test first moves both off what the document would set, so a load that
// skipped the setup cannot pass by leaving them alone.
func keepProcessState(t *testing.T) {
	t.Helper()
	keepGlobalLevel(t)
	t.Cleanup(func() { require.NoError(t, eventtime.SetProducerWireFormat(eventtime.DefaultWireFormat)) })
	zerolog.SetGlobalLevel(zerolog.DebugLevel)
	require.NoError(t, eventtime.SetProducerWireFormat(eventtime.WireLegacy))
}

// newAreaBoundService is automation's serving pod as the chart starts it: its area, its instance,
// and its own database login in the environment (DC_RDB_USER / DC_RDB_PASSWORD, which a serving pod
// of automation must have), so a load that gets past the decode succeeds and one that fails was
// refused by the decode.
func newAreaBoundService(t *testing.T) *Microservice {
	t.Helper()
	t.Setenv(config.EnvRdbUser, "acme_"+areaBoundArea)
	t.Setenv(config.EnvRdbPassword, plantedAreaPassword)
	ms := &Microservice{InstanceId: "acme", FunctionalArea: areaBoundArea, Readiness: NewReadinessGate()}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	return ms
}

// The roster this file relies on: automation is area-bound, and the ordinary area used as the
// counterweight is not. Without this a change to the roster would quietly turn every test below
// into a test of the ordinary loader.
func TestTheAreasUnderTestAreWhatTheyClaim(t *testing.T) {
	require.True(t, auth.IsAreaBoundCaller(areaBoundArea))
	require.False(t, auth.IsAreaBoundCaller("event-management"))
}

// The reduced document loads, and the shared setup after the decode runs on this path too:
// log level, event wire format, the document assigned, the audience policy installed for the
// service's own area.
func TestAnAreaBoundAreaLoadsItsReducedDocumentAndRunsTheSharedSetup(t *testing.T) {
	keepProcessState(t)
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, areaBoundArea)
	ms := newAreaBoundService(t)
	require.Error(t, ms.Readiness.AudiencePolicy().Admit(claimsWithAud("https://iot.example.com/api/mcp"), auth.PlaneGraphQL),
		"precondition: the closed default refuses the MCP audience")

	require.NoError(t, ms.LoadInstanceConfigurationFrom(instanceDoc(t, reducedAutomationDoc)))

	assert.Equal(t, "dc-nats.dc-system", ms.InstanceConfiguration.Infrastructure.Nats.Hostname, "the document is assigned")
	assert.Equal(t, "dc-postgres", ms.InstanceConfiguration.Persistence.Rdb.Configuration["hostname"])
	assert.Equal(t, zerolog.WarnLevel, zerolog.GlobalLevel(), "the document's log level is applied")
	assert.Equal(t, eventtime.WireCompact, eventtime.ProducerWireFormat(), "the (defaulted) wire format is applied")
	assert.Equal(t, "compact", ms.InstanceConfiguration.Infrastructure.Messaging.WireFormat, "defaults ran")
	// The closed default the gate starts with refuses an MCP-bound token; the document's policy
	// admits it, so this passes only if the policy was installed.
	assert.NoError(t, ms.Readiness.AudiencePolicy().Admit(claimsWithAud("https://iot.example.com/api/mcp"), auth.PlaneGraphQL),
		"the document's audience policy is installed")
	assert.Empty(t, ms.InstanceConfiguration.Infrastructure.Nats.Auth.Password)
	// The database login is the area's own, from its environment: the reduced document carries none.
	assert.Equal(t, "acme_automation", ms.InstanceConfiguration.Persistence.Rdb.Configuration["username"])
	assert.Equal(t, plantedAreaPassword, ms.InstanceConfiguration.Persistence.Rdb.Configuration["password"])
}

// 🔴 THE GATE. The instance document, carrying a credential the area must never hold, is refused
// for automation; the same document loads for an ordinary area, so the refusal is the area-bound
// loader's and not the strict loader's. The refusal names the path, never the value, and leaves
// nothing behind: no configuration, no process setting moved.
func TestAnAreaBoundAreaRefusesTheInstanceDocument(t *testing.T) {
	for name, doc := range richDocs {
		t.Run(name, func(t *testing.T) {
			keepProcessState(t)

			t.Setenv(ENV_MS_FUNCTIONAL_AREA, "event-management")
			ordinary := &Microservice{FunctionalArea: "event-management"}
			require.NoError(t, ordinary.LoadInstanceConfigurationFrom(instanceDoc(t, doc)),
				"the counterweight: an ordinary area accepts this document")

			zerolog.SetGlobalLevel(zerolog.DebugLevel)
			require.NoError(t, eventtime.SetProducerWireFormat(eventtime.WireLegacy))
			t.Setenv(ENV_MS_FUNCTIONAL_AREA, areaBoundArea)
			ms := newAreaBoundService(t)
			err := ms.LoadInstanceConfigurationFrom(instanceDoc(t, doc))
			require.Error(t, err)
			msg := err.Error()
			assert.Contains(t, msg, "must not be given")
			assert.Contains(t, msg, "password", "the refused path is named")
			assert.NotContains(t, msg, plantedDBPassword)
			assert.NotContains(t, msg, plantedNatsPassword)

			assert.Equal(t, config.InstanceConfiguration{}, ms.InstanceConfiguration, "a refused load leaves no configuration")
			assert.Equal(t, zerolog.DebugLevel, zerolog.GlobalLevel(), "a refused load changes no level")
			assert.Equal(t, eventtime.WireLegacy, eventtime.ProducerWireFormat(), "a refused load changes no wire format")
		})
	}
}

// The other refusals reach the service's load too: a case variant of an accepted key (which
// encoding/json would match), a repeated key, and an empty or whitespace document (which the
// ordinary loader reads as "no overrides").
func TestAnAreaBoundAreaRefusesMalformedDocuments(t *testing.T) {
	for name, doc := range map[string]string{
		"case variant": strings.Replace(reducedAutomationDoc, `"logging"`, `"Logging"`, 1),
		"repeated key": strings.Replace(reducedAutomationDoc, `"logging": {"level": "warn"}`,
			`"logging": {"level": "warn"}, "logging": {"level": "debug"}`, 1),
		"empty":      "",
		"whitespace": " \n\t ",
	} {
		t.Run(name, func(t *testing.T) {
			keepProcessState(t)
			t.Setenv(ENV_MS_FUNCTIONAL_AREA, areaBoundArea)
			ms := newAreaBoundService(t)
			err := ms.LoadInstanceConfigurationFrom(instanceDoc(t, doc))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "area document for automation", "the area-bound loader refused it")
			assert.Equal(t, config.InstanceConfiguration{}, ms.InstanceConfiguration)
			assert.Equal(t, zerolog.DebugLevel, zerolog.GlobalLevel())
		})
	}
}

// The discriminator is the environment, as every pod has it; a Microservice built as a struct
// literal with only the field set is held to the same loader, and the two disagreeing is
// refused rather than settled in favour of the ordinary loader.
func TestTheAreaBoundLoaderIsChosenByEitherNaming(t *testing.T) {
	doc := richDocs["database password"]

	t.Run("environment only", func(t *testing.T) {
		keepProcessState(t)
		t.Setenv(ENV_MS_FUNCTIONAL_AREA, areaBoundArea)
		ms := &Microservice{}
		err := ms.LoadInstanceConfigurationFrom(instanceDoc(t, doc))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must not be given")
	})
	t.Run("field only", func(t *testing.T) {
		keepProcessState(t)
		t.Setenv(ENV_MS_FUNCTIONAL_AREA, "")
		ms := newAreaBoundService(t)
		err := ms.LoadInstanceConfigurationFrom(instanceDoc(t, doc))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must not be given")
	})
	t.Run("disagreeing", func(t *testing.T) {
		keepProcessState(t)
		t.Setenv(ENV_MS_FUNCTIONAL_AREA, "event-management")
		ms := newAreaBoundService(t)
		err := ms.LoadInstanceConfigurationFrom(instanceDoc(t, reducedAutomationDoc))
		require.Error(t, err)
		// The decode's own refusal, not the database login's (which also refuses a disagreement,
		// later and for its own reason): the area-bound document is not loaded for another area.
		assert.Contains(t, err.Error(), "an area-bound area's document is not loaded for another area")
		assert.Equal(t, config.InstanceConfiguration{}, ms.InstanceConfiguration)
	})
}

// Ordinary areas are untouched: a reduced document still loads for them (it is a valid
// instance document), and a retired key is still accepted and discarded by the ordinary loader
// rather than refused as the area-bound one would.
func TestAnOrdinaryAreaKeepsTheOrdinaryLoader(t *testing.T) {
	keepProcessState(t)
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, "event-management")
	ms := &Microservice{FunctionalArea: "event-management"}
	require.NoError(t, ms.LoadInstanceConfigurationFrom(instanceDoc(t, reducedAutomationDoc)))
	assert.Equal(t, zerolog.WarnLevel, zerolog.GlobalLevel())

	retired := strings.Replace(reducedAutomationDoc, `"logging": {"level": "warn"},`,
		`"logging": {"level": "warn"}, "metrics": {"httpPort": 9090},`, 1)
	ms = &Microservice{FunctionalArea: "event-management"}
	require.NoError(t, ms.LoadInstanceConfigurationFrom(instanceDoc(t, retired)), "an ordinary area still retires the key")

	t.Setenv(ENV_MS_FUNCTIONAL_AREA, areaBoundArea)
	bound := newAreaBoundService(t)
	err := bound.LoadInstanceConfigurationFrom(instanceDoc(t, retired))
	require.Error(t, err, "an area-bound area's document never carries a retired key, so it is refused")
	assert.Contains(t, err.Error(), "infrastructure.metrics.httpPort")
}
