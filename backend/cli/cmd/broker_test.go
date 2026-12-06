// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestBrokerPermissionsPrintsExternalAffinityGrantsAndPayloadGuidance(t *testing.T) {
	oldInstance := brokerPermissionsInstance
	brokerPermissionsInstance = "acme"
	t.Cleanup(func() { brokerPermissionsInstance = oldInstance })
	flags := brokerPermissionsCmd.Flags()
	require.NoError(t, flags.Set("device-state-affinity", "true"))
	require.NoError(t, flags.Set("resolved-event-shard-groups", "2"))
	t.Cleanup(func() {
		_ = flags.Set("device-state-affinity", "false")
		flags.Lookup("device-state-affinity").Changed = false
		_ = flags.Set("resolved-event-shard-groups", "0")
		flags.Lookup("resolved-event-shard-groups").Changed = false
	})
	var out, diagnostics bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&diagnostics)
	require.NoError(t, runBrokerPermissions(cmd, nil))
	var users map[string]map[string]natsauth.Permissions
	require.NoError(t, json.Unmarshal(out.Bytes(), &users))
	app := users[natsauth.AppAccount]
	sources, buckets := messaging.ProjectionFeeds("acme", &config.NatsShardGroupsConfiguration{
		Count: 2, Suffixes: []string{streams.ResolvedEvents},
	})
	for _, feed := range append(sources, buckets...) {
		consumer := feed.Stream + "." + feed.Durable
		require.Contains(t, app[natsauth.AdminUser].Publish.Allow, "$JS.API.CONSUMER.DURABLE.CREATE."+consumer)
	}
	for _, feed := range buckets {
		require.Contains(t, app[natsauth.AdminUser].Publish.Allow, "$JS.API.STREAM.CREATE."+feed.Stream)
		require.Contains(t, app[natsauth.LoginUser("device-state")].Publish.Allow, feed.Filter)
		require.Contains(t, app[natsauth.LoginUser("user-management")].Publish.Allow, "$JS.API.STREAM.PURGE."+feed.Stream)
	}
	ledger, ledgerFilter := messaging.ProjectionPurgeLedger("acme")
	require.Contains(t, app[natsauth.AdminUser].Publish.Allow, "$JS.API.STREAM.CREATE."+ledger)
	require.Contains(t, app[natsauth.LoginUser("user-management")].Publish.Allow, ledgerFilter)
	require.Contains(t, diagnostics.String(), "max_payload")
	require.Contains(t, diagnostics.String(), "1049600")
}

// The document `dcctl broker permissions` prints is the document dcctl gives the broker it
// installs: one generator, two readers. Compared as parsed JSON so indentation is not the test.
func TestBrokerPermissionsPrintsWhatTheInstallGivesTheBroker(t *testing.T) {
	printed, err := brokerPermissionsDocument("acme", "", nil, false)
	require.NoError(t, err)
	installed, err := bootstrap.BrokerPermissionsJSON("acme", false)
	require.NoError(t, err)

	var a, b any
	require.NoError(t, json.Unmarshal(printed, &a))
	require.NoError(t, json.Unmarshal([]byte(installed), &b))
	require.Equal(t, b, a)
	require.True(t, bytes.Contains(printed, []byte("dc-device-management-g1")))
}

func TestBrokerPermissionsRequiresDedicatedReplayLogins(t *testing.T) {
	const subject = "acme.internal.event-replay.resolve"
	disabled, err := brokerPermissionsDocument("acme", "", nil, false)
	require.NoError(t, err)
	require.Contains(t, string(disabled), "dc-event-replay-g1")
	require.NotContains(t, string(disabled), subject)

	enabled, err := brokerPermissionsDocument("acme", "", nil, false, brokerPermissionOptions{replay: true})
	require.NoError(t, err)
	require.Contains(t, string(enabled), subject)

	_, err = brokerPermissionsDocument("acme", "", nil, true, brokerPermissionOptions{replay: true})
	require.ErrorContains(t, err, "transitional shared broker login to be retired")
}

func TestBrokerPermissionsProfileLimitsTheLogins(t *testing.T) {
	full, err := brokerPermissionsDocument("acme", "full", nil, false)
	require.NoError(t, err)
	small, err := brokerPermissionsDocument("acme", "ingest-only", nil, false)
	require.NoError(t, err)
	require.Less(t, len(small), len(full))
	require.Contains(t, string(full), "dc-event-processing-g1")
	require.NotContains(t, string(small), "dc-event-processing-g1", "an area outside the profile must not get a login's block")
	// The administrator and system logins are not area logins: they are always present. The shared
	// login is in no document unless it is asked for.
	require.Contains(t, string(small), "dc-broker-admin-g1")
	require.Contains(t, string(small), "dc_sys")
	require.NotContains(t, string(small), "dc_service")
	require.NotContains(t, string(full), "dc_service")
}

func TestBrokerPermissionsRefusesWhatItCannotResolve(t *testing.T) {
	_, err := brokerPermissionsDocument("acme", "no-such-profile", nil, false)
	require.Error(t, err)
	_, err = brokerPermissionsDocument("a.b", "", nil, false)
	require.Error(t, err, "an instance id that is not one subject token must be refused")

	brokerPermissionsInstance = ""
	err = runBrokerPermissions(brokerPermissionsCmd, nil)
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "--instance-id"))
}

// The transitional shared login is printed only when asked for, with or without a profile, and
// the installed document agrees with the printed one in both modes.
func TestBrokerPermissionsPrintsTheSharedLoginOnlyOnRequest(t *testing.T) {
	for _, profile := range []string{"", "ingest-only"} {
		with, err := brokerPermissionsDocument("acme", profile, nil, true)
		require.NoError(t, err)
		require.Contains(t, string(with), "dc_service", "profile %q", profile)
		without, err := brokerPermissionsDocument("acme", profile, nil, false)
		require.NoError(t, err)
		require.NotContains(t, string(without), "dc_service", "profile %q", profile)
	}
	printed, err := brokerPermissionsDocument("acme", "", nil, true)
	require.NoError(t, err)
	installed, err := bootstrap.BrokerPermissionsJSON("acme", true)
	require.NoError(t, err)
	var a, b any
	require.NoError(t, json.Unmarshal(printed, &a))
	require.NoError(t, json.Unmarshal([]byte(installed), &b))
	require.Equal(t, b, a)
}
