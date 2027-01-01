// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
)

// Two replicas get the same alarm step at the same moment, over and over: the phone gets one text
// each time, and the two together never pass the daily limit.
func TestSMSReplicasSubmitOnceOnPostgres(t *testing.T) {
	api, replica, ctx := escalationPostgres(t)
	ctx = core.WithTenant(ctx, "sms-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	p := newSMSProvider(t, nil)
	kek, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	require.NoError(t, err)
	const alarms, limit = 12, 9
	var notifiers []*PolicyNotifier
	for _, a := range []*model.Api{api, replica} {
		a.Secrets = secrets.NewStore(a.RDB.Database, kek)
		n := testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMS: p.adapter()})
		n.api, n.store, n.timeout = a, a, 10*time.Second
		notifiers = append(notifiers, n)
	}
	seedSMS(t, api, ctx, p.URL, limit)
	replica.SMS = api.SMS
	raised := time.Now().UTC()
	for i := range alarms {
		e := eventAt(dmcontract.AlarmEventRaised, "MAJOR", raised)
		e.AlarmToken = fmt.Sprintf("a%d", i)
		errs := make([]error, len(notifiers))
		var wg sync.WaitGroup
		for j, n := range notifiers {
			wg.Go(func() { errs[j] = n.Notify(ctx, e) })
		}
		wg.Wait()
		require.NoError(t, errors.Join(errs...))
		require.Equal(t, min(i+1, limit), p.posts(), "alarm %d", i)
	}
	var rows []model.SMSSend
	require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
	require.Len(t, rows, alarms)
}
