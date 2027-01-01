// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// The table the migration builds keeps one row for one step, and keeps tenants apart: another
// tenant's row under the same numbers must neither block a text nor stand for it.
func TestSMSStepIsUniquePerTenantOnPostgres(t *testing.T) {
	api, base := channelPostgres(t)
	a, b := core.WithTenant(base, "sms-"+rand.Text()), core.WithTenant(base, "sms-"+rand.Text())
	row := func(edit func(*SMSSend)) *SMSSend {
		s := &SMSSend{ChannelID: 1, AlarmToken: "a1", CycleUs: 7, Step: "RAISED", StepRef: 7,
			ReservedAt: time.Now().UTC(), Status: SMSSending}
		if edit != nil {
			edit(s)
		}
		return s
	}
	insert := func(ctx context.Context, edit func(*SMSSend)) error { return api.RDB.DB(ctx).Create(row(edit)).Error }
	require.NoError(t, insert(a, nil))
	require.NoError(t, insert(b, nil), "another tenant's row took this tenant's step")
	require.True(t, rdb.IsUniqueViolation(insert(a, nil)))
	for name, edit := range map[string]func(*SMSSend){
		"channel": func(s *SMSSend) { s.ChannelID = 2 },
		"alarm":   func(s *SMSSend) { s.AlarmToken = "a2" },
		"cycle":   func(s *SMSSend) { s.CycleUs = 8 },
		"step":    func(s *SMSSend) { s.Step = "ESCALATED" },
		"ref":     func(s *SMSSend) { s.StepRef = 8 },
	} {
		require.NoError(t, insert(a, edit), name)
	}
	require.NoError(t, api.RDB.DB(a).Create(&SMSDaily{Day: "2027-01-01", Ceiling: 1}).Error)
	require.NoError(t, api.RDB.DB(b).Create(&SMSDaily{Day: "2027-01-01", Ceiling: 1}).Error)
}
