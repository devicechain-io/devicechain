// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	_ "embed"
	"strings"

	"github.com/devicechain-io/dc-device-state/model"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/errors"
	"github.com/graph-gophers/graphql-go/trace/noop"
)

//go:embed schema.graphql
var SchemaContent string

// SchemaOptions adds migration guidance to the validator's refusal.
func SchemaOptions() []gql.SchemaOpt {
	return []gql.SchemaOpt{gql.Tracer(removedFieldDiagnostics{})}
}

type removedFieldDiagnostics struct{ noop.Tracer }

func (removedFieldDiagnostics) TraceValidation(context.Context) func([]*errors.QueryError) {
	return func(errs []*errors.QueryError) {
		for _, err := range errs {
			if err.Rule == "FieldsOnCorrectTypeRule" && strings.HasPrefix(err.Message, `Cannot query field "inactivityAlarmTime" on type "DeviceState".`) {
				err.Message = `Cannot query field "inactivityAlarmTime" on type "DeviceState". Use "lastDisconnectTime" instead.`
			}
		}
	}
}

type SchemaResolver struct{}

// Get rdb manager from context.
func (s *SchemaResolver) GetRdbManager(ctx context.Context) *rdb.RdbManager {
	return ctx.Value(gqlcore.ContextRdbKey).(*rdb.RdbManager)
}

// Get api from context.
func (s *SchemaResolver) GetApi(ctx context.Context) *model.Api {
	return ctx.Value(gqlcore.ContextApiKey).(*model.Api)
}
