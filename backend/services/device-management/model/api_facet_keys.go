// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// This file holds the facet-key registry API (ADR-061 SD-5). A facet key declares
// that an EntityAttribute key, for a member family, is a classification facet the
// console can offer as a browse/filter axis. It stores no values (those stay in
// EntityAttribute, SD-1); it only declares keys, their value type, an optional
// value vocabulary, and a label. Addressed by the natural key (MemberType, Key);
// SetFacetKey upserts on it, like SetEntityAttribute.

// facetValuesJSON marshals an optional value vocabulary to storable JSON. A nil
// slice clears the column (free-form facet).
func facetValuesJSON(values *[]string) (*datatypes.JSON, error) {
	if values == nil {
		return nil, nil
	}
	b, err := json.Marshal(*values)
	if err != nil {
		return nil, fmt.Errorf("marshal facet values: %w", err)
	}
	j := datatypes.JSON(b)
	return &j, nil
}

// validateFacetKeyRequest checks the member family + value type vocabularies a
// facet-key write must satisfy. The member family must be a group-collectable
// entity type; the value type must be a known AttributeValueType.
func validateFacetKeyRequest(request *FacetKeySetRequest) error {
	if !ValidGroupMemberType(entity.Type(request.MemberType)) {
		return fmt.Errorf("invalid facet member type %q (must be one of device, asset, area, customer)", request.MemberType)
	}
	if request.Key == "" {
		return fmt.Errorf("a facet key must have a non-empty key")
	}
	// Fail closed on an over-long key rather than surfacing a raw "value too long
	// for character varying(128)" from Postgres (the sqlite test harness would take
	// it silently). Matches the attr_key column width.
	if len(request.Key) > 128 {
		return fmt.Errorf("facet key %q is too long (max 128 characters)", request.Key)
	}
	if !AttributeValueType(request.ValueType).Valid() {
		return fmt.Errorf("invalid facet value type %q (must be one of STRING, LONG, DOUBLE, BOOLEAN, JSON)", request.ValueType)
	}
	return nil
}

// SetFacetKey declares (upserts) a facet key by its natural key (MemberType, Key).
// v1 writes only attribute-source facets (SD-5): the system-source arm is a
// declared-but-unbuilt seam, so a set that would land on an existing system facet
// is refused (system facets are predefined and non-editable by tenants).
func (api *Api) SetFacetKey(ctx context.Context, request *FacetKeySetRequest) (*FacetKey, error) {
	if err := validateFacetKeyRequest(request); err != nil {
		return nil, err
	}
	values, err := facetValuesJSON(request.Values)
	if err != nil {
		return nil, err
	}
	var facet *FacetKey
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockFacetKey(ctx, tx, request.MemberType, request.Key); err != nil {
			return err
		}
		var err error
		facet, err = setFacetKeyOnTx(tx, request, values)
		return err
	})
	return facet, err
}

// The declaration and old-type value check must share the import's lock and
// transaction, including when no declaration or values exist yet.
func setFacetKeyOnTx(tx *gorm.DB, request *FacetKeySetRequest, values *datatypes.JSON) (*FacetKey, error) {
	// Upsert on the natural key. The tenant predicate is added by the rdb scope
	// callback, so this matches only the caller-tenant's row.
	existing := &FacetKey{}
	result := tx.Where(
		"member_type = ? AND attr_key = ?", request.MemberType, request.Key).First(existing)
	if result.Error == nil {
		if FacetSource(existing.Source) == FacetSourceSystem {
			return nil, fmt.Errorf("facet %q for %s is a system facet and cannot be modified", request.Key, request.MemberType)
		}
		if existing.ValueType != request.ValueType {
			// Values belong to shared attributes, not the registry. Never silently
			// strand them by changing the type used to interpret this facet.
			err := probeFacetValueOnTx(tx, request, existing.ValueType)
			if err == nil {
				return nil, fmt.Errorf("facet %q for %s cannot change value type from %s to %s while SHARED attributes hold values of the old type; clear or migrate those values first", request.Key, request.MemberType, existing.ValueType, request.ValueType)
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("check existing facet values: %w", err)
			}
		}
		existing.ValueType = request.ValueType
		existing.Values = values
		existing.Label = rdb.NullStrOf(request.Label)
		existing.Source = string(FacetSourceAttribute)
		if err := tx.Save(existing).Error; err != nil {
			return nil, err
		}
		return existing, nil
	}
	if !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil, result.Error
	}

	created := &FacetKey{
		MemberType: request.MemberType,
		Key:        request.Key,
		ValueType:  request.ValueType,
		Source:     string(FacetSourceAttribute),
		Values:     values,
		Label:      rdb.NullStrOf(request.Label),
	}
	if err := tx.Create(created).Error; err != nil {
		return nil, err
	}
	return created, nil
}

func probeFacetValueOnTx(tx *gorm.DB, request *FacetKeySetRequest, oldType string) error {
	probe := func() error {
		var attribute EntityAttribute
		return tx.Select("id").Where(
			"entity_type = ? AND attr_key = ? AND scope = ? AND value_type = ? AND value IS NOT NULL",
			request.MemberType, request.Key, string(AttributeScopeShared), oldType).Take(&attribute).Error
	}
	if tx.Dialector.Name() != "postgres" {
		return probe()
	}

	// A NULL-heavy facet can fool LIMIT 1 into a sequential scan under the
	// lock. Favor the raw facet value index for this read. Rolling back to the
	// savepoint restores the previous setting even if the probe fails. The
	// facet lock predates the savepoint and stays held by the transaction.
	if err := tx.Exec("SAVEPOINT facet_value_probe").Error; err != nil {
		return err
	}
	probeErr := tx.Exec("SET LOCAL enable_seqscan = off").Error
	if probeErr == nil {
		probeErr = probe()
	}
	if err := tx.Exec("ROLLBACK TO SAVEPOINT facet_value_probe").Error; err != nil {
		return err
	}
	if err := tx.Exec("RELEASE SAVEPOINT facet_value_probe").Error; err != nil {
		return err
	}
	return probeErr
}

// FacetKeys searches the facet registry, optionally filtered to one member family.
func (api *Api) FacetKeys(ctx context.Context, criteria FacetKeySearchCriteria) (*FacetKeySearchResults, error) {
	results := make([]FacetKey, 0)
	db, pag := api.RDB.ListOf(ctx, &FacetKey{}, func(db *gorm.DB) *gorm.DB {
		if criteria.MemberType != nil {
			db = db.Where("member_type = ?", *criteria.MemberType)
		}
		return db
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}
	return &FacetKeySearchResults{Results: results, Pagination: pag}, nil
}

// DeleteFacetKey removes a facet key by its natural key (MemberType, Key). A
// system-source facet is non-deletable (SD-5) and its deletion is refused. Returns
// whether a row was removed (a gorm soft-delete, so the natural key frees for reuse
// via the partial-unique index).
func (api *Api) DeleteFacetKey(ctx context.Context, memberType string, key string) (bool, error) {
	var deleted bool
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockFacetKey(ctx, tx, memberType, key); err != nil {
			return err
		}
		var err error
		deleted, err = deleteFacetKeyOnTx(tx, memberType, key)
		return err
	})
	return deleted, err
}

func deleteFacetKeyOnTx(tx *gorm.DB, memberType, key string) (bool, error) {
	existing := &FacetKey{}
	result := tx.Where(
		"member_type = ? AND attr_key = ?", memberType, key).First(existing)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if result.Error != nil {
		return false, result.Error
	}
	if FacetSource(existing.Source) == FacetSourceSystem {
		return false, fmt.Errorf("facet %q for %s is a system facet and cannot be deleted", key, memberType)
	}
	del := tx.Delete(existing)
	if del.Error != nil {
		return false, del.Error
	}
	return del.RowsAffected > 0, nil
}

// lockFacetKey coordinates declaration changes with import validation and commit.
// Use a natural-key advisory lock so missing and soft-deleted declarations are
// covered too. It precedes attribute writes and membership/configuration locks;
// declaration writers acquire no other domain locks, so this adds no lock cycle.
// SQLite serializes writers; a stale read transaction cannot upgrade to a writer.
func lockFacetKey(ctx context.Context, tx *gorm.DB, memberType, key string) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%s\x00facet-key\x00%s\x00%s", tenant, memberType, key)
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(h.Sum64())).Error
}
