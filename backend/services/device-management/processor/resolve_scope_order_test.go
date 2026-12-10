// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

// Measurement validation runs before the SQL snapshot for its anchors.
func TestAnInvalidMeasurementReadsOnlyItsProfileFromTheDatabase(t *testing.T) {
	rig := newCountingResolveRig(t, true, nil)
	rig.resetCounters()

	_, reason, err := rig.rez.ResolveEvent(rig.ctx, tempEvent("not-a-number"))
	if err == nil || reason != uint(resolvedevent.FailureReason_Invalid) {
		t.Fatalf("resolve = (reason %d, %v), want Invalid", reason, err)
	}
	for _, s := range rig.statements() {
		if strings.Contains(s, "entity_relationships") || strings.Contains(s, "entity_group") {
			t.Errorf("an invalid measurement read the database beyond its profile: %s", s)
		}
	}
	if len(rig.statements()) == 0 {
		t.Fatal("the invalid measurement made no database read at all; the caches were not empty")
	}
}

// The same through the CachedApi with a real database: with the caches empty and the
// relationships table gone, an invalid measurement is still Invalid, and a valid one fails
// on the relationships read. The second is the counterweight: it shows the relationship
// read really does fail in this rig.
func TestThroughTheCachesAnInvalidMeasurementWinsOverARelationshipFailure(t *testing.T) {
	rig := newCountingResolveRig(t, false, nil)
	if err := rig.db.Migrator().DropTable(&model.EntityRelationship{}); err != nil {
		t.Fatalf("drop relationships: %v", err)
	}
	if _, reason, err := rig.rez.ResolveEvent(rig.ctx, tempEvent("not-a-number")); err == nil ||
		reason != uint(resolvedevent.FailureReason_Invalid) {
		t.Errorf("invalid measurement = (reason %d, %v), want Invalid", reason, err)
	}
	if _, reason, err := rig.rez.ResolveEvent(rig.ctx, tempEvent("21")); err == nil ||
		reason != uint(resolvedevent.FailureReason_ApiCallFailed) {
		t.Errorf("valid measurement = (reason %d, %v), want ApiCallFailed from the relationships read", reason, err)
	}
}

// failingRelationships is an api whose tracked-relationship read fails, and whose profile
// declares temp an integer.
type failingRelationships struct {
	model.DeviceManagementApi
}

func (failingRelationships) ProfileResolutionByDeviceType(context.Context, uint) (model.ProfileResolution, error) {
	return model.NewProfileResolution(model.ProfileScope{},
		[]*model.MetricDefinition{{MetricKey: "temp", DataType: string(model.MetricInt)}}), nil
}

func (failingRelationships) EventScope(context.Context, uint) (model.EventScopeSnapshot, error) {
	return model.EventScopeSnapshot{}, errors.New("relationships unavailable")
}

// Failures are reported in the order they were: an invalid measurement is Invalid even
// when its relationships could not be read.
func TestAnInvalidMeasurementWinsOverARelationshipFailure(t *testing.T) {
	rez := NewEventResolver(1, failingRelationships{}, "disabled", EventTimePolicy{}, nil, nil, nil, nil, nil, nil)
	ctx := core.WithTenant(context.Background(), "acme")
	_, reason, err := rez.HandleEvent(ctx, &model.Device{}, tempEvent("abc"))
	if err == nil || reason != uint(resolvedevent.FailureReason_Invalid) {
		t.Fatalf("resolve = (reason %d, %v), want Invalid", reason, err)
	}
}
