// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/devicechain-io/dc-notification-management/processor"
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

// reportSender composes a report from the owning services and mails it.
type reportSender struct {
	*processor.ReportMailer
	reader *report.Reader
}

func newReportSender(api *model.Api, guard *egress.Guard, timeout time.Duration) *reportSender {
	return &reportSender{ReportMailer: processor.NewReportMailer(api, guard, timeout), reader: report.NewReader(dashboardsURL, eventsURL)}
}

func (s *reportSender) Compose(ctx context.Context, r *model.BoardReport, bearer string, occasion model.ReportOccasion) (model.ReportEmail, error) {
	zone, err := time.LoadLocation(r.TimeZone)
	if err != nil {
		return model.ReportEmail{}, err
	}
	content, err := s.reader.Read(ctx, bearer, r.DashboardToken, r.DashboardID, report.WindowEnding(occasion.End.In(zone), int(r.WindowDays)))
	if err != nil {
		return model.ReportEmail{}, err
	}
	return report.Compose(content, report.Letter{Report: r.Name, Owner: r.Owner, Test: occasion.Test, Late: occasion.Late, AttachCSV: occasion.AttachCSV})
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

func (c *reportPermissionClient) Token(ctx context.Context, tenant, id string, recipients []string) (boardreport.Token, error) {
	var out struct {
		Token *boardreport.Token `json:"token"`
	}
	err := c.client.Query(ctx, c.base+boardreport.TokenPath, tenant, boardreport.TokenDocument,
		map[string]any{"input": boardreport.TokenInput{ID: id, Recipients: recipients}}, &out)
	if err != nil {
		return boardreport.Token{}, err
	}
	if out.Token == nil || (out.Token.Token == "") == (out.Token.Refusal == "") {
		return boardreport.Token{}, errors.New("user-management answered neither a token nor a refusal")
	}
	return *out.Token, nil
}

func (c *reportPermissionClient) Revoke(ctx context.Context, tenant, id string) error {
	return c.client.Query(ctx, c.base+boardreport.RevokePath, tenant, boardreport.RevokeDocument,
		map[string]any{"input": boardreport.PermissionInput{ID: id}}, nil)
}
