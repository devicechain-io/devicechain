// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package packageclient sends tenant-bound snapshots to event-processing.
package packageclient

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	w "github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

type Client struct {
	Peer interface {
		Query(context.Context, string, string, string, map[string]any, any) error
	}
	URL string
}

func (c *Client) Export(ctx context.Context, in w.ExportRequest) w.ExportAnswer {
	out, code := query[w.ExportAnswer](ctx, c, "exportPackageSnapshot", in)
	if code != "" {
		out.Refusal = code
	}
	return out
}

func (c *Client) Plan(ctx context.Context, in w.PlanRequest) w.PlanAnswer {
	out, code := query[w.PlanAnswer](ctx, c, "planPackageSnapshot", in)
	if code != "" {
		out.Refusal = code
	}
	return out
}

func query[T w.ExportAnswer | w.PlanAnswer](ctx context.Context, c *Client, field string, in any) (T, w.Refusal) {
	var zero T
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || c == nil || c.Peer == nil {
		return zero, "CHECK_UNAVAILABLE"
	}
	raw, err := json.Marshal(in)
	if err != nil || len(raw) > w.MaxPackageBytes {
		return zero, "TOO_LARGE"
	}
	doc := "query($request:String!){answer:" + field + "(requestJson:$request)}"
	var data map[string]string
	if err := c.Peer.Query(ctx, c.URL, tenant, doc, map[string]any{"request": string(raw)}, &data); err != nil {
		var gql *svcclient.GraphQLError
		if errors.As(err, &gql) {
			for _, msg := range gql.Messages {
				if strings.HasPrefix(msg, `Cannot query field "`+field+`"`) {
					return zero, "UPGRADE_IN_PROGRESS"
				}
			}
		}
		return zero, "CHECK_UNAVAILABLE"
	}
	out, refusal := w.DecodePackage[T](data["answer"])
	if refusal != "" {
		return zero, "CHECK_UNAVAILABLE"
	}
	return out, ""
}
