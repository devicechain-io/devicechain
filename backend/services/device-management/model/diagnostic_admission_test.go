// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func crashFixture(t *testing.T) (context.Context, *Api, *Device, *DeviceCredential) {
	t.Helper()
	ctx, api, _ := diagnosticAccessFixture(t)
	c, _ := auth.ClaimsFromContext(ctx)
	c.Authorities = append(c.Authorities, "device:write")
	api.DeviceSecretKey = testSecretKey
	require.NoError(t, api.RDB.Database.AutoMigrate(&DiagnosticQuota{}, &DiagnosticConsent{}, &rdb.PurgedTenant{},
		&DeviceType{}, &Device{}, &DeviceCredential{}, &DeviceReplacement{}, &UnitReplacement{}, &DeviceESIM{}))
	d := &Device{}
	d.Token = "fixture-device"
	require.NoError(t, api.RDB.DB(ctx).Create(d).Error)
	cred := seedCredential(t, api, ctx, d.Token, "fixture-credential", "fixture-access-example", true, nil)
	return ctx, api, d, cred
}

func TestCrashConsentCombinations(t *testing.T) {
	ctx, api, d, _ := crashFixture(t)
	for _, tc := range []struct {
		name           string
		tenant, device bool
	}{
		{"neither", false, false},
		{"tenant only", true, false},
		{"device only", false, true},
		{"both", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.tenant || tc.device {
				_, err := api.CrashConsent(ctx, nil, &tc.tenant)
				require.NoError(t, err)
				_, err = api.CrashConsent(ctx, &d.Token, &tc.device)
				require.NoError(t, err)
			}
			for target, want := range map[*string]bool{nil: tc.tenant, &d.Token: tc.device} {
				got, err := api.CrashConsent(ctx, target, nil)
				require.NoError(t, err)
				require.Equal(t, want, got)
			}
			accepted := false
			err := api.AdmitCrash(ctx, d.TenantId, d.Token, "fixture-access-example", nil, func(*gorm.DB, DiagnosticIdentity) error {
				accepted = true
				return nil
			})
			require.Equal(t, tc.tenant && tc.device, accepted, "admission effect")
			require.Equal(t, accepted, err == nil, "offer: %v", err)
		})
	}
}

func TestCrashAdmission(t *testing.T) {
	for _, name := range []string{
		"tenant withdrawn", "device withdrawn", "disabled device", "deleted device",
		"revoked credential", "expired credential", "another device", "another tenant", "wrong path",
		"missing bearer", "unknown bearer", "switch off", "unbound unit", "unit replaced",
		"unit release missing", "missing answer", "stale credential", "tenant reused", "swapped credential",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, api, d, c := crashFixture(t)
			db := api.RDB.DB(ctx)
			on, off := true, false
			for _, target := range []*string{nil, &d.Token} {
				_, err := api.CrashConsent(ctx, target, &on)
				require.NoError(t, err)
			}
			tenant, token, proof := d.TenantId, d.Token, "fixture-access-example"
			var first DiagnosticIdentity
			require.NoError(t, api.AdmitCrash(ctx, tenant, token, proof, nil, func(_ *gorm.DB, id DiagnosticIdentity) error {
				first = id
				return nil
			}))
			pin := &first
			switch name {
			case "tenant withdrawn", "device withdrawn":
				var target *string
				if name == "device withdrawn" {
					target = &d.Token
				}
				_, err := api.CrashConsent(ctx, target, &off)
				require.NoError(t, err)
				pin = nil // a second offer
				var rows []rdb.AuditEvent
				require.NoError(t, db.Where("table_name = ?", "diagnostic_consents").Order("id").Find(&rows).Error)
				require.Len(t, rows, 3)
				require.Contains(t, rows[2].EntityLabel, "enabled=false")
				require.NotEmpty(t, rows[2].Actor)
			case "disabled device":
				require.NoError(t, db.Model(d).Update("disabled_at", time.Now()).Error)
			case "deleted device":
				require.NoError(t, db.Delete(d).Error)
			case "revoked credential":
				require.NoError(t, db.Model(c).Update("enabled", false).Error)
			case "expired credential":
				require.NoError(t, db.Model(c).Update("expires_at", time.Unix(1, 0)).Error)
			case "another device":
				other := &Device{}
				other.Token = "fixture-other"
				require.NoError(t, db.Create(other).Error)
				proof = "fixture-other-device-example"
				seedCredential(t, api, ctx, other.Token, "fixture-other-credential", proof, true, nil)
				pin = nil
			case "another tenant":
				ctx = core.WithTenant(ctx, "other")
				tenant = "other"
			case "wrong path":
				tenant = "other"
			case "missing bearer":
				proof = ""
			case "unknown bearer":
				proof = "fixture-unknown"
			case "switch off":
				api.DiagnosticsPreview.CrashFiles = false
			case "unbound unit":
				require.NoError(t, db.Model(c).Update("replacement_generation", 1).Error)
				pin = nil
			case "unit replaced":
				swap := &DeviceReplacement{DeviceId: d.ID, RetiredCredentialTokens: []byte("[]")}
				require.NoError(t, db.Create(swap).Error)
				require.NoError(t, db.Model(c).Update("replacement_generation", swap.ID).Error)
				allowed, err := api.CrashConsent(ctx, &d.Token, nil)
				require.NoError(t, err)
				require.False(t, allowed, "fresh unit inherited consent")
				_, err = api.CrashConsent(ctx, &d.Token, &on)
				require.NoError(t, err)
			case "unit release missing":
				gen := uint(0)
				require.NoError(t, db.Create(&UnitReplacement{DeviceID: d.ID, Generation: &gen, Operation: "fixture"}).Error)
			case "missing answer":
				require.NoError(t, db.Migrator().DropTable(&UnitReplacement{}))
			case "stale credential":
				first.CredentialID++
			case "tenant reused":
				first.TenantEpoch = time.Unix(1, 0)
			case "swapped credential":
				proof = "fixture-replacement-example"
				seedCredential(t, api, ctx, token, "fixture-second", proof, true, nil)
			}
			err := api.AdmitCrash(ctx, tenant, token, proof, pin, func(*gorm.DB, DiagnosticIdentity) error {
				t.Fatal("refused offer reached acceptance")
				return nil
			})
			require.Error(t, err)
		})
	}
}

func TestCrashConsentRequiresLiveWriter(t *testing.T) {
	ctx, api, peer := diagnosticAccessFixture(t)
	on := true
	_, err := api.CrashConsent(ctx, nil, &on)
	require.ErrorIs(t, err, auth.ErrForbidden)
	c, _ := auth.ClaimsFromContext(ctx)
	c.Authorities = append(c.Authorities, "device:write")
	peer.err = errors.New("missing answer")
	_, err = api.CrashConsent(ctx, nil, &on)
	require.ErrorIs(t, err, auth.ErrForbidden)
}
