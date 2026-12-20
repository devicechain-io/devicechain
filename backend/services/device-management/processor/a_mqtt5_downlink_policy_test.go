// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"os"
	"strings"
	"testing"
	"time"

	frontend "github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/eclipse/paho.golang/packets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// migrateControlPolicy creates what the door reads to learn a tenant's control mode. The owner
// tables hold no row here, so they need no more than the columns the read names.
func migrateControlPolicy(t *testing.T, db *gorm.DB) {
	t.Helper()
	db = db.WithContext(core.WithSystemContext(t.Context()))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &controljournal.Policy{}, &controljournal.ActivationStage{}))
	for _, ddl := range []string{
		"ALTER TABLE control_admission_policies ADD COLUMN activation_epoch bigint",
		"CREATE TABLE control_activation_identities (tenant_id text PRIMARY KEY)",
		"CREATE TABLE control_activation_releases (tenant_id text, incarnation bigint, epoch bigint)",
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}
}

// 🔴 A listener that can enforce must still serve a tenant that stays in SHADOW. Nothing is
// injected here: the listener is built by frontend.New over the authorizer the binary uses, the
// answer comes from device-management's responder over the sealed door, under both broker logins'
// real permissions, and the responder reads the owner's policy tables through the cached API it
// has in production.
func TestMQTT5DownlinksFollowTheStoredPolicy(t *testing.T) {
	rig := newPreviewDoorRig(t)
	db := rig.resolver.db.WithContext(core.WithSystemContext(t.Context()))
	// RecheckDownlinks is what New does itself in a build that can enforce.
	addr, _ := startPreviewListener(t, rig, (*frontend.Server).RecheckDownlinks)

	commands := messaging.DeviceScopedSubject(previewInstance, "acme", messaging.SubjectDeviceCommands, "dev")
	socket := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)
	sub := packets.NewControlPacket(packets.SUBSCRIBE)
	sub.Content.(*packets.Subscribe).PacketID = 7
	sub.Content.(*packets.Subscribe).Subscriptions = []packets.SubOptions{{Topic: strings.ReplaceAll(commands, ".", "/")}}
	require.NoError(t, socket.SetDeadline(time.Now().Add(5*time.Second)))
	_, err := sub.WriteTo(socket)
	require.NoError(t, err)
	_, err = packets.ReadPacket(socket)
	require.NoError(t, err)

	receive := func(body string) error {
		require.NoError(t, rig.admin.Publish(commands, []byte(body)))
		require.NoError(t, socket.SetDeadline(time.Now().Add(5*time.Second)))
		p, err := packets.ReadPacket(socket)
		if err != nil {
			return err
		}
		pub, ok := p.Content.(*packets.Publish)
		require.True(t, ok, "the listener ended a SHADOW session with packet type %d", p.Type)
		require.Equal(t, body, string(pub.Payload))
		return nil
	}
	mode := func() control.Mode {
		m, err := rig.authorizer.DownlinkMode(t.Context(), "acme")
		if err != nil {
			return ""
		}
		return m
	}
	require.NoError(t, receive("no policy row"), "a tenant without a policy is in SHADOW")
	require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, requested, effective, revision) VALUES ('acme', 'INHERIT', 'SHADOW', 1), ('peer', 'SHADOW', 'SHADOW', 1)").Error)
	require.Equal(t, control.ModeShadow, mode())
	require.NoError(t, receive("inherited SHADOW"))

	// The activation stages the tenant. The open session and its CONNECT grant both predate it.
	require.NoError(t, db.Exec("INSERT INTO control_activation_stages (tenant_id, prepared_epoch, prepared_revision) VALUES ('acme', 17, 2)").Error)
	require.Empty(t, mode(), "a staged tenant has no SHADOW answer")
	peer, err := rig.authorizer.DownlinkMode(t.Context(), "peer")
	require.NoError(t, err)
	require.Equal(t, control.ModeShadow, peer, "another tenant's stage must not reach this one")
	// The answer already held runs out within its lease. The count only ends a listener that
	// never asks again.
	var refused error
	for i := 0; refused == nil && i < 200; i++ {
		if refused = receive("after the stage"); refused == nil {
			time.Sleep(50 * time.Millisecond)
		}
	}
	require.Error(t, refused, "the listener never asked again")
	require.NotErrorIs(t, refused, os.ErrDeadlineExceeded, "the refused session was left open")
	require.NoError(t, db.Exec("DELETE FROM control_activation_stages").Error)
	require.Equal(t, control.ModeShadow, mode())
	require.NoError(t, db.Migrator().DropTable("control_admission_policies"))
	require.Empty(t, mode(), "an unreadable policy is not SHADOW")
}
