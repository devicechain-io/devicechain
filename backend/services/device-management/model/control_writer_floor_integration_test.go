// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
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
