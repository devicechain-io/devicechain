// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestLoadConfigurationRejectsOutOfRangeURLPorts(t *testing.T) {
	for _, tc := range []struct {
		resource, issuer int
		field            string
	}{
		{65536, 443, "resourceUrl"},
		{443, 65536, "issuerUrl"},
		{0, 443, "resourceUrl"},
		{8443, 0, "issuerUrl"},
		{443, 8443, ""},
		{8443, 443, ""},
		{1, 65535, ""},
	} {
		t.Run(fmt.Sprintf("%d/%d", tc.resource, tc.issuer), func(t *testing.T) {
			raw := fmt.Sprintf(`{"resourceUrl":"https://mcp.example.com:%d/mcp","issuerUrl":"https://as.example.com:%d"}`, tc.resource, tc.issuer)
			err := core.LoadConfiguration([]byte(raw), &McpConfiguration{})
			if tc.field == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.field)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name     string
		resource string
		issuer   string
		wantErr  bool
	}{
		{"both https ok", "https://mcp.example.com", "https://as.example.com/user-management", false},
		{"http localhost ok", "http://localhost:8080", "http://127.0.0.1:8080", false},
		{"missing resource rejected", "", "https://as.example.com", true},
		{"missing issuer rejected", "https://mcp.example.com", "", true},
		{"http non-localhost resource rejected", "http://mcp.example.com", "https://as.example.com", true},
		{"query in resource rejected", "https://mcp.example.com?x=1", "https://as.example.com", true},
		{"userinfo rejected", "https://u@mcp.example.com", "https://as.example.com", true},
		{"relative rejected", "/mcp", "https://as.example.com", true},
		// 🔴 A TRAILING SLASH IS A SECOND SPELLING OF ONE IDENTIFIER, AND EVERY
		// COMPARISON DOWNSTREAM IS EXACT. The metadata LOCATION normalises it away
		// (RFC 9728 §3.1 removes a terminating slash before inserting), but the
		// document's `resource` field and the token `aud` keep it — so a client that
		// found the document at the normalised location rejects it for naming a
		// different resource, and the audience check would refuse the token too.
		// Both fields are covered, because "the resource one is validated" is exactly
		// the shape of gap this pair exists to close.
		{"trailing slash in resource rejected", "https://mcp.example.com/api/mcp/", "https://as.example.com", true},
		{"trailing slash in issuer rejected", "https://mcp.example.com", "https://as.example.com/user-management/", true},
		// The counterweight: the same identifiers WITHOUT the slash still pass, so
		// the rule above is rejecting the slash rather than the path.
		{"the same identifiers without the slash are fine", "https://mcp.example.com/api/mcp", "https://as.example.com/user-management", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewMcpConfiguration()
			cfg.ResourceUrl, cfg.IssuerUrl = tc.resource, tc.issuer
			err := cfg.Validate()
			if tc.wantErr && err == nil {
				t.Errorf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidateLimits(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*McpConfiguration)
		wantErr bool
	}{
		{"defaults pass", func(*McpConfiguration) {}, false},
		{"negative batch cap rejected", func(c *McpConfiguration) { c.MaxBatchEntries = -1 }, true},
		{"negative rate rejected", func(c *McpConfiguration) { c.CallsPerSecond = -1 }, true},
		{"burst below batch cap rejected", func(c *McpConfiguration) { c.MaxBatchEntries = 50; c.CallsBurst = 49 }, true},
		{"burst equal to batch cap passes", func(c *McpConfiguration) { c.MaxBatchEntries = 50; c.CallsBurst = 50 }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewMcpConfiguration()
			cfg.ResourceUrl, cfg.IssuerUrl = "https://mcp.example.com", "https://as.example.com"
			tc.mutate(cfg)
			if err := cfg.Validate(); (err != nil) != tc.wantErr {
				t.Errorf("Validate() = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestDefaultsAreApplied(t *testing.T) {
	cfg := NewMcpConfiguration()
	if cfg.MaxBatchEntries != 16 || cfg.CallsPerSecond != 20 || cfg.CallsBurst != 40 {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
}

func TestAgentActuationDefaultsOff(t *testing.T) {
	cfg := NewMcpConfiguration()
	if cfg.AgentActuation.Enabled {
		t.Fatal("agent actuation defaults on")
	}
	cfg.AgentActuation.Enabled = true
	cfg.ApplyDefaults()
	if !cfg.AgentActuation.Enabled {
		t.Fatal("defaults reset an explicit enabled flag")
	}
}
