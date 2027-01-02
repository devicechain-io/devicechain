// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package product

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/devicechain-io/dc-microservice/userclient"
)

// Client is the GraphQL seam this package drives. *userclient.TenantSession satisfies it,
// which is what carries the caller's own tenant access token: the server authorizes every
// call as the person who ran the command.
type Client interface {
	Query(ctx context.Context, baseURL, query string, variables map[string]any, out any) error
}

// Endpoints are the tenant GraphQL URLs the product spans, one per area.
type Endpoints struct {
	DeviceManagement string
	Connectors       string
	Dashboards       string
}

// AllKinds are the kinds of top-level resource a bundle can carry, as --kinds spells them.
var AllKinds = []string{"device-types", "profiles", "integrations", "connectors", "dashboards"}

// KindSet is a set of the AllKinds names.
type KindSet map[string]bool

// ParseKinds reads a comma-separated --kinds value; empty means all of them.
func ParseKinds(s string) (KindSet, error) {
	set := KindSet{}
	if strings.TrimSpace(s) == "" {
		for _, k := range AllKinds {
			set[k] = true
		}
		return set, nil
	}
	for _, k := range strings.Split(s, ",") {
		k = strings.TrimSpace(k)
		ok := false
		for _, a := range AllKinds {
			ok = ok || a == k
		}
		if !ok {
			return nil, fmt.Errorf("unknown kind %q: expected a comma-separated list of %s", k, strings.Join(AllKinds, ", "))
		}
		set[k] = true
	}
	return set, nil
}

// ErrAreaUnavailable marks a kind whose area this instance does not serve (an opt-in area
// left out of the profile): the endpoint answers 404.
var ErrAreaUnavailable = errors.New("this instance does not serve that area")

func areaErr(kind string, err error) error {
	var se *userclient.StatusError
	if errors.As(err, &se) && se.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%s: %w (enable the area, or leave %s out of --kinds)", kind, ErrAreaUnavailable, kind)
	}
	return fmt.Errorf("reading %s: %w", kind, err)
}

const pageSize = 500

// paged runs fn for page 1, 2, ... until every record has been seen.
func paged(fn func(page int) (got int, total *int, err error)) error {
	seen := 0
	for page := 1; page < 10000; page++ {
		got, total, err := fn(page)
		if err != nil {
			return err
		}
		seen += got
		if got == 0 || total == nil || seen >= *total {
			return nil
		}
	}
	return errors.New("a listing did not end; refusing to read further")
}

type pagination struct {
	TotalRecords *int `json:"totalRecords"`
}

// ---- documents ---------------------------------------------------------------------------

const (
	qDeviceTypes = `query ProductDeviceTypes($criteria:DeviceTypeSearchCriteria!){` +
		`deviceTypes(criteria:$criteria){results{` + typeFields + `} pagination{totalRecords}}}`
	typeFields = `id createdAt updatedAt token name description imageUrl icon backgroundColor ` +
		`foregroundColor borderColor profile{token} maintenanceWindow{token} manufacturer model metadata`

	profilePage = `query ProductProfiles($criteria:DeviceProfileSearchCriteria!){` +
		`deviceProfiles(criteria:$criteria){results{`
	profileEnd = `} pagination{totalRecords}}}`
	qProfiles  = profilePage + profileFields + profileEnd

	// Import requires evidence that the draft and publication have no bindings.
	// Product commands retain their existing selection and release fallback.
	importFields = profileFields + ` capabilityBindings{endpointKey} ` +
		`activeProfileVersion{capabilityBindings{endpointKey}}`
	profileFields = `id createdAt updatedAt token name description category metadata activeVersion ` +
		`location{expectedAccuracyMeters expectedUpdateIntervalSeconds} ` +
		`configurationDeclaration{key valueType description} decoder{document} outcome ` +
		`metricDefinitions{id createdAt updatedAt token metricKey name description dataType unit minValue maxValue enum descriptor metadata expression calculated} ` +
		`commandDefinitions{token commandKey name description parameterSchema impact metadata} ` +
		`detectionRules{token name description definition authoringGraph enabled metadata entityGroupToken entityGroupVersion} ` +
		`activeProfileVersion{version label publishedAt configurationDeclaration{key valueType description} decoder{document} outcome ` +
		`metrics{metricKey dataType unit minValue maxValue allowedValues calculated} ` +
		`commands{commandKey name description parameterSchema impact}}`

	qIntegrations = `query ProductIntegrations($criteria:IntegrationSearchCriteria!){` +
		`integrations(criteria:$criteria){results{token name description metadata type enabled identity ` +
		`generic linkMetrics deviceTypes{token}} pagination{totalRecords}}}`

	qConnectors = `query ProductConnectors($criteria:ConnectorSearchCriteria!){` +
		`connectors(criteria:$criteria){results{token name description type config hasSecret updatedAt} ` +
		`pagination{totalRecords}}}`
	qConnectorVersions = `query ProductConnectorVersions($token:String!){` +
		`connectorVersions(token:$token,limit:1){version publishedAt}}`

	qDashboards = `query ProductDashboards($criteria:DashboardSearchCriteria!){` +
		`dashboards(criteria:$criteria){results{token publishedVersion} pagination{totalRecords}}}`
	qDashboard = `query ProductDashboard($token:String!){` +
		`dashboard(token:$token){token name description definition updatedAt publishedVersion}}`
	qPublishedDashboard = `query ProductPublishedDashboard($token:String!){` +
		`publishedDashboard(token:$token){version definition}}`
)

// qProfilesBeforeOutcome is qProfiles for an instance that does not serve outcome limits yet.
var qProfilesBeforeOutcome = strings.ReplaceAll(qProfiles, " outcome ", " ")

// outcomeUnserved reports that the instance refused a profile read only because it does not
// know the outcome field.
func outcomeUnserved(err error) bool {
	return fieldUnserved(err, `Cannot query field "outcome" on type "DeviceProfile`)
}

// fieldUnserved reports that every refusal in err starts with prefix.
func fieldUnserved(err error, prefix string) bool {
	var messages []string
	var unsupported *userclient.UnsupportedFeatureError
	var refused *userclient.GraphQLError
	switch {
	case errors.As(err, &unsupported):
		messages = unsupported.Messages
	case errors.As(err, &refused):
		messages = refused.Messages
	}
	for _, m := range messages {
		if !strings.HasPrefix(m, prefix) {
			return false
		}
	}
	return len(messages) > 0
}

const qLiveAverages = `query ProductLiveAverages{liveAveragesEnabled}`

// liveAverages reports whether the instance publishes averages over a time window. An instance
// that does not know the question, or answers null, does not.
func liveAverages(ctx context.Context, c Client, ep Endpoints) (bool, error) {
	var out struct {
		Enabled *bool `json:"liveAveragesEnabled"`
	}
	err := c.Query(ctx, ep.DeviceManagement, qLiveAverages, nil, &out)
	if fieldUnserved(err, `Cannot query field "liveAveragesEnabled" on type "Query"`) {
		return false, nil
	}
	if err != nil {
		return false, areaErr("profiles", err)
	}
	return out.Enabled != nil && *out.Enabled, nil
}

// ---- the live snapshot -------------------------------------------------------------------

// PublishedView is the part of a profile the active published version freezes and the API
// lets us read back, in the same normalized shape a bundle's profile is projected into. It
// exists so apply publishes when the content devices actually see differs from the bundle,
// not only when this run changed the draft.
type PublishedView struct {
	Config   []ConfigKey
	Decoder  Doc
	Outcome  Doc
	Metrics  []pubMetric
	Commands []pubCommand
}

type pubMetric struct {
	Key        string
	DataType   string
	Unit       string
	Min, Max   *float64
	Enum       Doc
	Calculated bool
}

type pubCommand struct {
	Key, Name, Description string
	ParameterSchema        Doc
	Impact                 string
}

// LiveProfile is a profile as the tenant holds it.
type LiveProfile struct {
	Profile
	// ImportExtras flags declarations outside the importer's reviewed model.
	ImportExtras bool

	// Published is nil until the profile's first publish.
	Published          *PublishedView
	Version            int
	Label, PublishedAt string
}

// LiveConnector is a connector as the tenant holds it, with what apply needs beyond the
// bundle's shape.
type LiveConnector struct {
	Connector
	HasSecret bool
	// UpdatedAt is the draft's version stamp, sent back as expectedUpdatedAt.
	UpdatedAt string
	Published bool
	// PublishedAt is when the latest version was published. A draft written after it holds
	// changes no version carries yet.
	PublishedAt string
}

// LiveDashboard is a dashboard as the tenant holds it.
type LiveDashboard struct {
	Dashboard
	UpdatedAt string
	// PublishedDefinition is nil until the dashboard is first published.
	PublishedDefinition Doc
	Published           bool
}

// ModelStamp identifies an incarnation and its revision independently of its editable token.
type ModelStamp struct {
	ID, CreatedAt, UpdatedAt string
}

// Live is a read of the tenant's product. Only the kinds asked for are populated.
type Live struct {
	importing       bool
	Stamps          map[Kind]map[string]ModelStamp
	IncompleteModel bool

	DeviceTypes  map[string]DeviceType
	Profiles     map[string]*LiveProfile
	Integrations map[string]Integration
	Connectors   map[string]*LiveConnector
	Dashboards   map[string]*LiveDashboard
	// DashboardTokens is every dashboard in the tenant, whether or not its definition was read.
	DashboardTokens []string
	// OutcomeUnserved is set when the instance serves no outcome limits on its profiles.
	OutcomeUnserved bool
	// LiveAverages is whether a profile with an average over a time window can be published. It is
	// read only for a plan that would publish one.
	LiveAverages bool
	// Skipped lists kinds left out because the instance does not serve their area.
	Skipped []string
}

// Load reads the requested kinds. With tolerant set, a kind whose area the instance does not
// serve is skipped and recorded in Skipped instead of failing the read.
//
// dashboards names the dashboards whose definitions are read; nil reads every one. A dashboard's
// definition costs a call each, so a plan reads only the ones its bundle carries.
func Load(ctx context.Context, c Client, ep Endpoints, kinds KindSet, tolerant bool, dashboards map[string]bool) (*Live, error) {
	l := &Live{
		Stamps:      map[Kind]map[string]ModelStamp{KindDeviceType: {}, KindProfile: {}, KindMetric: {}},
		DeviceTypes: map[string]DeviceType{}, Profiles: map[string]*LiveProfile{},
		Integrations: map[string]Integration{}, Connectors: map[string]*LiveConnector{},
		Dashboards: map[string]*LiveDashboard{},
	}
	steps := []struct {
		name string
		do   func() error
	}{
		{"device-types", func() error { return l.loadDeviceTypes(ctx, c, ep) }},
		{"profiles", func() error { return l.loadProfiles(ctx, c, ep, qProfiles) }},
		{"integrations", func() error { return l.loadIntegrations(ctx, c, ep) }},
		{"connectors", func() error { return l.loadConnectors(ctx, c, ep) }},
		{"dashboards", func() error { return l.loadDashboards(ctx, c, ep, dashboards) }},
	}
	for _, s := range steps {
		if !kinds[s.name] {
			continue
		}
		if err := s.do(); err != nil {
			if tolerant && errors.Is(err, ErrAreaUnavailable) {
				l.Skipped = append(l.Skipped, s.name)
				continue
			}
			return nil, err
		}
	}
	return l, nil
}

type apiDeviceType struct {
	ModelStamp
	Token             string                  `json:"token"`
	Name              *string                 `json:"name"`
	Description       *string                 `json:"description"`
	ImageURL          *string                 `json:"imageUrl"`
	Icon              *string                 `json:"icon"`
	BackgroundColor   *string                 `json:"backgroundColor"`
	ForegroundColor   *string                 `json:"foregroundColor"`
	BorderColor       *string                 `json:"borderColor"`
	Profile           *struct{ Token string } `json:"profile"`
	MaintenanceWindow *struct{ Token string } `json:"maintenanceWindow"`
	Manufacturer      *string                 `json:"manufacturer"`
	Model             *string                 `json:"model"`
	Metadata          *string                 `json:"metadata"`
}

func (l *Live) loadDeviceTypes(ctx context.Context, c Client, ep Endpoints) error {
	return areaWrap("device-types", paged(func(page int) (int, *int, error) {
		var out struct {
			R struct {
				Results    []apiDeviceType `json:"results"`
				Pagination pagination      `json:"pagination"`
			} `json:"deviceTypes"`
		}
		vars := map[string]any{"criteria": map[string]any{"pageNumber": page, "pageSize": pageSize}}
		if err := c.Query(ctx, ep.DeviceManagement, qDeviceTypes, vars, &out); err != nil {
			return 0, nil, areaErr("device-types", err)
		}
		if total := out.R.Pagination.TotalRecords; out.R.Results == nil || total == nil || *total < 0 || len(out.R.Results) == 0 && *total > 0 {
			l.IncompleteModel = true
		}
		for _, a := range out.R.Results {
			if err := l.recordDeviceType(a); err != nil {
				return 0, nil, err
			}
		}
		return len(out.R.Results), out.R.Pagination.TotalRecords, nil
	}))
}

// areaWrap leaves an error already classified by areaErr alone.
func areaWrap(_ string, err error) error { return err }

type apiConfigKey struct {
	Key         string  `json:"key"`
	ValueType   string  `json:"valueType"`
	Description *string `json:"description"`
}

type apiDecoder struct {
	Document string `json:"document"`
}

func configKeys(in []apiConfigKey) []ConfigKey {
	var out []ConfigKey
	for _, k := range in {
		out = append(out, ConfigKey{Key: k.Key, ValueType: k.ValueType, Description: deref(k.Description)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

type apiProfile struct {
	ModelStamp
	CapabilityBindings []struct{}

	Token         string         `json:"token"`
	Name          *string        `json:"name"`
	Description   *string        `json:"description"`
	Category      *string        `json:"category"`
	Metadata      *string        `json:"metadata"`
	ActiveVersion *int           `json:"activeVersion"`
	Location      *Location      `json:"location"`
	ConfigDecl    []apiConfigKey `json:"configurationDeclaration"`
	Decoder       *apiDecoder    `json:"decoder"`
	Outcome       *string        `json:"outcome"`
	MetricDefs    []struct {
		ModelStamp
		Token       string   `json:"token"`
		MetricKey   string   `json:"metricKey"`
		Name        *string  `json:"name"`
		Description *string  `json:"description"`
		DataType    string   `json:"dataType"`
		Unit        *string  `json:"unit"`
		MinValue    *float64 `json:"minValue"`
		MaxValue    *float64 `json:"maxValue"`
		Enum        *string  `json:"enum"`
		Descriptor  *string  `json:"descriptor"`
		Metadata    *string  `json:"metadata"`
		Expression  *string  `json:"expression"`
		Calculated  bool     `json:"calculated"`
	} `json:"metricDefinitions"`
	CommandDefs []struct {
		Token           string  `json:"token"`
		CommandKey      string  `json:"commandKey"`
		Name            *string `json:"name"`
		Description     *string `json:"description"`
		ParameterSchema *string `json:"parameterSchema"`
		Impact          string  `json:"impact"`
		Metadata        *string `json:"metadata"`
	} `json:"commandDefinitions"`
	Rules []struct {
		Token              string  `json:"token"`
		Name               *string `json:"name"`
		Description        *string `json:"description"`
		Definition         string  `json:"definition"`
		AuthoringGraph     *string `json:"authoringGraph"`
		Enabled            bool    `json:"enabled"`
		Metadata           *string `json:"metadata"`
		EntityGroupToken   *string `json:"entityGroupToken"`
		EntityGroupVersion *int    `json:"entityGroupVersion"`
	} `json:"detectionRules"`
	Active *struct {
		Label, PublishedAt string
		CapabilityBindings []struct{}

		Version    int            `json:"version"`
		ConfigDecl []apiConfigKey `json:"configurationDeclaration"`
		Decoder    *apiDecoder    `json:"decoder"`
		Outcome    *string        `json:"outcome"`
		Metrics    []struct {
			MetricKey     string   `json:"metricKey"`
			DataType      string   `json:"dataType"`
			Unit          *string  `json:"unit"`
			MinValue      *float64 `json:"minValue"`
			MaxValue      *float64 `json:"maxValue"`
			AllowedValues []string `json:"allowedValues"`
			Calculated    bool     `json:"calculated"`
		} `json:"metrics"`
		Commands []struct {
			CommandKey      string  `json:"commandKey"`
			Name            *string `json:"name"`
			Description     *string `json:"description"`
			ParameterSchema *string `json:"parameterSchema"`
			Impact          string  `json:"impact"`
		} `json:"commands"`
	} `json:"activeProfileVersion"`
}

// LoadImportModel requires all profile fields checked by the importer, even
// when older servers would allow a partial product export.
func LoadImportModel(ctx context.Context, c Client, ep Endpoints) (*Live, error) {
	l, err := Load(ctx, c, ep, KindSet{"device-types": true}, false, nil)
	if err != nil {
		return nil, err
	}
	l.importing = true
	return l, l.loadProfiles(ctx, c, ep, profilePage+importFields+profileEnd)
}

func (l *Live) loadProfiles(ctx context.Context, c Client, ep Endpoints, document string) error {
	return paged(func(page int) (int, *int, error) {
		var out struct {
			R struct {
				Results    []apiProfile `json:"results"`
				Pagination pagination   `json:"pagination"`
			} `json:"deviceProfiles"`
		}
		vars := map[string]any{"criteria": map[string]any{"pageNumber": page, "pageSize": pageSize}}
		err := c.Query(ctx, ep.DeviceManagement, document, vars, &out)
		if document == qProfiles && outcomeUnserved(err) {
			l.OutcomeUnserved, document = true, qProfilesBeforeOutcome
			err = c.Query(ctx, ep.DeviceManagement, document, vars, &out)
		}
		if err != nil {
			return 0, nil, areaErr("profiles", err)
		}
		if total := out.R.Pagination.TotalRecords; out.R.Results == nil || total == nil || *total < 0 || len(out.R.Results) == 0 && *total > 0 {
			l.IncompleteModel = true
		}
		for _, a := range out.R.Results {
			if err := l.recordProfile(a); err != nil {
				return 0, nil, err
			}
		}
		return len(out.R.Results), out.R.Pagination.TotalRecords, nil
	})
}

func (l *Live) recordDeviceType(a apiDeviceType) error {
	md, err := canonText(a.Metadata)
	if err != nil {
		return fmt.Errorf("device type %q metadata: %w", a.Token, err)
	}
	t := DeviceType{
		Kind: string(KindDeviceType), Token: a.Token, Name: deref(a.Name), Description: deref(a.Description),
		ImageURL: deref(a.ImageURL), Icon: deref(a.Icon), BackgroundColor: deref(a.BackgroundColor),
		ForegroundColor: deref(a.ForegroundColor), BorderColor: deref(a.BorderColor),
		Manufacturer: deref(a.Manufacturer), Model: deref(a.Model), Metadata: md,
	}
	if a.Profile != nil {
		t.Profile = a.Profile.Token
	}
	if a.MaintenanceWindow != nil {
		t.MaintenanceWindow = a.MaintenanceWindow.Token
	}
	l.DeviceTypes[t.Token] = t
	l.Stamps[KindDeviceType][t.Token] = a.ModelStamp
	return nil
}

func (l *Live) recordProfile(a apiProfile) error {
	if (a.Active == nil) != (a.ActiveVersion == nil) || a.Active != nil && a.Active.Version != *a.ActiveVersion {
		l.IncompleteModel = true
	}
	p, err := a.toLive()
	if err != nil {
		return fmt.Errorf("profile %q: %w", a.Token, err)
	}
	if l.importing {
		p.ImportExtras = a.CapabilityBindings == nil || len(a.CapabilityBindings) != 0 ||
			a.Active != nil && (a.Active.CapabilityBindings == nil || len(a.Active.CapabilityBindings) != 0)
	}
	l.Profiles[p.Token] = p
	l.Stamps[KindProfile][p.Token] = a.ModelStamp
	for _, m := range a.MetricDefs {
		l.Stamps[KindMetric][m.Token] = m.ModelStamp
	}
	return nil
}

// RefreshModel reads back one create or publish, including the profile's definitions.
// A missing or ambiguous answer cannot confirm a write.
func (l *Live) RefreshModel(ctx context.Context, c Client, ep Endpoints, ch Change) error {
	const readType = `query($tokens:[String!]!){deviceTypesByToken(tokens:$tokens){` + typeFields + `}}`
	token := ch.Token
	if ch.Kind == KindMetric {
		token = ch.Parent
	}
	vars := map[string]any{"tokens": []string{token}}
	if ch.Kind == KindDeviceType {
		var out struct{ DeviceTypesByToken []apiDeviceType }
		if err := c.Query(ctx, ep.DeviceManagement, readType, vars, &out); err != nil {
			return err
		}
		if len(out.DeviceTypesByToken) == 1 && out.DeviceTypesByToken[0].Token == token {
			return l.recordDeviceType(out.DeviceTypesByToken[0])
		}
	} else {
		fields := profileFields
		if l.importing {
			fields = importFields
		}
		readProfile := `query($tokens:[String!]!){deviceProfilesByToken(tokens:$tokens){` + fields + `}}`
		var out struct{ DeviceProfilesByToken []apiProfile }
		if err := c.Query(ctx, ep.DeviceManagement, readProfile, vars, &out); err != nil {
			return err
		}
		if len(out.DeviceProfilesByToken) == 1 && out.DeviceProfilesByToken[0].Token == token {
			return l.recordProfile(out.DeviceProfilesByToken[0])
		}
	}
	return errors.New("cannot verify model write")
}
