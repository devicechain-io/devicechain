// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/httptransport"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/devicechain-io/dcctl/product"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/google/uuid"
)

const identity = `query { tenant { token createdTime } me { email scope { token } } }`
const legacyIdentity = `query { tenant { token } me { email scope { token } } }`
const types = `query($tokens:[String!]!) { deviceTypesByToken(tokens:$tokens) { token id createdAt updatedAt } }`
const preview = `mutation($rows:[DeviceImportRow!]!) {
	importDevices(rows:$rows, mode:NONE, dryRun:true) { dryRun rows { row token outcome } }
}`

// Keep type lookups and device previews within the same reviewed batch size.
const checkBatch = 250

var (
	refusedCheck = errors.New("destination response could not be verified")
	signIn       = errors.New("sign-in refused")
	unreachable  = errors.New("destination unreachable or not trusted")
	permission   = errors.New("missing permission")
)

func destinationError(err, fallback error) error {
	var status *userclient.StatusError
	var gql *userclient.GraphQLError
	switch {
	case err == nil:
		return fallback
	case userclient.IsUnauthorized(err), userclient.AllHaveCode(err, "UNAUTHENTICATED"):
		return signIn
	case userclient.AllHaveCode(err, "FORBIDDEN"), errors.As(err, &status) && status.StatusCode == http.StatusForbidden:
		return permission
	case errors.As(err, &gql):
		return fallback
	default:
		return unreachable
	}
}

// Discovery and the query can reach different pods during a rolling upgrade.
func missingTenantCreatedTime(err error) bool {
	const missing = `Cannot query field "createdTime" on type "Tenant".`
	var unsupported *userclient.UnsupportedFeatureError
	if errors.As(err, &unsupported) {
		return slices.Equal(unsupported.Messages, []string{missing})
	}
	var gql *userclient.GraphQLError
	return errors.As(err, &gql) && slices.Equal(gql.Messages, []string{missing}) && len(gql.Codes) == 1 &&
		(gql.Codes[0] == "" || gql.Codes[0] == "GRAPHQL_VALIDATION_FAILED")
}

// caller is the signed-in person and the tenant they act in. CreatedTime is empty
// when the destination's release does not serve it yet.
type caller struct {
	Tenant struct{ Token, CreatedTime string }
	Me     struct {
		Email string
		Scope []object
	}
}

func readCaller(ctx context.Context, session *userclient.TenantSession, endpoint string) (caller, error) {
	var who caller
	err := session.Query(ctx, endpoint, identity, nil, &who)
	if missingTenantCreatedTime(err) {
		who = caller{}
		err = session.Query(ctx, endpoint, legacyIdentity, nil, &who)
	}
	who.Tenant.CreatedTime = strings.TrimSpace(who.Tenant.CreatedTime)
	return who, err
}

type Destination struct {
	Server, Tenant, Email string
	transport             *http.Transport
	Journal               *Journal
	Save                  func(Journal) error
	CreateDevices         bool
	SetAttributes         bool
	CreateEntities        bool
	CreateRelations       bool
	AssignOwnership       string
	endpointIDs           map[string]string
}

// A tenant session can renew inside Query, even after the last identity check.
// Never dispatch a device-management request under a replacement bearer.
type reviewedTransport struct {
	http.RoundTripper
	endpoint, access string
}

func (t reviewedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() == t.endpoint {
		if got, ok := auth.BearerToken(r.Header); !ok || got != t.access {
			return nil, changedApproval
		}
	}
	return t.RoundTripper.RoundTrip(r)
}

func (d Destination) Check(ctx context.Context, dir string, input io.Reader, password string, otp userclient.OTPFunc) (Report, error) {
	link := d.CreateRelations || d.AssignOwnership != ""
	if link && (d.CreateRelations && d.AssignOwnership != "" || d.CreateEntities || d.CreateDevices || d.SetAttributes ||
		d.Save == nil || d.Journal == nil || !d.Journal.ValidRun()) {
		return Report{}, changedApproval
	}
	if d.CreateEntities && (d.CreateDevices || d.SetAttributes || d.Journal == nil || d.Save == nil) {
		return Report{}, changedApproval
	}
	if d.SetAttributes && (d.CreateDevices || d.Journal == nil || d.Save == nil || d.Journal.Run == "") {
		return Report{}, changedApproval
	}
	u, err := url.Parse("https://" + d.Server)
	if err != nil || u.Hostname() == "" || u.Host != d.Server || u.User != nil ||
		core.ValidateToken(d.Tenant) != nil || d.Email == "" || password == "" {
		return Report{}, unreachable
	}
	m, err := readManifest(input)
	if err != nil {
		return Report{}, err
	}
	items, err := Read(dir)
	if err != nil {
		return Report{}, err
	}
	slices.SortFunc(items, func(a, b Item) int { return strings.Compare(a.String(), b.String()) })
	report, err := m.inventory(items)
	if err != nil {
		return Report{}, err
	}
	report.hideDetails()
	entities := m.entityPlan(items, &report, d.CreateEntities)
	links := m.relations(items, &report)
	if report.Blocked {
		report.sortFindings()
		return report, nil
	}
	if d.CreateEntities && len(entities) == 0 {
		return Report{}, changedApproval
	}
	if d.transport == nil {
		d.transport = httptransport.New()
	}
	defer d.transport.CloseIdleConnections()
	client := &http.Client{Transport: d.transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	ep := sim.ResolveEndpoints(d.Server, "", "", true)
	session := apiclient.NewTenantSession(client, ep.UserGraphQL, d.Email, password, d.Tenant).WithOTP(otp)
	access, err := session.AccessToken(ctx)
	if err != nil {
		return Report{}, destinationError(err, signIn)
	}
	who, err := readCaller(ctx, session, ep.UserGraphQL)
	if err != nil {
		return Report{}, destinationError(err, permission)
	}
	if who.Tenant.Token != d.Tenant ||
		!strings.EqualFold(who.Me.Email, d.Email) || who.Me.Scope == nil || len(who.Me.Scope) != 0 {
		return Report{}, permission
	}
	// Inspect the session issued over verified TLS for review only. The destination
	// authenticates the bearer and enforces permissions on each operation.
	parts := strings.Split(access, ".")
	if len(parts) != 3 {
		return Report{}, signIn
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims auth.Claims
	if err != nil || json.Unmarshal(payload, &claims) != nil || claims.TokenType != auth.TokenTypeAccess ||
		claims.Tenant != who.Tenant.Token || claims.Email != who.Me.Email || claims.Subject == "" ||
		auth.Authorize(auth.WithClaims(ctx, &claims), auth.DeviceRead) != nil ||
		auth.Authorize(auth.WithClaims(ctx, &claims), auth.DeviceWrite) != nil {
		return Report{}, permission
	}

	// Tenant IDs can be reused. An older destination can still preview rows, but its
	// tenant cannot be approved.
	incarnation := who.Tenant.CreatedTime
	if incarnation == "" {
		report.add(Finding{Kind: "TENANT"}, "tenant ID only", 1)
	}

	// Bind the exact checkout, plan, grants and destination incarnations in one digest.
	h := sha256.New()
	enc := json.NewEncoder(h)
	slices.Sort(claims.Authorities)
	version := "check-v2"
	if m.Metrics != nil {
		version = "check-model-v2"
	}
	if len(entities) != 0 {
		version = "check-entities-v1"
	}
	if enc.Encode([]any{version, m, ep.UserGraphQL, ep.DeviceMgmtGraphQL, who.Tenant.Token, incarnation,
		who.Me.Email, claims.Subject, claims.Authorities, claims.ActingAsSuperuser}) != nil {
		return Report{}, refusedCheck
	}
	want := map[string]bool{}
	for _, item := range items {
		h.Write(item.snapshot[:])
		if item.Kind == "DEVICE_PROFILE" {
			target := m.Mapping[item.ID]
			if want[target] {
				return Report{}, errors.New("multiple profiles map to the same device type")
			}
			want[target] = true
		}
	}
	var modelRun *model
	entityOnly := len(entities) > 0 && len(want) == 0 && len(m.Metrics) == 0
	if m.Metrics != nil || d.Journal != nil {
		j := d.Journal
		if j == nil {
			j = &Journal{}
		}
		if j.Run == "" {
			if len(j.Steps) != 0 || len(j.Devices) != 0 || len(j.Attributes) != 0 || len(j.Entities) != 0 || len(j.Relations) != 0 || d.CreateDevices {
				return Report{}, uncertainModel
			}
			j.Run = uuid.NewString()
		} else if !j.ValidRun() {
			return Report{}, uncertainModel
		}
		if entityOnly {
			if len(j.Steps)+len(j.Devices)+len(j.Attributes) > 0 || d.Save != nil && !d.CreateEntities && !link {
				return Report{}, uncertainModel
			}
		} else {
			b, err := m.model(items, j.Run)
			if err != nil {
				return Report{}, err
			}
			modelRun = &model{bundle: b, client: session, ep: product.Endpoints{DeviceManagement: ep.DeviceMgmtGraphQL},
				options: product.Options{Label: j.Run}, journal: j}
			if err := modelRun.load(ctx); err != nil {
				return Report{}, err
			}
		}
	}
	existing := map[string]object{}
	for tokens := range slices.Chunk(slices.Sorted(maps.Keys(want)), checkBatch) {
		var data struct{ DeviceTypesByToken []object }
		if err := session.Query(ctx, ep.DeviceMgmtGraphQL, types, object{"tokens": tokens}, &data); err != nil || data.DeviceTypesByToken == nil {
			return Report{}, destinationError(err, refusedCheck)
		}
		for _, typ := range data.DeviceTypesByToken {
			token, _ := typ["token"].(string)
			id, _ := typ["id"].(string)
			if !slices.Contains(tokens, token) || id == "" || existing[token] != nil {
				return Report{}, refusedCheck
			}
			existing[token] = typ
		}
	}
	if modelRun != nil {
		// Reconstruct the reviewed absence only for types with verified receipts.
		for target := range want {
			stamp := modelRun.live.Stamps[product.KindDeviceType][target]
			t := existing[target]
			if stamp.ID != "" && (t["id"] != stamp.ID || t["createdAt"] != stamp.CreatedAt || t["updatedAt"] != stamp.UpdatedAt) ||
				stamp.ID == "" && t != nil {
				return Report{}, uncertainModel
			}
			delete(existing, target)
		}
	}
	if enc.Encode(existing) != nil {
		return Report{}, refusedCheck
	}
	rows, reasons := m.deviceRows(items, existing)
	if err := dryRun(ctx, session, ep.DeviceMgmtGraphQL, rows, reasons); err != nil {
		return Report{}, err
	}
	report.applyReasons(reasons)
	if last, err := session.AccessToken(ctx); err != nil || last != access {
		return Report{}, destinationError(err, changedApproval)
	}
	report.sortFindings()
	if !report.Blocked {
		if enc.Encode(report) != nil {
			return Report{}, refusedCheck
		}
		report.Approval = fmt.Sprintf("%x", h.Sum(nil))
		if len(links.Ownership) > 0 {
			report.OwnershipApproval = (&Journal{Approval: report.Approval}).fingerprint(links.Ownership)
		}
	}
	plan := m.attributePlan(items, &report)
	report.sortFindings()
	if link {
		d.endpointIDs = map[string]string{}
	}
	if len(entities) > 0 && !d.CreateEntities && !report.Blocked {
		review := d
		review.Save = nil
		if review.Journal == nil {
			review.Journal = &Journal{}
		} else if report.Approval != review.Journal.Approval {
			return Report{}, changedApproval
		}
		if err := review.entities(ctx, session, ep.DeviceMgmtGraphQL, entities, &report, nil); err != nil {
			return Report{}, err
		}
		report.sortFindings()
	}
	if d.Journal == nil {
		if d.CreateDevices {
			return Report{}, changedApproval
		}
		return report, nil
	}
	if report.Blocked {
		return report, nil
	}
	if report.Approval == "" || report.Approval != d.Journal.Approval {
		return Report{}, changedApproval
	}
	client.Transport = reviewedTransport{d.transport, ep.DeviceMgmtGraphQL, access}
	recheck := func() error {
		if report.Approval == "" || report.Approval != d.Journal.Approval {
			return changedApproval
		}
		// Check the same reviewed bearer after the dry runs and before dispatch.
		now, err := readCaller(ctx, session, ep.UserGraphQL)
		if err != nil {
			return destinationError(err, permission)
		}
		if now.Tenant.Token != d.Tenant || now.Me.Email != claims.Email || now.Me.Scope == nil || len(now.Me.Scope) != 0 {
			return permission
		}
		if last, err := session.AccessToken(ctx); err != nil || last != access || incarnation == "" || now.Tenant.CreatedTime != incarnation {
			return destinationError(err, changedApproval)
		}
		return nil
	}
	restore := func() error {
		if len(d.Journal.Entities) != len(entities) || slices.ContainsFunc(entities, func(e entityCreate) bool {
			return d.endpointIDs[e.Token] == ""
		}) {
			return uncertainEntity
		}
		return d.restoreRelations(ctx, session, ep.DeviceMgmtGraphQL, links, &report, recheck)
	}
	if entityOnly {
		if link {
			err = restore()
		} else if d.CreateEntities {
			err = d.entities(ctx, session, ep.DeviceMgmtGraphQL, entities, &report, recheck)
			report.sortFindings()
		}
		return report, err
	}
	complete := len(d.Journal.Steps) == len(modelRun.plan.Changes)
	if (!complete && (link || d.CreateEntities || d.CreateDevices || d.SetAttributes || len(d.Journal.Devices) > 0)) || (d.CreateDevices && d.Save == nil) {
		return Report{}, uncertainModel
	}
	if d.Save == nil && !complete {
		return report, nil
	}
	if d.Save != nil && !link && !d.CreateEntities && !d.CreateDevices && !d.SetAttributes {
		if err := modelRun.create(ctx, d.Save, recheck); err != nil {
			return Report{}, err
		}
	}
	for _, typ := range modelRun.bundle.DeviceTypes {
		existing[typ.Token] = object{"id": modelRun.live.Stamps[product.KindDeviceType][typ.Token].ID}
	}
	for _, item := range items {
		if item.Kind != "DEVICE" {
			continue
		}
		f := Finding{Kind: item.Kind, ID: m.token(item), SourceID: item.ID}
		report.add(f, "new credentials", 1)
		entity := obj(item.Doc["entity"])
		if label, _ := entity["label"].(string); label != "" {
			report.add(f, "device label", 1)
		}
		if obj(entity["externalId"])["id"] != nil {
			report.add(f, "external ID", 1)
		}
		if sourceType, _ := entity["type"].(string); sourceType != "" {
			report.add(f, "source type", 1)
		}
		info := obj(entity["additionalInfo"])
		if info["gateway"] == true || info["lastConnectedGateway"] != nil {
			report.add(f, "gateway link", 1)
		}
	}
	rows, reasons = m.deviceRows(items, existing)
	if (link || d.SetAttributes || d.CreateEntities) && (len(rows) != len(d.Journal.Devices) || slices.ContainsFunc(d.Journal.Devices, func(r DeviceReceipt) bool {
		return r.ID == 0 || r.Failure != ""
	})) {
		return Report{}, uncertainDevice
	}
	if err := d.devices(ctx, session, ep.DeviceMgmtGraphQL, rows, reasons, recheck); err != nil {
		return Report{}, err
	}
	report.applyReasons(reasons)
	if (link || d.SetAttributes || d.CreateEntities) && !report.Blocked {
		if report.Moved != len(rows) {
			return Report{}, uncertainDevice
		}
		if link {
			for i, row := range rows {
				d.endpointIDs[row["token"].(string)] = fmt.Sprint(d.Journal.Devices[i].ID)
			}
			err = restore()
		} else if d.CreateEntities {
			err = d.entities(ctx, session, ep.DeviceMgmtGraphQL, entities, &report, recheck)
		} else {
			err = d.attributes(ctx, session, ep.DeviceMgmtGraphQL, plan, rows, &report, recheck)
		}
		if err != nil {
			return Report{}, err
		}
	}
	report.sortFindings()
	if report.Blocked {
		report.Approval, report.OwnershipApproval = "", ""
	}
	return report, nil
}

func (m manifest) deviceRows(items []Item, existing map[string]object) ([]object, map[string]string) {
	var rows []object
	reasons := map[string]string{}
	for _, item := range items {
		entity := obj(item.Doc["entity"])
		id := m.token(item)
		switch item.Kind {
		case "DEVICE_PROFILE":
			if existing[m.Mapping[item.ID]] == nil {
				reasons[id] = "pending type"
			} else if m.Metrics != nil {
				reasons[id] = "model verified"
			}
		case "DEVICE":
			profile, _ := obj(entity["deviceProfileId"])["id"].(string)
			target := m.Mapping[profile]
			name, _ := entity["name"].(string)
			switch {
			case core.ValidateToken(id) != nil || strings.TrimSpace(name) == "":
				reasons[id] = "invalid row"
			case existing[target] == nil:
				reasons[id] = "pending row"
			default:
				rows = append(rows, object{"token": id, "deviceTypeToken": target, "name": name})
			}
		}
	}
	return rows, reasons
}

func (report *Report) applyReasons(reasons map[string]string) {
	for i, f := range report.Findings {
		if reason := reasons[f.ID]; (f.Reason == "registry" || f.Status == "pending") && reason != "" {
			if reason == "verified device" || reason == "verified entity" {
				report.Moved++
			}
			report.Totals[f.Reason]--
			report.classify(&report.Findings[i], reason)
		}
	}
}
