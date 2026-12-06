// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"

	dmproto "github.com/devicechain-io/dc-device-management/proto"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/entityevent"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog/log"
)

// The kinds of device fact an affinity pod hands to a bucket owner.
const (
	FactOwnership = "ownership"
	FactDeletion  = "deletion"
)

// FactHandoff forwards one device fact (kind, the tenant, the device, and the fact's own
// payload) to the owner of the device's projection bucket, and returns nil only once the owner
// has committed it. msg is the fact's delivery, which the handoff keeps from redelivering while
// it waits (msg.InProgress), so waiting for an owner spends no delivery.
type FactHandoff func(ctx context.Context, msg messaging.Message, kind, tenant, device string) error

// handOffAffinityFact settles a fact this pod cannot apply because another pod owns its
// device's bucket: acknowledged once the owner applied it, otherwise deferred with a delayed nak.
func handOffAffinityFact(ctx context.Context, handoff FactHandoff, msg messaging.Message, kind, tenant, device string) {
	if handoff != nil {
		err := handoff(ctx, msg, kind, tenant, device)
		if err == nil {
			_ = msg.Ack()
			return
		}
		log.Warn().Err(err).Str("kind", kind).Str("tenant", tenant).Str("device", device).
			Msg("Unable to hand a device fact to its bucket owner; deferring it")
	}
	deferAffinityFact(msg)
}

// ApplyHandedOffFact is the owner's half: it applies a fact another pod forwarded, exactly as
// that pod's processor would have, on ctx (which carries the fact's tenant). Both appliers are
// ordered by the fact's own time, so a fact applied twice — a lost reply, retried — is a no-op
// the second time.
func ApplyHandedOffFact(ctx context.Context, api *model.Api, kind string, payload []byte) error {
	switch kind {
	case FactOwnership:
		fact, err := dmproto.UnmarshalDeviceOwnershipChangedEvent(payload)
		if err != nil {
			return err
		}
		_, err = api.ApplyDeviceOwnership(ctx, fact.DeviceToken, fact.Anchors, fact.ChangedTime, fact.DeviceIncarnation)
		return err
	case FactDeletion:
		fact, err := entityevent.UnmarshalEntityDeletedEvent(payload)
		if err != nil {
			return err
		}
		_, err = api.ApplyDeviceDeleted(ctx, fact.EntityToken, uint64(fact.EntityId), fact.DeletedTime)
		return err
	default:
		return fmt.Errorf("unknown handed-off fact kind %q", kind)
	}
}
