// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEdgeOutputSiteOnly(t *testing.T) {
	require.NoError(t, (*EdgeOutput)(nil).Validate())
	o := EdgeOutput{Address: "10.2.3.4:443", Path: "/site/events", CAFile: "ca.pem", SigningKeyFile: "site.key"}
	require.NoError(t, o.Validate())
	for _, addr := range []string{
		"site.example:443", "192.0.2.1:443", "127.0.0.1:443", "[::1]:443",
		"169.254.169.254:443", "[fd00:ec2::254]:443", "[::ffff:10.1.2.3]:443",
		"[fd01::1%eth0]:443", "10.2.3.4", "10.2.3.4:0", "10.2.3.4:65536", "10.2.3.4:443?x",
	} {
		bad := o
		bad.Address = addr
		require.Error(t, bad.Validate(), addr)
	}
	o.Address = "[fd01::1]:9443"
	require.NoError(t, o.Validate())
	for _, p := range []string{"", "relative", "//host", "/?x", "/#", "/%3f", "/../other", "/a\b", "/a b"} {
		bad := o
		bad.Path = p
		require.Error(t, bad.Validate(), p)
	}
	bad := o
	bad.CAFile = ""
	require.Error(t, bad.Validate())
	o.SigningKeyFile = ""
	require.Error(t, o.Validate())
}
