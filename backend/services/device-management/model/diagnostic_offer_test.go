// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func offerFixture(t *testing.T) (*Api, *gorm.DB, *Device, *DeviceCredential, func(CrashOffer) (CrashReservation, error)) {
	t.Helper()
	ctx, api, d, cred := crashFixture(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&DiagnosticRequest{}, &DiagnosticAttempt{}, &DiagnosticDeletion{}, &secrets.Secret{}))
	on := true
	for _, target := range []*string{nil, &d.Token} {
		_, err := api.CrashConsent(ctx, target, &on)
		require.NoError(t, err)
	}
	device := core.WithTenant(t.Context(), d.TenantId)
	return api, api.RDB.DB(ctx), d, cred, func(o CrashOffer) (CrashReservation, error) {
		return sendCrashOffer(api, device, d.TenantId, d.Token, o)
	}
}

func sendCrashOffer(api *Api, ctx context.Context, tenant, token string, o CrashOffer) (CrashReservation, error) {
	var pin DiagnosticIdentity
	const proof = "fixture-access-example"
	err := api.AdmitCrash(ctx, tenant, token, proof, nil, func(_ *gorm.DB, id DiagnosticIdentity) error {
		pin = id
		return nil
	})
	if err != nil {
		return CrashReservation{}, err
	}
	kp, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	if err != nil {
		return CrashReservation{}, err
	}
	_, a := diagnosticInput(pin.DeviceID, rand.Text())
	a.TenantId = tenant
	return api.OfferCrash(ctx, token, proof, pin, o, a, secrets.NewStore(api.RDB.Database, kp))
}

func TestCrashOfferLostReply(t *testing.T) {
	_, db, _, _, offer := offerFixture(t)
	o := CrashOffer{"sample", "crash", 42, strings.Repeat("a", 64)}
	first, err := offer(o)
	require.NoError(t, err)
	require.NotEmpty(t, first.AttemptID)
	require.NotNil(t, first.LeaseUntil)
	again, err := offer(o)
	require.NoError(t, err)
	require.Equal(t, first, again)
	var q DiagnosticQuota
	require.NoError(t, db.Take(&q).Error)
	require.EqualValues(t, 1, q.ChargedFiles)
	for _, change := range []CrashOffer{
		{o.ID, o.Kind, 43, o.SHA256}, {o.ID, o.Kind, 42, strings.Repeat("b", 64)},
	} {
		_, err = offer(change)
		require.ErrorIs(t, err, ErrDiagnosticStale)
	}
	o.ID = "competing"
	_, err = offer(o)
	require.ErrorIs(t, err, ErrDiagnosticLimit)
}

func TestCrashOfferReplacement(t *testing.T) {
	api, db, d, c, offer := offerFixture(t)
	o := CrashOffer{"sample", "crash", 42, strings.Repeat("a", 64)}
	_, err := offer(o)
	require.NoError(t, err)
	swap := &DeviceReplacement{DeviceId: d.ID, RetiredCredentialTokens: []byte("[]")}
	require.NoError(t, db.Create(swap).Error)
	require.NoError(t, db.Model(c).Update("replacement_generation", swap.ID).Error)
	on := true
	_, err = api.CrashConsent(db.Statement.Context, &d.Token, &on)
	require.NoError(t, err)
	_, err = offer(o)
	require.ErrorIs(t, err, ErrDiagnosticStale)
}

func TestCrashOfferWithdrawn(t *testing.T) {
	api, db, d, _, offer := offerFixture(t)
	o := CrashOffer{"sample", "crash", 42, strings.Repeat("a", 64)}
	_, err := offer(o)
	require.NoError(t, err)
	off := false
	_, err = api.CrashConsent(db.Statement.Context, &d.Token, &off)
	require.NoError(t, err)
	_, err = offer(o)
	require.Error(t, err)
}

func TestCrashOfferFull(t *testing.T) {
	_, db, _, _, offer := offerFixture(t)
	require.NoError(t, db.Model(&DiagnosticQuota{}).Where("charged_files = 0").Update("charged_files", 100).Error)
	_, err := offer(CrashOffer{"sample", "crash", 42, strings.Repeat("a", 64)})
	require.ErrorIs(t, err, ErrDiagnosticLimit)
	var n int64
	require.NoError(t, db.Model(&DiagnosticAttempt{}).Count(&n).Error)
	require.Zero(t, n)
}
