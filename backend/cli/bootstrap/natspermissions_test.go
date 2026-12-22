// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	assets "github.com/devicechain-io/dc-deploy"
	"github.com/devicechain-io/dc-microservice/natsauth"
)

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

func TestTheBrokerPermissionsFileIncludesAffinityOnlyWhenEnabled(t *testing.T) {
	dir := t.TempDir()
	st := &State{Instance: "acme", EnabledAreas: []string{"device-state"},
		Values: map[string]string{"natsCalloutIssuerPublic": "AISSUER"}}
	read := func() []byte {
		t.Helper()
		require.NoError(t, writeBrokerPermissionsVarFile(dir, st))
		raw, err := os.ReadFile(filepath.Join(dir, brokerPermissionsVarFile))
		require.NoError(t, err)
		return raw
	}
	legacy := read()
	projection := map[string]any{"deviceAffinity": "off"}
	st.ValuesOverlay = map[string]any{"functionalAreas": map[string]any{"device-state": map[string]any{
		"config": map[string]any{"projection": projection},
	}}}
	require.Equal(t, legacy, read())
	projection["deviceAffinity"] = "on"
	var on struct {
		Users      string `json:"nats_service_users"`
		MaxPayload int    `json:"nats_max_payload"`
	}
	require.NoError(t, json.Unmarshal(read(), &on))
	require.Contains(t, on.Users, "$JS.API.STREAM.CREATE.acme_state-projection-v1-b00")
	require.Contains(t, on.Users, "$JS.API.CONSUMER.MSG.NEXT.acme_resolved-events.state-projection-relay-v1-resolved-events")
	require.Contains(t, on.Users, "acme.*.state-projection-v1-b15")
	require.Equal(t, (1<<20)+1024, on.MaxPayload)

	st.ValuesOverlay["instance"] = map[string]any{"config": map[string]any{"infrastructure": map[string]any{
		"nats": map[string]any{"streamMaxMsgSize": float64(2 << 20)},
	}}}
	require.NoError(t, json.Unmarshal(read(), &on))
	require.Equal(t, (2<<20)+1024, on.MaxPayload)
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

func TestBrokerCensusPermissionsRequireOptInAndCatalogue(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, catalogue := range []string{"", "release"} {
			dir := t.TempDir()
			st := &State{Instance: "acme", Values: map[string]string{"natsCalloutIssuerPublic": "AISSUER"}, releaseCatalogue: catalogue,
				ValuesOverlay: map[string]any{"claimReadinessCensus": map[string]any{"enabled": enabled}}}
			require.NoError(t, writeBrokerPermissionsVarFile(dir, st))
			raw, err := os.ReadFile(filepath.Join(dir, brokerPermissionsVarFile))
			require.NoError(t, err)
			var vars map[string]string
			require.NoError(t, json.Unmarshal(raw, &vars))
			var doc map[string]map[string]natsauth.Permissions
			require.NoError(t, json.Unmarshal([]byte(vars["nats_service_users"]), &doc))
			sys := doc[natsauth.SystemAccount][natsauth.SysUser]
			require.ElementsMatch(t, natsauth.SysPublishAllow(), sys.Publish.Allow)
			observer, present := doc[natsauth.SystemAccount][natsauth.ObserverUser]
			require.Equal(t, enabled && catalogue != "", present)
			if present {
				require.Equal(t, natsauth.PublisherCensusPermissions(), observer)
			}
			require.ElementsMatch(t, natsauth.SysSubscribeAllow(), sys.Subscribe.Allow)
		}
	}
}

func TestPublisherObserverCredentialRetiresWithGrants(t *testing.T) {
	dir := t.TempDir()
	st := &State{Instance: "acme", Values: map[string]string{"natsCalloutIssuerPublic": "AISSUER", "natsCalloutIssuerSeed": "seed", "natsSysPassword": "shared"},
		releaseCatalogue: "release", ValuesOverlay: map[string]any{"claimReadinessCensus": map[string]any{"enabled": true}}}
	render := func() (map[string]string, ownedSecret) {
		t.Helper()
		require.NoError(t, writeBrokerPermissionsVarFile(dir, st))
		raw, err := os.ReadFile(filepath.Join(dir, brokerPermissionsVarFile))
		require.NoError(t, err)
		var vars map[string]string
		require.NoError(t, json.Unmarshal(raw, &vars))
		secret, ok := calloutSecret(st)
		require.True(t, ok)
		return vars, secret
	}
	on, secret := render()
	password := secret.Data["observerPassword"]
	require.NotEmpty(t, password)
	require.NotEqual(t, st.Values["natsSysPassword"], password)
	require.NotEmpty(t, on["nats_observer_password_bcrypt"])
	require.NotContains(t, on["nats_service_users"], password)
	values, err := json.Marshal(authoringValues(st))
	require.NoError(t, err)
	require.NotContains(t, string(values), password)
	again, _ := render()
	require.Equal(t, on, again)
	st.ValuesOverlay = nil
	off, retired := render()
	require.NotContains(t, off, "nats_observer_password_bcrypt")
	require.NotContains(t, off["nats_service_users"], natsauth.ObserverUser)
	require.NotContains(t, off["nats_service_users"], "LEAFZ")
	require.NotContains(t, retired.Data, "observerPassword")
	require.NotContains(t, retired.Data, "observerPasswordBcrypt")
}
