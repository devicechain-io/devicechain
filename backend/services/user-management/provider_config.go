// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/config"
)

const (
	profileEnv     = "DC_UM_PROFILE"
	providerEnv    = "DC_PROVIDER_IDENTITY_CONFIG"
	providerMount  = "/etc/provider-identity"
	providerBroker = "devicechain-fleet-identity-nats"
)

// Decide before dispatching instance operator commands or loading either
// instance document. An absent switch is the existing instance deployment.
func selectProviderProfile(args []string, lookup func(string) (string, bool)) (*config.ProviderIdentity, error) {
	mode, set := lookup(profileEnv)
	raw, supplied := lookup(providerEnv)
	if !set && !supplied {
		return nil, nil
	}
	if mode != "provider-identity" || len(args) != 1 {
		return nil, errors.New("expected provider-identity profile without instance commands")
	}
	for _, key := range []string{
		core.ENV_INSTANCE_ID, core.ENV_TENANT_ID, core.ENV_TENANT_NAME, core.ENV_MS_FUNCTIONAL_AREA,
		core.ENV_PROFILER_ADDRESS, config.SuperuserPasswordEnv, envIdentityPassword,
		mscfg.EnvNatsUser, mscfg.EnvNatsPassword, mscfg.EnvRdbUser, mscfg.EnvRdbPassword,
		envServiceTokenCeilingMode, envUnscopedClientCredentials,
	} {
		if _, present := lookup(key); present {
			return nil, fmt.Errorf("%s conflicts with provider identity", key)
		}
	}
	var cfg config.ProviderIdentity
	if err := core.LoadConfiguration([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

type providerInputs struct {
	database string
	cfg      mscfg.InstanceConfiguration
	password string
	cert     tls.Certificate
}

// Only the dedicated Secret projections are credential sources. Core uses
// InstanceId as the database and lock namespace, never a managed instance ID.
func readProviderInputs(dir string) (*providerInputs, error) {
	var in providerInputs
	var host, username, password, port string
	n := &in.cfg.Infrastructure.Nats
	n.Hostname, n.Port, n.StreamReplicas = providerBroker, 4222, 1
	n.Auth.User, n.Auth.IdentityAccount = "provider_um", true
	n.Tls.Enabled = true
	for name, dest := range map[string]*string{
		"db/host": &host, "db/database": &in.database, "db/port": &port,
		"db/username": &username, "db/password": &password,
		"broker/app-password": &n.Auth.Password, "broker/identity-password": &in.password,
		"broker/ca.crt": &n.Tls.Ca,
	} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || strings.TrimSpace(string(b)) == "" {
			return nil, fmt.Errorf("missing provider identity projection %s", name)
		}
		*dest = string(b)
	}
	if n.Auth.Password == in.password {
		return nil, errors.New("provider broker accounts require distinct passwords")
	}
	if _, err := n.TLSConfig(n.Hostname); err != nil {
		return nil, err
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 || core.ValidateToken(in.database) != nil || strings.ContainsAny(host, ",/ \\@\n\t") {
		return nil, errors.New("invalid provider database coordinates")
	}
	in.cfg.Persistence.Rdb = mscfg.DatastoreConfiguration{
		Type: "postgres", Configuration: map[string]any{
			"hostname": host, "port": number, "username": username, "password": password, "sslMode": "verify-full",
		},
	}
	root := &in.cfg.Infrastructure.Secrets
	if err := root.LoadRootKeyFile(filepath.Join(dir, "root-key")); err != nil {
		return nil, err
	}
	if _, err := root.DecodedRootKey(); err != nil {
		return nil, err
	}
	in.cert, err = tls.LoadX509KeyPair(filepath.Join(dir, "tls/tls.crt"), filepath.Join(dir, "tls/tls.key"))
	if err != nil {
		return nil, err
	}
	in.cfg.ApplyDefaults()
	return &in, nil
}
