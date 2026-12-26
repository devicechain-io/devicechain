// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
)

// validConfig is a minimal document that passes Validate after ApplyDefaults. Each
// negative test starts from a copy and breaks exactly one field, so a failure names
// the constraint under test.
func validConfig() Configuration {
	return Configuration{
		InstanceId: "prod1",
		Local:      LocalConfiguration{StoreDir: "/var/lib/dc-edge-agent"},
		Uplink: UplinkConfiguration{
			BrokerURL:    "ssl://cloud.example.com:8883",
			Tenant:       "acme",
			GatewayToken: "site42-gw",
			Username:     "acme:cred-1",
			PasswordEnv:  "DC_EDGE_UPLINK_PASSWORD",
		},
	}
}

// loaded applies defaults then validates, mirroring core.LoadConfiguration's order.
func loaded(c Configuration) error {
	c.ApplyDefaults()
	return c.Validate()
}

func TestApplyDefaultsFillsZeroValues(t *testing.T) {
	c := validConfig()
	c.ApplyDefaults()
	if c.Local.ListenHost != "0.0.0.0" {
		t.Errorf("listenHost default = %q, want 0.0.0.0", c.Local.ListenHost)
	}
	if c.Local.ListenPort != 1883 {
		t.Errorf("listenPort default = %d, want 1883", c.Local.ListenPort)
	}
	if c.Uplink.ConnectTimeoutSeconds != 30 {
		t.Errorf("connectTimeoutSeconds default = %d, want 30", c.Uplink.ConnectTimeoutSeconds)
	}
	if c.Uplink.BackoffMinSeconds != 1 || c.Uplink.BackoffMaxSeconds != 60 {
		t.Errorf("backoff defaults = %d/%d, want 1/60", c.Uplink.BackoffMinSeconds, c.Uplink.BackoffMaxSeconds)
	}
	if c.Local.SpoolMaxBytes != DefaultSpoolMaxBytes {
		t.Errorf("spoolMaxBytes default = %d, want %d", c.Local.SpoolMaxBytes, DefaultSpoolMaxBytes)
	}
	if c.Local.MetricsPort == nil || *c.Local.MetricsPort != DefaultMetricsPort {
		t.Errorf("metricsPort default = %v, want %d", c.Local.MetricsPort, DefaultMetricsPort)
	}
}

// An explicit metricsPort of 0 (disabled) must be PRESERVED, not defaulted back to 9090 —
// that is the whole reason the field is a pointer (nil = omitted → default; 0 = off).
func TestMetricsPortZeroIsPreserved(t *testing.T) {
	c := validConfig()
	zero := 0
	c.Local.MetricsPort = &zero
	c.ApplyDefaults()
	if c.Local.MetricsPort == nil || *c.Local.MetricsPort != 0 {
		t.Errorf("explicit metricsPort 0 was overwritten to %v; a pointer must let 0 mean disabled", c.Local.MetricsPort)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("metricsPort 0 (disabled) should validate: %v", err)
	}
}

func TestApplyDefaultsDoesNotOverrideSetValues(t *testing.T) {
	c := validConfig()
	c.Local.ListenHost = "127.0.0.1"
	c.Local.ListenPort = 11883
	c.ApplyDefaults()
	if c.Local.ListenHost != "127.0.0.1" || c.Local.ListenPort != 11883 {
		t.Errorf("ApplyDefaults overrode set values: %q:%d", c.Local.ListenHost, c.Local.ListenPort)
	}
}

func TestValidateAcceptsValid(t *testing.T) {
	for _, scheme := range []string{"tcp", "ssl", "tls"} {
		c := validConfig()
		c.Uplink.BrokerURL = scheme + "://host:1883"
		if err := loaded(c); err != nil {
			t.Errorf("scheme %q: unexpected error: %v", scheme, err)
		}
	}
}

// Both halves of the optional local-auth credential set together is valid (the enabled
// case), and both omitted is valid (the open trusted-LAN default) — the both-or-neither
// rule rejects only a lone half (covered in TestValidateRejects).
func TestLocalAuthBothOrNeitherAccepts(t *testing.T) {
	both := validConfig()
	both.Local.Username = "edge"
	both.Local.PasswordEnv = "DC_EDGE_LOCAL_PASSWORD"
	if err := loaded(both); err != nil {
		t.Errorf("username+passwordEnv together should validate: %v", err)
	}
	// neither is the default validConfig() — already exercised by TestValidateAcceptsValid,
	// asserted here explicitly for the pairing.
	if err := loaded(validConfig()); err != nil {
		t.Errorf("neither username nor passwordEnv (open listener) should validate: %v", err)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Configuration)
		want   string
	}{
		{"missing instanceId", func(c *Configuration) { c.InstanceId = "" }, "instanceId is required"},
		{"bad instanceId grammar", func(c *Configuration) { c.InstanceId = "prod/1" }, "not token-safe"},
		{"instanceId leading dash", func(c *Configuration) { c.InstanceId = "-prod" }, "not token-safe"},
		{"missing tenant", func(c *Configuration) { c.Uplink.Tenant = "" }, "uplink.tenant is required"},
		{"bad tenant grammar", func(c *Configuration) { c.Uplink.Tenant = "ac.me" }, "uplink.tenant"},
		{"missing gatewayToken", func(c *Configuration) { c.Uplink.GatewayToken = "" }, "uplink.gatewayToken is required"},
		{"bad gatewayToken grammar", func(c *Configuration) { c.Uplink.GatewayToken = "gw/1" }, "uplink.gatewayToken"},
		{"missing username", func(c *Configuration) { c.Uplink.Username = "" }, "uplink.username and uplink.passwordEnv are required"},
		{"missing passwordEnv", func(c *Configuration) { c.Uplink.PasswordEnv = "" }, "uplink.username and uplink.passwordEnv are required"},
		// The README's old example name: it parses as no tenant at all, so the broker's callout
		// refuses it at CONNECT. It must fail at load instead.
		{"unprefixed username", func(c *Configuration) { c.Uplink.Username = "edge-site-42" }, "followed by the gateway credential's id"},
		{"username of another tenant", func(c *Configuration) { c.Uplink.Username = "other:cred-1" }, "followed by the gateway credential's id"},
		{"username with empty credential id", func(c *Configuration) { c.Uplink.Username = "acme:" }, "followed by the gateway credential's id"},
		{"missing storeDir", func(c *Configuration) { c.Local.StoreDir = "" }, "storeDir is required"},
		{"port out of range", func(c *Configuration) { c.Local.ListenPort = 70000 }, "out of range"},
		{"missing brokerUrl", func(c *Configuration) { c.Uplink.BrokerURL = "" }, "brokerUrl is required"},
		{"bad scheme", func(c *Configuration) { c.Uplink.BrokerURL = "http://host:80" }, "unsupported"},
		{"brokerUrl with credentials", func(c *Configuration) { c.Uplink.BrokerURL = "tcp://u:p@host:1883" }, "must not embed credentials"},
		{"brokerUrl no host", func(c *Configuration) { c.Uplink.BrokerURL = "tcp://:1883" }, "has no host"},
		{"brokerUrl no port", func(c *Configuration) { c.Uplink.BrokerURL = "tcp://host" }, "has no port"},
		{"backoff inverted", func(c *Configuration) {
			c.Uplink.BackoffMinSeconds = 30
			c.Uplink.BackoffMaxSeconds = 5
		}, "must be >= backoffMinSeconds"},
		{"spoolMaxBytes below floor", func(c *Configuration) { c.Local.SpoolMaxBytes = 1024 }, "below the"},
		{"metricsPort out of range", func(c *Configuration) { p := 70000; c.Local.MetricsPort = &p }, "out of range"},
		{"metricsPort negative", func(c *Configuration) { p := -1; c.Local.MetricsPort = &p }, "out of range"},
		{"local username without passwordEnv", func(c *Configuration) { c.Local.Username = "edge" }, "must be set together"},
		{"local passwordEnv without username", func(c *Configuration) { c.Local.PasswordEnv = "DC_EDGE_LOCAL_PASSWORD" }, "must be set together"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validConfig()
			tc.mutate(&c)
			err := loaded(c)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

// The port-out-of-range check must fire on the DEFAULTED value too: a document that
// omits listenPort gets 1883 (valid), so the guard must not reject the zero value
// as "out of range" before ApplyDefaults runs. LoadConfiguration guarantees that
// order; this pins it.
func TestPortDefaultIsValid(t *testing.T) {
	c := validConfig() // ListenPort left 0
	if err := loaded(c); err != nil {
		t.Fatalf("defaulted port should be valid: %v", err)
	}
}

// A config left over from the direct uplink still carries agentId. It must stop the agent,
// and the error must name what replaced it: an operator who upgraded did nothing wrong, and a
// bare "unknown field" does not tell them where the setting went. The control is the same
// document without agentId, which loads, so the refusal is about the key and nothing else.
func TestLeftoverAgentIdIsRefusedNamingItsReplacement(t *testing.T) {
	const rest = `"instanceId":"prod1","local":{"storeDir":"/var/lib/dc-edge-agent"},` +
		`"uplink":{"brokerUrl":"ssl://cloud.example.com:8883","tenant":"acme","gatewayToken":"site42-gw",` +
		`"username":"acme:cred-1","passwordEnv":"DC_EDGE_UPLINK_PASSWORD"}`
	var ok Configuration
	if err := core.LoadConfiguration([]byte("{"+rest+"}"), &ok); err != nil {
		t.Fatalf("the control document must load: %v", err)
	}
	for _, key := range []string{"agentId", "AgentID"} {
		var cfg Configuration
		err := core.LoadConfiguration([]byte(`{"`+key+`":"site42",`+rest+"}"), &cfg)
		if err == nil || !strings.Contains(err.Error(), "uplink.gatewayToken") {
			t.Errorf("leftover %s: err = %v, want a refusal naming uplink.gatewayToken", key, err)
		}
	}
}

func TestCommandsDownlinkIsOffByDefaultWithBoundedDefaults(t *testing.T) {
	c := validConfig()
	c.ApplyDefaults()
	if c.Commands.Enabled {
		t.Error("the command downlink must be opt-in")
	}
	if c.Commands.MaxAgeSeconds != DefaultCommandMaxAgeSeconds || c.Commands.RetryDelaySeconds != DefaultCommandRetryDelaySec ||
		c.Commands.InboxMaxBytes != DefaultCommandStreamBytes || c.Commands.ResponsesMaxBytes != DefaultCommandStreamBytes {
		t.Errorf("defaults = %+v", c.Commands)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("defaults do not validate: %v", err)
	}
}

func TestCommandsRejectsOutOfRangeSettings(t *testing.T) {
	cases := map[string]func(*Configuration){
		"maxAge above the ceiling":  func(c *Configuration) { c.Commands.MaxAgeSeconds = MaxCommandMaxAgeSeconds + 1 },
		"negative maxAge":           func(c *Configuration) { c.Commands.MaxAgeSeconds = -1 },
		"inbox below the floor":     func(c *Configuration) { c.Commands.InboxMaxBytes = MinCommandStreamBytes - 1 },
		"inbox above the ceiling":   func(c *Configuration) { c.Commands.InboxMaxBytes = MaxCommandStreamBytes + 1 },
		"responses below the floor": func(c *Configuration) { c.Commands.ResponsesMaxBytes = 1 },
		"negative retry delay":      func(c *Configuration) { c.Commands.RetryDelaySeconds = -1 },
		"no status report":          func(c *Configuration) { c.Status.Disabled = true },
	}
	for name, mutate := range cases {
		c := validConfig()
		c.Commands.Enabled = true
		c.ApplyDefaults()
		mutate(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "commands.") {
			t.Errorf("%s: Validate = %v, want a commands.* error", name, err)
		}
	}
}

func TestUpdateSettings(t *testing.T) {
	c := validConfig()
	if err := loaded(c); err != nil || c.Update.Enabled {
		t.Fatalf("the remote upgrade must be off by default: %v", err)
	}
	good := UpdateConfiguration{Enabled: true, TrustedKeysFile: "/etc/dc-edge-agent/keys.pem", DownloadOrigin: "https://dc.example.com"}
	for name, tc := range map[string]struct {
		change func(*UpdateConfiguration)
		ok     bool
	}{
		"complete":         {func(*UpdateConfiguration) {}, true},
		"no keys":          {func(u *UpdateConfiguration) { u.TrustedKeysFile = "" }, false},
		"no origin":        {func(u *UpdateConfiguration) { u.DownloadOrigin = "" }, false},
		"plain http":       {func(u *UpdateConfiguration) { u.DownloadOrigin = "http://dc.example.com" }, false},
		"with a path":      {func(u *UpdateConfiguration) { u.DownloadOrigin = "https://dc.example.com/x" }, false},
		"confirm too soon": {func(u *UpdateConfiguration) { u.ConfirmSeconds = 5 }, false},
	} {
		c := validConfig()
		c.Update = good
		tc.change(&c.Update)
		if err := loaded(c); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
