// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
)

func TestPreviewProtectsItsBrokerSubjectsOnInstallAndUpgrade(t *testing.T) {
	door := messaging.MQTT5AuthorizeSubject("acme")
	inbox := messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal) + ".>"
	for _, retained := range []bool{false, true} {
		doc, err := brokerPermissionsJSON("acme", retained, nil, mqtt5BrokerOn, false)
		require.NoError(t, err)
		var users map[string]map[string]natsauth.Permissions
		require.NoError(t, json.Unmarshal([]byte(doc), &users))
		app := users[natsauth.AppAccount]
		_, shared := app[natsauth.ServiceUser]
		require.Equal(t, retained, shared)
		require.Contains(t, app[natsauth.MQTT5FrontendUser].Publish.Allow, door)
		require.Contains(t, app[natsauth.MQTT5FrontendUser].Subscribe.Allow, inbox)
		for user, perms := range app {
			require.NotNil(t, perms.Publish, user)
			require.NotNil(t, perms.Subscribe, user)
			if user != natsauth.MQTT5FrontendUser {
				require.Contains(t, perms.Publish.Deny, door, user)
			}
			if user != natsauth.LoginUser("device-management") {
				require.Contains(t, perms.Publish.Deny, inbox, user)
				require.Contains(t, perms.Subscribe.Deny, door, user)
			}
			if user != natsauth.MQTT5FrontendUser {
				require.Contains(t, perms.Subscribe.Deny, inbox, user)
			}
		}
	}
}

// The generated permissions reach the broker through a variable file, because the document is
// larger than a Windows command line. These pin the three things that make that safe: the file
// holds exactly the generated document, the instance root declares the variable it sets (an
// undeclared name in a var file is an error at best and a silently ignored default at worst), and
// a broker with no authentication leaves no stale file behind.

func TestTheBrokerPermissionsFileCarriesTheGeneratedDocument(t *testing.T) {
	dir := t.TempDir()
	st := &State{Instance: "acme", Values: map[string]string{"natsCalloutIssuerPublic": "AISSUER"}}
	require.NoError(t, writeBrokerPermissionsVarFile(dir, st))

	raw, err := os.ReadFile(filepath.Join(dir, brokerPermissionsVarFile))
	require.NoError(t, err)
	var vars map[string]string
	require.NoError(t, json.Unmarshal(raw, &vars))
	require.Len(t, vars, 1)

	want, err := BrokerPermissionsJSON("acme", false)
	require.NoError(t, err)
	require.Equal(t, want, vars["nats_service_users"])

	// And it is the document the broker module reads: JSON with the two accounts.
	var doc map[string]map[string]natsauth.Permissions
	require.NoError(t, json.Unmarshal([]byte(vars["nats_service_users"]), &doc))
	// 🔴 A RUN THAT HAS NO SHARED LOGIN (a fresh install, a retired instance) RENDERS NONE.
	require.NotContains(t, doc[natsauth.AppAccount], natsauth.ServiceUser)
	require.Contains(t, doc[natsauth.AppAccount], natsauth.LoginUser("device-management"))
	require.Contains(t, doc[natsauth.SystemAccount], natsauth.SysUser)

	// The size is the reason it is a file. If the document ever shrinks under a command line the
	// file is still correct, so this only fails loudly in the direction that matters: a document
	// that fits in a -var today and is on its way to not fitting.
	require.Greater(t, len(want), 8000, "the document is expected to be far larger than a comfortable command line")
}

// The one broker configuration that still has the shared login (the upgrade that introduces the
// per-area logins) renders its block, and only while the run's shared password is non-empty: the
// value that decides whether the broker and the document carry the login decides this too.
func TestTheBrokerPermissionsFileCarriesTheSharedLoginOnlyWhileTheRunHasOne(t *testing.T) {
	read := func(shared string) map[string]map[string]natsauth.Permissions {
		dir := t.TempDir()
		st := &State{Instance: "acme", Values: map[string]string{"natsCalloutIssuerPublic": "AISSUER", "natsServicePassword": shared}}
		require.NoError(t, writeBrokerPermissionsVarFile(dir, st))
		raw, err := os.ReadFile(filepath.Join(dir, brokerPermissionsVarFile))
		require.NoError(t, err)
		var vars map[string]string
		require.NoError(t, json.Unmarshal(raw, &vars))
		var doc map[string]map[string]natsauth.Permissions
		require.NoError(t, json.Unmarshal([]byte(vars["nats_service_users"]), &doc))
		return doc
	}
	require.Contains(t, read("pw")[natsauth.AppAccount], natsauth.ServiceUser)
	require.NotContains(t, read("")[natsauth.AppAccount], natsauth.ServiceUser)
}

func TestTheBrokerPermissionsFileIsRemovedWhenThereIsNoBrokerAuth(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, brokerPermissionsVarFile)
	require.NoError(t, os.WriteFile(path, []byte(`{"nats_service_users":"stale"}`), 0o600))

	require.NoError(t, writeBrokerPermissionsVarFile(dir, &State{Instance: "acme", Values: map[string]string{}}))
	_, err := os.Stat(path)
	require.True(t, os.IsNotExist(err), "a stale permissions file must not outlive the broker authentication it described")

	// Absent already is fine.
	require.NoError(t, writeBrokerPermissionsVarFile(dir, &State{Instance: "acme", Values: map[string]string{}}))
}

func TestTheInstanceRootDeclaresTheVariableTheFileSets(t *testing.T) {
	declared, err := rootDeclaredVars(assets.OpenTofuInstance())
	require.NoError(t, err)
	require.True(t, declared["nats_service_users"], "the instance root must declare nats_service_users")

	// The variable travels in a file, so it must NOT also be a -var: the same value twice is two
	// places to disagree, and the command-line copy is the one that breaks on Windows.
	raw, err := os.ReadFile("tofu.go")
	require.NoError(t, err)
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			continue
		}
		require.NotContains(t, trimmed, `"nats_service_users=`, "the permissions document must not be passed as a -var")
	}
}

func TestAnInvalidInstanceStopsTheFileFromBeingWritten(t *testing.T) {
	err := writeBrokerPermissionsVarFile(t.TempDir(), &State{Instance: "a.b", Values: map[string]string{"natsCalloutIssuerPublic": "AISSUER"}})
	require.Error(t, err)
}

func TestPreviewQueueFencesSurviveDisablingThePreview(t *testing.T) {
	for _, mode := range []mqtt5PreviewBroker{mqtt5BrokerOn, mqtt5BrokerDrain, mqtt5BrokerOff} {
		doc, err := brokerPermissionsJSON("acme", true, nil, mode, false)
		require.NoError(t, err)
		var users map[string]map[string]natsauth.Permissions
		require.NoError(t, json.Unmarshal([]byte(doc), &users))
		shared := users[natsauth.AppAccount][natsauth.ServiceUser]
		for _, lane := range messaging.MQTT5Lanes() {
			stream := messaging.MQTT5QueueStream("acme", lane)
			for _, verb := range []string{"STREAM.SNAPSHOT.", "STREAM.RESTORE.", "STREAM.PURGE.", "STREAM.MSG.GET.", "DIRECT.GET."} {
				require.Contains(t, shared.Publish.Deny, "$JS.API."+verb+stream, "broker mode %d", mode)
			}
		}
	}
}

type previewStreamNames struct {
	names <-chan string
	err   error
}

func (l previewStreamNames) Name() <-chan string { return l.names }
func (l previewStreamNames) Err() error          { return l.err }

func TestPreviewQueueFenceRemovalRequiresEveryStreamToBeAbsent(t *testing.T) {
	for _, state := range []struct {
		name   string
		stream string
		err    error
		want   bool
	}{
		{"last queue survives", messaging.MQTT5QueueStream("acme", messaging.MQTT5LaneReports), nil, false},
		{"ledger survives", messaging.MQTT5DecisionStream("acme"), nil, false},
		{"replay survives", messaging.MQTT5ReplayStream("acme"), nil, false},
		{"listing failed", "ordinary-stream", errors.New("listing incomplete"), false},
		{"every Preview stream was deleted", "ordinary-stream", nil, true},
	} {
		t.Run(state.name, func(t *testing.T) {
			names := make(chan string, 1)
			names <- state.stream
			close(names)
			require.Equal(t, state.want, mqtt5StreamsAbsent("acme", previewStreamNames{names: names, err: state.err}))
		})
	}

	st := &State{Instance: "acme", Values: map[string]string{"natsCalloutIssuerPublic": "AISSUER", "natsServicePassword": "shared"},
		mqtt5StreamsVerifiedAbsent: true}
	root := t.TempDir()
	require.NoError(t, writeBrokerPermissionsVarFile(root, st))
	raw, err := os.ReadFile(filepath.Join(root, brokerPermissionsVarFile))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "$JS.API.STREAM.SNAPSHOT."+messaging.MQTT5QueueStream("acme", messaging.MQTT5LaneEvents))
}
