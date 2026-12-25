// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
)

// The stream and bucket catalog is enforced only for a Deployed microservice
// (core/messaging, catalog.go). Both constructors must set the flag.
// If it stopped setting the flag, every service would start unenforced and every test
// would stay green, because each one builds a struct literal (Deployed false). The
// catalog's start-time refusal would then be a check no production pod runs.
func TestNewMicroserviceIsDeployed(t *testing.T) {
	if ms := NewMicroservice(NewNoOpLifecycleCallbacks()); !ms.Deployed {
		t.Fatal("NewMicroservice built a microservice that is not Deployed: the stream and bucket " +
			"catalog would not be enforced in production")
	}
}

func TestStandaloneConfigurationIsIndependentOfInstanceMounts(t *testing.T) {
	keepGlobalLevel(t)
	t.Setenv(ENV_MS_FUNCTIONAL_AREA, "device-management")
	t.Setenv(ENV_INSTANCE_ID, "instance")
	var cfg config.InstanceConfiguration
	cfg.Infrastructure.Nats.Hostname = "private"
	ms := NewStandaloneMicroservice(NewNoOpLifecycleCallbacks(), "user-management", "identity", cfg)
	if err := ms.Initialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !ms.Deployed || ms.FunctionalArea != "user-management" || ms.InstanceId != "identity" ||
		ms.InstanceConfiguration.Infrastructure.Nats.Hostname != "private" || ms.MetricsRegisterer() == nil {
		t.Fatal("standalone process lost its deployment identity, configuration or registry")
	}
	instance := NewMicroservice(NewNoOpLifecycleCallbacks())
	if instance.standalone || instance.FunctionalArea != "device-management" || instance.InstanceId != "instance" {
		t.Fatal("instance constructor lost environment or skipped instance loading")
	}
}
