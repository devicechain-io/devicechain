// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/httptransport"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/rs/zerolog/log"
)

// dashboardsURL is dashboard-management's fixed in-cluster address. It is not in the instance
// document, whose keys a pod of the previous release must be able to parse.
const dashboardsURL = "http://dashboard-management:8080/graphql"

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
		Boards:      newPublishedBoardReader(dashboardsURL),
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

// publishedBoardReader reads a published dashboard with the member's own bearer, never with a
// service credential, so dashboard-management decides what that member may open.
type publishedBoardReader struct {
	url  string
	http *http.Client
}

func newPublishedBoardReader(url string) *publishedBoardReader {
	return &publishedBoardReader{url: url, http: &http.Client{
		Timeout:       10 * time.Second,
		Transport:     httptransport.New(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

const publishedBoardQuery = `query BoardReportDashboard($token: String!) { publishedDashboard(token: $token) { id } }`

// errDashboardsUnavailable is what a member sees when the dashboard could not be looked up: an
// outage, or a dashboard-management of a release without the field.
var errDashboardsUnavailable = errors.New("the dashboard could not be read; try again")

func (r *publishedBoardReader) Published(ctx context.Context, bearer, dashboard string) (*model.PublishedBoard, error) {
	body, err := json.Marshal(map[string]any{"query": publishedBoardQuery, "variables": map[string]any{"token": dashboard}})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, dashboardsUnavailable(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, dashboardsUnavailable(fmt.Errorf("status %d", resp.StatusCode))
	}
	var answer struct {
		Data struct {
			Board *struct{ ID string } `json:"publishedDashboard"`
		}
		Errors []struct {
			Message    string
			Extensions struct{ Code string }
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&answer); err != nil {
		return nil, dashboardsUnavailable(err)
	}
	if len(answer.Errors) > 0 {
		switch answer.Errors[0].Extensions.Code {
		case "NOT_PUBLISHED":
			return nil, nil
		case "FORBIDDEN":
			return nil, auth.ErrForbidden
		}
		return nil, dashboardsUnavailable(errors.New(answer.Errors[0].Message))
	}
	if answer.Data.Board == nil {
		return nil, nil
	}
	id, err := strconv.ParseInt(answer.Data.Board.ID, 10, 64)
	if err != nil || id <= 0 {
		return nil, dashboardsUnavailable(errors.New("the answer carries no dashboard id"))
	}
	return &model.PublishedBoard{ID: id}, nil
}

func dashboardsUnavailable(cause error) error {
	log.Warn().Err(cause).Msg("A board report's dashboard could not be read.")
	return errDashboardsUnavailable
}
