// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/rs/zerolog/log"
)

// applyAreaDatabaseLogin replaces the instance's relational-store credential in cfg with this
// area's own login, for a serving pod of an area that holds one (config.NeedsAreaDatabaseLogin).
//
// The area is read the way the rest of the load reads it, from DC_MS_FUNCTIONAL_AREA, and also from
// ms.FunctionalArea, which NewMicroservice copies from it and a struct-literal Microservice may carry
// alone. Either one naming an area with a login of its own makes the login mandatory, and the two
// naming different areas is refused rather than resolved in favour of the one that needs nothing:
// that disagreement is exactly how a pod of one area would end up holding another's credential.
func (ms *Microservice) applyAreaDatabaseLogin(cfg *config.InstanceConfiguration, getenv func(string) string) error {
	envArea := getenv(ENV_MS_FUNCTIONAL_AREA)
	area := envArea
	if area == "" {
		area = ms.FunctionalArea
	}
	if envArea != "" && ms.FunctionalArea != "" && envArea != ms.FunctionalArea &&
		(config.NeedsAreaDatabaseLogin(envArea) || config.NeedsAreaDatabaseLogin(ms.FunctionalArea)) {
		return fmt.Errorf("%s names area %q but this service is %q; an area's own database login is "+
			"not applied for another area", ENV_MS_FUNCTIONAL_AREA, envArea, ms.FunctionalArea)
	}
	instance := ms.InstanceId
	if instance == "" {
		instance = getenv(ENV_INSTANCE_ID)
	}
	return cfg.Persistence.Rdb.ApplyAreaDatabaseLogin(instance, area, getenv)
}

// PrepareMigrate readies ms for an area's `migrate` command, the body of its migration Job: it
// loads the mounted document for config.PurposeMigrate (the instance's own database login, which
// owns the schema) and this area's own configuration, and nothing else. For an area-bound area that
// document is the area's reduced MIGRATE document, loaded by the area-bound loader for that purpose
// (decodeInstanceDocument), which refuses the instance document and the runtime one. It builds no manager and
// opens no listener; service.RunMigrate does the rest.
//
// It refuses, before reading anything:
//   - an invalid instance id, as a serving start does;
//   - an area whose serving pods migrate themselves: such an area has no migration Job, and
//     running one would race its own pods' migrations;
//   - an environment carrying the area's runtime login (DC_RDB_USER / DC_RDB_PASSWORD). The Job is
//     the one process that must sign in as the schema's owner, so a Job that was given the
//     runtime login is mis-rendered, and is stopped rather than left to guess which it is.
//
// It is decided BEFORE Microservice.Run, by the area's main, so a Job never starts a server.
func (ms *Microservice) PrepareMigrate() error {
	return ms.PrepareMigrateFrom(InstanceConfigPath, MicroserviceConfigDir)
}

// PrepareMigrateFrom is PrepareMigrate against explicit mount paths, for the tests of this wiring.
func (ms *Microservice) PrepareMigrateFrom(instancePath, microserviceDir string) error {
	if err := ValidateToken(ms.InstanceId); err != nil {
		return fmt.Errorf("invalid instance id (%s): %w", ENV_INSTANCE_ID, err)
	}
	if !config.NeedsAreaDatabaseLogin(ms.FunctionalArea) {
		return fmt.Errorf("area %q has no migration Job: its serving pods sign in as the instance and "+
			"migrate their own schema", ms.FunctionalArea)
	}
	for _, name := range []string{config.EnvRdbUser, config.EnvRdbPassword} {
		if _, set := os.LookupEnv(name); set {
			return fmt.Errorf("%s is set in the migration Job of %s. The Job migrates as the instance's "+
				"own login and must never be given the area's runtime login; the chart renders neither "+
				"variable for it", name, ms.FunctionalArea)
		}
	}
	// The chart mounts the migrate document's volume OPTIONALLY, so a Secret that is missing, or that
	// lacks the `instance` key, leaves the file absent and the Job here, rather than a pod pending on
	// its volume until the hook's deadline. The name is the chart's devicechain.areaConfigSecret
	// (purpose migrate), which dcctl writes as areaConfigSecretName.
	if _, err := os.Stat(instancePath); errors.Is(err, fs.ErrNotExist) && auth.IsAreaBoundCaller(ms.FunctionalArea) {
		return fmt.Errorf("the migration Job of %s has no document at %s: the Secret dci-%s-config-%s-migrate is "+
			"missing from the instance namespace, or has no `instance` key. It holds the instance document "+
			"reduced to its database configuration. Run the upgrade with `dcctl upgrade`, which writes it, or "+
			"create it before the install or upgrade", ms.FunctionalArea, instancePath, ms.InstanceId, ms.FunctionalArea)
	}
	if err := ms.loadInstanceConfiguration(instancePath, config.PurposeMigrate, &log.Logger); err != nil {
		return err
	}
	return ms.LoadMicroserviceConfigurationFrom(microserviceDir)
}
