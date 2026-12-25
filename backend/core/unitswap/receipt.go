// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package unitswap

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type Route string

// PhysicalRoutes returns the complete inventory in receipt order. Broker MQTT
// includes commands, responses, desired state and reports on its subjects.
// MQTT 5 has its own frontend queue and session. HTTP pull includes claims,
// acknowledgements and responses. OTA downloads have a separate HTTP path.
func PhysicalRoutes() []Route {
	return []Route{"MQTT", "MQTT5", "HTTP_PULL", "LORAWAN", "LWM2M", "SPARKPLUG", "OTA_DOWNLOAD"}
}

// Receipt acknowledges an owner transaction. Generation is zero for close
// and the committed Next generation for release.
type Receipt struct {
	Binding
	Owner      string
	Generation uint
	Routes     []Route
}

func NewReceipt(b Binding, owner string, generation uint) Receipt {
	return Receipt{Binding: b, Owner: owner, Generation: generation, Routes: PhysicalRoutes()}
}

// VerifyReceipt checks an authenticated owner's reply against the pinned
// operation and phase. The outbox owns consumption of the matching slot.
func VerifyReceipt(ctx context.Context, r Receipt, b Binding, owner string, generation uint) error {
	if err := b.Validate(ctx); err != nil {
		return err
	}
	if (owner != Commands && owner != Updates) || r.Owner != owner ||
		(generation != 0 && generation != b.Next) || r.Generation != generation || r.DeviceID != b.DeviceID {
		return ErrBlocked
	}
	if r.Tenant != b.Tenant {
		return ErrBlocked
	}
	if !sameIncarnation(r.Incarnation, b.Incarnation) {
		return ErrBlocked
	}
	if r.Expected != b.Expected || r.Next != b.Next {
		return ErrBlocked
	}
	if r.Operation != b.Operation {
		return ErrBlocked
	}
	routes := PhysicalRoutes()
	if len(r.Routes) != len(routes) {
		return ErrBlocked
	}
	for i, route := range r.Routes {
		if route != routes[i] {
			return ErrBlocked
		}
	}
	return nil
}

func sameIncarnation(a, b rdb.TenantIncarnation) bool {
	return a.Known && b.Known && a.Epoch.Equal(b.Epoch)
}

// ReadIncarnation pins the local erasure floor to the end of the transaction.
func ReadIncarnation(tx *gorm.DB, tenant string) (rdb.TenantIncarnation, error) {
	if err := controljournal.LockCaptureFence(tx); err != nil {
		return rdb.TenantIncarnation{}, err
	}
	at, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return rdb.TenantIncarnation{}, err
	}
	return controljournal.EvidenceIncarnation(tx, tenant, at)
}

func CheckIncarnation(tx *gorm.DB, b Binding) error {
	live, err := ReadIncarnation(tx, b.Tenant)
	if err != nil {
		return err
	}
	if !sameIncarnation(live, b.Incarnation) {
		return ErrBlocked
	}
	return nil
}
