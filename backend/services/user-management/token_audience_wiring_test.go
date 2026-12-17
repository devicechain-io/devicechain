// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/identity"
)

// 🔴 THIS TESTS THE CALLER, NOT THE FUNCTION. The authorization server's resource allowlist is
// proved in package identity by installing it on a Manager directly; nothing there shows that
// the Manager main builds is given the instance document's block. These build the Manager the
// way main does, through newIdentityManager.

func TestTheManagerBuiltLikeMainRunsTheInstancesTokenAudienceMode(t *testing.T) {
	build := func(block mscfg.TokenAudienceConfiguration) (*identity.Manager, error) {
		return newIdentityManager(nil, nil, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil,
			mscfg.InfrastructureConfiguration{TokenAudience: block}, mscfg.TokenAudienceObserve)
	}

	m, err := build(mscfg.TokenAudienceConfiguration{Enforcement: "enforce"})
	require.NoError(t, err)
	require.Equal(t, mscfg.TokenAudienceEnforce, m.ResourceEnforcement(),
		"the document's enforcement never reached the Manager main builds")

	// An absent block is the release default, enforce from v1.3.
	m, err = build(mscfg.TokenAudienceConfiguration{})
	require.NoError(t, err)
	require.Equal(t, mscfg.TokenAudienceEnforce, m.ResourceEnforcement())

	// Programmatic construction retains observe compatibility; documents refuse it at load.

	m, err = build(mscfg.TokenAudienceConfiguration{Enforcement: "observe"})
	require.NoError(t, err)
	require.Equal(t, mscfg.TokenAudienceObserve, m.ResourceEnforcement())
}

func TestTheManagerBuiltLikeMainRefusesAnInvalidTokenAudienceBlock(t *testing.T) {
	_, err := newIdentityManager(nil, nil, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil,
		mscfg.InfrastructureConfiguration{TokenAudience: mscfg.TokenAudienceConfiguration{Enforcement: "sometimes"}}, mscfg.TokenAudienceObserve)
	require.Error(t, err, "a block the loader would refuse was accepted at wiring")
}

// With a Microservice the counters are built on its registerer and its subsystem; a struct
// literal (as the break-glass build uses) has no registry and must not panic.
func TestTokenAudienceCountersAreBuiltFromTheMicroservice(t *testing.T) {
	ms := &core.Microservice{FunctionalArea: "user-management"}
	m, err := newIdentityManager(ms, nil, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil,
		mscfg.InfrastructureConfiguration{TokenAudience: mscfg.TokenAudienceConfiguration{Enforcement: "enforce"}}, mscfg.TokenAudienceObserve)
	require.NoError(t, err)
	require.Equal(t, mscfg.TokenAudienceEnforce, m.ResourceEnforcement())
}

// The scope rule comes from this service's environment, on a Manager built the way main builds
// it. The document cannot turn it on: it is mounted by pods that would not start on "enforce".
func TestTheScopeRuleComesFromTheEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value *string
		want  mscfg.TokenAudienceMode
	}{
		{"unset, as on a Deployment rendered before the setting existed", nil, mscfg.TokenAudienceObserve},
		{"observe", ptr("observe"), mscfg.TokenAudienceObserve},
		{"enforce", ptr("enforce"), mscfg.TokenAudienceEnforce},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envUnscopedClientCredentials, "")
			if tc.value == nil {
				require.NoError(t, os.Unsetenv(envUnscopedClientCredentials))
			} else {
				t.Setenv(envUnscopedClientCredentials, *tc.value)
			}
			mode, err := readUnscopedClientCredentials()
			require.NoError(t, err)
			// The document a v1.17 install wrote: the old key at the only value it took.
			m, err := newIdentityManager(nil, nil, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil,
				mscfg.InfrastructureConfiguration{TokenAudience: mscfg.TokenAudienceConfiguration{UnscopedClientCredentials: "observe"}}, mode)
			require.NoError(t, err)
			require.Equal(t, tc.want, m.UnscopedClientCredentials())
		})
	}
}

// A mode this build does not know stops startup, through main's own initializer.
func TestStartupRejectsAnUnknownScopeRule(t *testing.T) {
	old := Microservice
	t.Cleanup(func() { Microservice = old })
	Microservice = &core.Microservice{MicroserviceConfigurationRaw: []byte("{")}
	for _, invalid := range []string{"", "Enforce", "off"} {
		t.Setenv(envUnscopedClientCredentials, invalid)
		err := lifecycleCallbacks().Initializer.Postprocess(context.Background())
		require.ErrorContains(t, err, "DC_UNSCOPED_CLIENT_CREDENTIALS=")
	}
}

func ptr(s string) *string { return &s }
