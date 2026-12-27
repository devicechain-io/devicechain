// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/devicechain-io/dc-notification-management/report"
	"github.com/rs/zerolog/log"
)

// The fixed in-cluster addresses a report reads from. They are not in the instance document, whose
// keys a pod of the previous release must be able to parse.
const (
	dashboardsURL = "http://dashboard-management:8080/graphql"
	eventsURL     = "http://event-management:8080/graphql"
)

// newBoardReportPolicy reads configured (boardreport.TenantsEnv). When it names no tenant, board
// reports are off and the policy is nil.
func newBoardReportPolicy(configured string, um config.UserManagementConfiguration) (*model.BoardReportPolicy, error) {
	tenants, err := core.ParseTenantList(boardreport.TenantsEnv, configured)
	if err != nil || len(tenants) == 0 {
		return nil, err
	}
	log.Info().Int("tenants", len(tenants)).Msg("Board reports are enabled (Preview).")
	return &model.BoardReportPolicy{
		Tenants:     tenants,
		Permissions: newReportPermissionClient(um),
		Boards:      report.NewReader(dashboardsURL, eventsURL),
	}, nil
}

// reportPermissionClient calls user-management's board-report operations as the bound board-report
// caller, with that caller's own mounted credential.
type reportPermissionClient struct {
	client interface {
		Query(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any) error
	}
	base string
}

func newReportPermissionClient(um config.UserManagementConfiguration) *reportPermissionClient {
	seam := svcclient.NewBoardReportSeam(um)
	return &reportPermissionClient{client: seam.Client, base: seam.URL}
}

func (c *reportPermissionClient) Create(ctx context.Context, tenant, ownerToken string) (boardreport.Permission, error) {
	var out struct {
		Permission *boardreport.Permission `json:"permission"`
	}
	err := c.client.Query(ctx, c.base+boardreport.CreatePath, tenant, boardreport.CreateDocument,
		map[string]any{"input": boardreport.CreateInput{OwnerToken: ownerToken}}, &out)
	if err != nil {
		return boardreport.Permission{}, err
	}
	if out.Permission == nil || (out.Permission.Refusal == "" && out.Permission.ID == "") {
		return boardreport.Permission{}, errors.New("user-management answered neither a permission nor a refusal")
	}
	return *out.Permission, nil
}

func (c *reportPermissionClient) Revoke(ctx context.Context, tenant, id string) error {
	return c.client.Query(ctx, c.base+boardreport.RevokePath, tenant, boardreport.RevokeDocument,
		map[string]any{"input": boardreport.PermissionInput{ID: id}}, nil)
}
