// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package shareaccess answers dashboard-management's ownership question for a public dashboard
// share link (Preview): does the link's customer still exist, and which of the link's devices
// does it own, since when.
package shareaccess

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sharelink"
)

// Reader answers sharelink.EligibilityInput under the tenant in its context.
type Reader struct {
	RDB *rdb.RdbManager
	// MaxFutureSkew is the bound device-management's resolver puts on how far a device may date
	// a reading past its receipt. It moves each device's ReadableFrom forward (see
	// sharelink.ReadableFrom).
	MaxFutureSkew time.Duration
}

// Eligibility answers which of the named devices the customer owns, and from when the link may
// read each.
//
// A device is eligible when its row is live (and is the pinned incarnation when an id is
// given) and a live relationship of a TRACKED type runs from it to the customer: the same
// edge that puts the device in a customer-scoped member's view. Its ownership began at the
// earliest such edge's creation, or at its type's last change if later (a type made tracked
// after the edge existed brought the device into the customer's scope only then). A device
// owned before, moved away and back has a new edge, so its earlier period with this customer
// is not readable either: only the current, unbroken one is.
func (r Reader) Eligibility(ctx context.Context, in sharelink.EligibilityInput) (sharelink.EligibilityResult, error) {
	if !in.Valid() {
		return sharelink.EligibilityResult{}, errors.New("invalid share eligibility question")
	}
	db := r.RDB.DB(ctx)
	customers := db.Select("id", "token").Where("token = ?", in.Customer.Token)
	if in.Customer.ID > 0 {
		customers = customers.Where("id = ?", in.Customer.ID)
	}
	var found []model.Customer
	if err := customers.Limit(1).Find(&found).Error; err != nil {
		return sharelink.EligibilityResult{}, err
	}
	out := sharelink.EligibilityResult{Devices: []sharelink.DeviceEligibility{}}
	if len(found) == 0 {
		return out, nil
	}
	customer := found[0]
	out.CustomerID = int64(customer.ID)
	if len(in.Devices) == 0 {
		return out, nil
	}

	tokens := make([]string, 0, len(in.Devices))
	pinned := make(map[string]int64, len(in.Devices))
	for _, d := range in.Devices {
		tokens = append(tokens, d.Token)
		pinned[d.Token] = d.ID
	}
	var devices []model.Device
	if err := db.Select("id", "token").Where("token IN ?", tokens).Find(&devices).Error; err != nil {
		return sharelink.EligibilityResult{}, err
	}
	byID := make(map[uint]string, len(devices))
	ids := make([]uint, 0, len(devices))
	for _, d := range devices {
		if want := pinned[d.Token]; want > 0 && int64(d.ID) != want {
			continue
		}
		byID[d.ID] = d.Token
		ids = append(ids, d.ID)
	}
	if len(ids) == 0 {
		return out, nil
	}

	var edges []model.EntityRelationship
	if err := db.Preload("RelationshipType").
		Where("source_type = ? AND target_type = ?", string(entity.TypeDevice), string(entity.TypeCustomer)).
		Where("target_id = ? AND source_id IN ?", customer.ID, ids).
		Find(&edges).Error; err != nil {
		return sharelink.EligibilityResult{}, err
	}
	since := make(map[uint]time.Time, len(ids))
	for _, e := range edges {
		t := e.RelationshipType
		if t.ID == 0 || t.ID != e.RelationshipTypeId || !t.Tracked || e.TargetToken != customer.Token {
			continue
		}
		start := e.CreatedAt
		if t.UpdatedAt.After(start) {
			start = t.UpdatedAt
		}
		if current, ok := since[e.SourceId]; !ok || start.Before(current) {
			since[e.SourceId] = start
		}
	}
	for _, id := range ids {
		start, ok := since[id]
		if !ok {
			continue
		}
		out.Devices = append(out.Devices, sharelink.DeviceEligibility{
			ID: int64(id), Token: byID[id], ReadableFrom: sharelink.ReadableFrom(start.UTC(), r.MaxFutureSkew),
		})
	}
	return out, nil
}
