// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package cdtest gives tests outside package model the dispatch tables that a build
// which enforces claims reads for every command. PostgreSQL migrations create them,
// so a SQLite fixture has to build them itself. Only test files import it.
//
// Pattern-exempt: test support.
package cdtest

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"gorm.io/gorm"
)

// These mirror the columns of the model's own unexported types.
type dispatchReservation struct {
	TenantId                    string `gorm:"primaryKey"`
	Incarnation                 uint   `gorm:"primaryKey;autoIncrement:false"`
	RequestID                   string `gorm:"primaryKey"`
	ReservationID, WinningNonce string
	Sequence                    int64
	CommandID                   uint
	Device                      string
	Attempt, Original           string
	State                       string
	StartBefore                 time.Time
	SendHash                    []byte
	Rejected                    bool
}

func (dispatchReservation) TableName() string { return "command_dispatch_reservations" }

type handoffReceipt struct {
	TenantId         string `gorm:"primaryKey"`
	Incarnation      uint   `gorm:"primaryKey;autoIncrement:false"`
	RequestID        string `gorm:"primaryKey"`
	Phase            string `gorm:"primaryKey"`
	Sequence         int64
	Producer         string
	Envelope, Digest []byte
}

func (handoffReceipt) TableName() string { return "control_handoff_receipts" }

type externalRouteHistory struct {
	TenantId       string `gorm:"primaryKey"`
	PlacementGroup int64  `gorm:"primaryKey;autoIncrement:false"`
	PlacementEpoch int64  `gorm:"primaryKey;autoIncrement:false"`
	ErasureEpoch   int64  `gorm:"primaryKey;autoIncrement:false"`
	State          string
	Generation     int64
}

func (externalRouteHistory) TableName() string { return "control_external_route_history" }

type httpPullExclusion struct {
	TenantId                                     string `gorm:"primaryKey"`
	Route                                        string `gorm:"primaryKey"`
	State                                        string
	Generation                                   int64
	PlacementGroup, PlacementEpoch, ErasureEpoch int64
	ClosingAt                                    time.Time
	ClosedAt, ReopenedAt                         *time.Time
	EvidenceDigest                               []byte
	Actor, Reason                                string
}

func (httpPullExclusion) TableName() string { return "control_http_pull_exclusions" }

// Tables adds the control admission and dispatch tables. Call it on a fresh database,
// before tenant scoping is registered. It has the shape of sqlitetest.Prepare.
func Tables(t testing.TB, db *gorm.DB) {
	t.Helper()
	controltest.Tables(t, db)
	if err := db.AutoMigrate(&model.CommandUnit{}, &dispatchReservation{}, &handoffReceipt{},
		&externalRouteHistory{}, &httpPullExclusion{}, &model.CommandRouteExclusion{}); err != nil {
		t.Fatalf("command dispatch tables: %v", err)
	}
}
