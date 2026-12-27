// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claims_dormant

// The shipped build cannot dispatch without PostgreSQL, so on SQLite this runs in the claims_dormant pass.
package processor

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/stretchr/testify/require"
)

// A device in its window asks whether it may install: the answer names that question.
func TestASyncIsAnsweredWithItsOwnId(t *testing.T) {
	now := time.Date(2026, 11, 2, 2, 30, 0, 0, time.UTC) // a Monday
	api := reportsAPI(t, now)
	api.AllowUnverified = true
	var sent []byte
	api.Desired = offerPublisher(func(body []byte) error { sent = body; return nil })
	ctx := core.WithTenant(t.Context(), "acme")
	art := model.Artifact{TokenReference: rdb.TokenReference{Token: "fw"}, Kind: model.KindFirmware,
		Name: "fw", Version: "1", Component: "firmware", Digest: "sha256:" + strings.Repeat("a", 64),
		SizeBytes: 1, State: model.StateAvailable, CompatibleProfiles: []byte(`["gateway"]`)}
	require.NoError(t, api.RDB.DB(ctx).Create(&art).Error)
	v, err := api.AssignArtifact(ctx, "dev-1", "fw")
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&model.UpdateAssignment{}).Where("id = ?", v.Assignment.ID).
		Update("install_window", `{"timezone":"UTC","slots":[{"day":"MONDAY","start":"02:00","durationMinutes":120}]}`).Error)
	require.NoError(t, api.RDB.DB(ctx).Model(&model.UpdateAttempt{}).Where("id = ?", v.Attempt.ID).Update("state", string(ota.StateVerified)).Error)
	ack := &ackRecorder{}
	newConsumer(t, api).handle(t.Context(), messaging.NewConsumedMessage(reportsSubject,
		[]byte(`{"v":1,"kind":"sync","bootId":"b","config":{"haveRevision":0},"syncId":"b-3"}`), 1, nil, ack))
	require.Equal(t, 1, ack.acks)
	require.Contains(t, string(sent), `"syncId":"b-3"`)
}
