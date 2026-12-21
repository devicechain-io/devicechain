// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/calcfield"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Create a new metric definition.
func (api *Api) CreateMetricDefinition(ctx context.Context,
	request *MetricDefinitionCreateRequest) (*MetricDefinition, error) {
	matches, err := api.DeviceProfilesByToken(ctx, []string{request.DeviceProfileToken})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	// Validate the metric data-type vocabulary and storability: a metric is a type a reading
	// of can be stored (DOUBLE, INT, BOOLEAN, or STRING as text).
	if !MetricDataType(request.DataType).Valid() {
		return nil, fmt.Errorf("invalid metric data type: %s", request.DataType)
	}
	if !MetricDataType(request.DataType).StorableAsMetric() {
		return nil, fmt.Errorf("metric data type %s is not storable as a measurement", request.DataType)
	}

	if request.Expression != nil {
		if MetricDataType(request.DataType) == MetricString {
			return nil, fmt.Errorf("a STRING metric cannot be calculated: a formula reads and produces numbers and booleans, never text")
		}
		if err := checkMetricExpression(*request.Expression); err != nil {
			return nil, err
		}
	}

	if err := api.checkProfileChildCeiling(ctx, &MetricDefinition{}, childKindMetric, matches[0].ID); err != nil {
		return nil, err
	}

	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	enumJSON, err := rdb.JSONInputOf("enum", request.Enum)
	if err != nil {
		return nil, err
	}
	semanticProperty, err := api.bindMetricProperty(ctx, request.SemanticProperty)
	if err != nil {
		return nil, err
	}
	semanticPointClass, err := api.bindMetricPointClass(ctx, request.SemanticPointClass)
	if err != nil {
		return nil, err
	}
	created := &MetricDefinition{
		TokenReference: rdb.TokenReference{
			Token: request.Token,
		},
		NamedEntity: rdb.NamedEntity{
			Name:        rdb.NullStrOf(request.Name),
			Description: rdb.NullStrOf(request.Description),
		},
		MetadataEntity: rdb.MetadataEntity{
			Metadata: metadataJSON,
		},
		DeviceProfileId: matches[0].ID,
		DeviceProfile:   matches[0],
		MetricKey:       request.MetricKey,
		DataType:        request.DataType,
		Unit:            rdb.NullStrOf(request.Unit),
		MinValue:        rdb.NullFloat64Of(request.MinValue),
		MaxValue:        rdb.NullFloat64Of(request.MaxValue),
		Enum:            enumJSON,
		Descriptor:      rdb.NullStrOf(request.Descriptor),
		Expression:      rdb.NullStrOf(request.Expression),

		SemanticProperty:   semanticProperty,
		SemanticPointClass: semanticPointClass,
	}
	// The profile was read before this write and the column naming it has no foreign key: it is
	// held until commit, so a profile delete either deletes this definition with it or this
	// create finds the profile gone and rolls back (lockDeviceProfileForReference). It is taken
	// last: an insert can wait on a row another transaction is deleting, and must not hold the
	// profile meanwhile (a tenant purge deletes definitions, then profiles). Never the
	// association: a copy read earlier would insert a deleted profile again.
	db := api.RDB.DB(ctx)
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit(clause.Associations).Create(created).Error; err != nil {
			return err
		}
		return lockDeviceProfileForReference(tx, matches[0].ID, matches[0].Token)
	}, readCommittedTx(db)...); err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateMetricDefinition applies a PARTIAL update: a field the caller did not name
// keeps its stored value, an explicit null clears a nullable one, and the required
// fields (deviceProfileToken, metricKey, dataType) refuse a null rather than folding
// it to a blank the create path would have rejected.
func (api *Api) UpdateMetricDefinition(ctx context.Context, token string,
	request *MetricDefinitionUpdateRequest) (*MetricDefinition, error) {
	matches, err := api.MetricDefinitionsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	updated := matches[0]

	// EVERYTHING THAT CAN REFUSE RESOLVES BEFORE ANYTHING IS WRITTEN — the profile
	// hop, the required folds, the vocabulary check — so a refused update leaves the
	// row exactly as it was rather than applying the fields it liked first.
	reparent, err := api.resolveProfileRef(ctx, request.DeviceProfileToken, updated.DeviceProfile)
	if err != nil {
		return nil, err
	}
	// Moving a definition onto another profile adds one to it.
	if reparent != nil {
		if err := api.checkProfileChildCeiling(ctx, &MetricDefinition{}, childKindMetric, reparent.ID); err != nil {
			return nil, err
		}
	}
	metricKey, err := request.MetricKey.ApplyToRequired("metricKey", updated.MetricKey)
	if err != nil {
		return nil, err
	}
	dataType, err := request.DataType.ApplyToRequired("dataType", updated.DataType)
	if err != nil {
		return nil, err
	}
	// The vocabulary + storability check (ADR-016 amd) runs ONLY when the caller named
	// dataType. An absent field has nothing to validate, and validating the STORED value
	// instead would refuse an unrelated edit over a type the caller never sent — see
	// MetricDefinitionUpdateRequest for why the invariant is inductive rather than
	// re-proved on every write.
	if request.DataType.Set {
		if !MetricDataType(dataType).Valid() {
			return nil, fmt.Errorf("invalid metric data type: %s", dataType)
		}
		if !MetricDataType(dataType).StorableAsMetric() {
			return nil, fmt.Errorf("metric data type %s is not storable as a measurement", dataType)
		}
	}
	expression, err := applyMetricExpression(request.Expression, updated.Expression)
	if err != nil {
		return nil, err
	}
	// Only when the caller named the type or the formula (see above): a STRING metric is never
	// calculated, because a formula reads and produces numbers and booleans, never text.
	if (request.DataType.Set || request.Expression.Set) && MetricDataType(dataType) == MetricString && expression.Valid {
		return nil, fmt.Errorf("a STRING metric cannot be calculated: a formula reads and produces numbers and booleans, never text")
	}
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata.ApplyTo(dcgraphql.MetadataStr(updated.Metadata)))
	if err != nil {
		return nil, err
	}
	enumJSON, err := rdb.JSONInputOf("enum", request.Enum.ApplyTo(dcgraphql.MetadataStr(updated.Enum)))
	if err != nil {
		return nil, err
	}

	semanticProperty, err := foldMetricBinding(ctx, request.SemanticProperty, updated.SemanticProperty, api.bindMetricProperty)
	if err != nil {
		return nil, err
	}
	semanticPointClass, err := foldMetricBinding(ctx, request.SemanticPointClass, updated.SemanticPointClass, api.bindMetricPointClass)
	if err != nil {
		return nil, err
	}

	assignments := map[string]any{}
	if request.MetricKey.Set {
		assignments["metric_key"] = metricKey
	}
	if request.DataType.Set {
		assignments["data_type"] = dataType
	}
	if request.SemanticProperty.Set {
		assignments["semantic_property"] = semanticProperty
	}
	if request.SemanticPointClass.Set {
		assignments["semantic_point_class"] = semanticPointClass
	}
	if request.Metadata.Set {
		assignments["metadata"] = metadataJSON
	}
	if request.Enum.Set {
		assignments["enum"] = enumJSON
	}
	if request.Name.Set {
		assignments["name"] = request.Name.ApplyToNullString(updated.Name)
	}
	if request.Description.Set {
		assignments["description"] = request.Description.ApplyToNullString(updated.Description)
	}
	if request.Unit.Set {
		assignments["unit"] = request.Unit.ApplyToNullString(updated.Unit)
	}
	if request.MinValue.Set {
		assignments["min_value"] = rdb.NullFloat64Of(request.MinValue.ApplyTo(dcgraphql.NullFloat64(updated.MinValue)))
	}
	if request.MaxValue.Set {
		assignments["max_value"] = rdb.NullFloat64Of(request.MaxValue.ApplyTo(dcgraphql.NullFloat64(updated.MaxValue)))
	}
	if request.Descriptor.Set {
		assignments["descriptor"] = request.Descriptor.ApplyToNullString(updated.Descriptor)
	}
	if request.Expression.Set {
		assignments["expression"] = expression
	}
	if reparent != nil {
		assignments["device_profile_id"] = reparent.ID
	}

	if len(assignments) == 0 {
		return updated, nil
	}
	db := api.RDB.DB(ctx)
	if err := db.Transaction(func(tx *gorm.DB) error {
		if reparent != nil {
			// As for a create: the profile it moves to is held until commit.
			if err := lockDeviceProfileForReference(tx, reparent.ID, reparent.Token); err != nil {
				return err
			}
			if err := lockHeldParentRow[MetricDefinition](tx, updated.ID, "UPDATE", errMetricDefinitionBusy); err != nil {
				return err
			}
		}
		res := rdb.AdvancingFrom(tx, updated.UpdatedAt).Model(updated).Omit(clause.Associations).
			Where("id = ?", updated.ID).Updates(assignments)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	}, readCommittedTx(db)...); err != nil {
		return nil, err
	}
	matches, err = api.MetricDefinitionsById(ctx, []uint{updated.ID})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return matches[0], nil
}

// Get metric definitions by id.
func (api *Api) MetricDefinitionsById(ctx context.Context, ids []uint) ([]*MetricDefinition, error) {
	return rdb.FindByIds[MetricDefinition](api.RDB.DB(ctx).Preload("DeviceProfile"), ids)
}

// Get metric definitions by token.
func (api *Api) MetricDefinitionsByToken(ctx context.Context, tokens []string) ([]*MetricDefinition, error) {
	found := make([]*MetricDefinition, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx).Preload("DeviceProfile"), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// Search for metric definitions that meet criteria.
func (api *Api) MetricDefinitions(ctx context.Context,
	criteria MetricDefinitionSearchCriteria) (*MetricDefinitionSearchResults, error) {
	results := make([]MetricDefinition, 0)
	db, pag := api.RDB.ListOf(ctx, &MetricDefinition{}, func(result *gorm.DB) *gorm.DB {
		if criteria.DeviceProfile != nil {
			result = result.Where("device_profile_id = (?)",
				api.RDB.DB(ctx).Model(&DeviceProfile{}).Select("id").Where("token = ?", criteria.DeviceProfile))
		}
		if criteria.MetricKey != nil {
			result = result.Where("metric_key = ?", *criteria.MetricKey)
		}
		return result.Preload("DeviceProfile")
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}

	// Wrap as search results.
	return &MetricDefinitionSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// MetricDefinitionsByDeviceProfile loads all metric definitions declared on a
// device profile without pagination (ADR-016/ADR-045).
func (api *Api) MetricDefinitionsByDeviceProfile(ctx context.Context, profileId uint) ([]*MetricDefinition, error) {
	found := make([]*MetricDefinition, 0)
	result := api.RDB.DB(ctx).Where("device_profile_id = ?", profileId).Find(&found)
	if result.Error != nil {
		return nil, result.Error
	}
	api.ceilings.observeChildren(childKindMetric, len(found))
	return found, nil
}

// checkMetricExpression is the WRITE-time check on a calculated metric's formula: present
// and bounded. It does not compile the formula — a draft may name an input that is created
// next — so compiling, typing and costing it is the publish gate's job
// (checkCalculatedMetrics), and testMetricFormula's for an author who wants to know sooner.
func checkMetricExpression(expression string) error {
	if strings.TrimSpace(expression) == "" {
		return &InvalidArgumentError{Msg: "expression must not be blank; omit it to create a measured metric"}
	}
	return checkBytes("expression", expression, calcfield.MaxExpressionBytes)
}

// applyMetricExpression folds an update's expression onto the stored one, keeping a
// metric measured or calculated as it was created.
func applyMetricExpression(field dcgraphql.OptionalString, current sql.NullString) (sql.NullString, error) {
	if !field.Set {
		return current, nil
	}
	if !current.Valid {
		if field.Value == nil {
			return current, nil // null on a measured metric: what it already is
		}
		return current, &InvalidArgumentError{Msg: "a measured metric cannot be given a formula; " +
			"create a new calculated metric instead"}
	}
	if field.Value == nil {
		return current, &InvalidArgumentError{Msg: "a calculated metric's formula cannot be cleared; " +
			"delete it and create a measured metric instead"}
	}
	if err := checkMetricExpression(*field.Value); err != nil {
		return current, err
	}
	return sql.NullString{String: *field.Value, Valid: true}, nil
}
