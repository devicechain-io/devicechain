// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/test/writeradmission"
)

func TestClaimsV20DMWriterFloorRaise(t *testing.T) {
	db := postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcdmfloor%d", time.Now().UnixNano()), schema.Migrations).DB(core.WithSystemContext(t.Context()))
	writeradmission.FloorRaise(t, db, schema.ControlWriterFloor)
}

func TestClaimsV20DMWriterFloorRaisedAtStartup(t *testing.T) {
	id := fmt.Sprintf("dcdmstart%d", time.Now().UnixNano())
	conf := postgresRdbManagerUnstarted(t, id, schema.Migrations).InstanceConfig.Configuration
	logins := writeradmission.NewStartupLogins(t, conf, id, "device-management")
	writeradmission.Startup(t, logins, schema.ControlWriterFloor, func(login string) error {
		pod := postgresRdbManagerUnstarted(t, id, schema.Migrations)
		pod.InstanceConfig.Configuration["username"], pod.InstanceConfig.Configuration["password"] = login, writeradmission.StartupPassword
		pod.AfterMigrations = schema.ControlWriterFloor.AfterMigrations(id)
		return pod.ExecuteInitialize(context.Background())
	})
}
