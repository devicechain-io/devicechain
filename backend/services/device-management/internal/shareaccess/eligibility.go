// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package shareaccess

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"gorm.io/gorm"
)

type Reader struct {
	RDB *rdb.RdbManager
}

// Eligible checks the live customer incarnation and the tracked ownership
// of every exact, enabled device incarnation in the frozen manifest.
func (reader Reader) Eligible(ctx context.Context, input sharelink.Eligibility) (bool, error) {
	if !input.Valid() {
		return false, errors.New("invalid share eligibility read")
	}
	db := reader.RDB.DB(ctx)
	customer := input.Customer
	var existing model.Customer
	if err := db.Select("id").Where("id = ? AND token = ?", customer.ID, customer.Token).Take(&existing).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if len(input.Devices) == 0 {
		return true, nil
	}
	ids := make([]int64, 0, len(input.Devices))
	expected := make(map[int64]string, len(input.Devices))
	for _, d := range input.Devices {
		ids = append(ids, d.ID)
		expected[d.ID] = d.Token
	}
	tracked := db.Model(&model.EntityRelationshipType{}).Select("id").Where("tracked = ?", true)
	owned := db.Model(&model.EntityRelationship{}).Select("source_id").
		Where("source_type = ? AND target_type = ?", string(entity.TypeDevice), string(entity.TypeCustomer)).
		Where("target_id = ? AND target_token = ? AND source_id IN ?", customer.ID, customer.Token, ids).
		Where("relationship_type_id IN (?)", tracked)
	var devices []model.Device
	if err := db.Select("id", "token").Where("id IN (?) AND disabled_at IS NULL", owned).Find(&devices).Error; err != nil {
		return false, err
	}
	for _, d := range devices {
		if expected[int64(d.ID)] != d.Token {
			return false, nil
		}
	}
	return len(devices) == len(expected), nil
}
