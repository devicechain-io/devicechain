// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	_ "embed"
	"fmt"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/devicechain-io/dc-outbound-connectors/model"
)

//go:embed admin_schema.graphql
var AdminSchemaContent string

// AdminResolver serves the read-only connector usage report.
type AdminResolver struct{ api *model.Api }

// RegisterAdminHandler mounts the identity-token plane before the shared server starts.
func RegisterAdminHandler(mux *http.ServeMux, api *model.Api, gate *core.ReadinessGate) {
	schema := gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{api: api})
	mux.Handle("/admin/graphql", gqlcore.NewAdminHttpHandler(schema, nil, gate))
}

// TenantConnectorUsage reads one tenant's receipts by UTC write day.
func (r *AdminResolver) TenantConnectorUsage(ctx context.Context, args struct {
	Tenant, From, To string
}) ([]usageDayResolver, error) {
	if err := auth.Authorize(ctx, auth.UsageRead); err != nil {
		return nil, err
	}
	from, err := time.Parse(time.DateOnly, args.From)
	if err != nil {
		return nil, fmt.Errorf("from must be a day written YYYY-MM-DD")
	}
	to, err := time.Parse(time.DateOnly, args.To)
	if err != nil {
		return nil, fmt.Errorf("to must be a day written YYYY-MM-DD")
	}
	days, err := r.api.TenantConnectorUsage(ctx, args.Tenant, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]usageDayResolver, len(days))
	for i, day := range days {
		out[i] = usageDayResolver{day}
	}
	return out, nil
}

type usageDayResolver struct{ d usagereceipt.UsageDay }

func (r usageDayResolver) Tenant() string  { return r.d.TenantId }
func (r usageDayResolver) Day() string     { return r.d.Day.Format(time.DateOnly) }
func (r usageDayResolver) Count() float64  { return float64(r.d.Count) }
func (r usageDayResolver) Quality() string { return r.d.Quality }
